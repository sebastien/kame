package eval

import (
	"encoding/hex"
	"kame/core"
	"kame/diagnostic"
	"kame/internal/mem"
	"kame/lang/definition"
	"kame/lang/expr"
	"kame/lang/rule"
	"kame/lang/source"
)

func (p *Program) Evaluate(run mem.Allocator, expression *expr.Expr, scope *Scope) Result {
	return p.evaluate(nil, scope, expression, &Context{Program: p, Scope: scope, Run: run, Requests: p.Requests})
}

// EvaluateWith evaluates an expression with caller-provided capability grants
// and selector frames. The context remains caller-owned.
func (p *Program) EvaluateWith(expression *expr.Expr, context *Context) Result {
	if p == nil || context == nil {
		return failure(mem.System, "EXPR_INVALID", source.Span{}, "missing evaluation context")
	}
	if context.Program == nil {
		context.Program = p
	}
	if context.Scope == nil {
		context.Scope = p.Scope
	}
	if context.Requests == nil {
		context.Requests = p.Requests
	}
	result := p.evaluate(context.Engine, context.Scope, expression, context)
	attachContextFrames(&result, context)
	attachSource(&result, context)
	return result
}

// EvalText parses one value expression and evaluates it in the current
// scope with the same grants, phase and execution state as its caller.
func (c *Context) EvalText(text string) Result {
	if c.PurePredicate {
		return failure(c.Run, "KASH_PREDICATE_EFFECT", c.Span, "stream predicates require pure, nonblocking computations")
	}
	const name = "<eval>"
	parsed := rule.ParseExpression(c.Run, name, text)
	defer parsed.Free()
	if len(parsed.Diagnostics) != 0 {
		d := parsed.Diagnostics[0]
		diag := diagnostic.Diagnostic{
			Code: d.Code, Severity: diagnosticSeverity(d.Severity), Message: d.Message,
			Source: name, SourceText: text, Span: diagnostic.Span{Start: d.Span.Start, End: d.Span.End},
		}
		return Result{Diagnostic: diag.Clone(c.Run)}
	}

	span := c.Span
	path, sourceName := c.CallPath, c.Source
	clone := c.CloneCallableAST
	invocation := invocationPath(c.Run, path, span.Start, span.End)
	signature := core.ValueSignature(core.Value{Kind: core.String, Text: text})
	// A retry can reuse work only for the same caller and generated source.
	c.CallPath = owned(c.Run, invocation+"/eval/"+hex.EncodeToString(signature.Digest[:]))
	mem.FreeString(c.Run, invocation)
	c.Source, c.CloneCallableAST = name, true
	defer func() {
		mem.FreeString(c.Run, c.CallPath)
		c.CallPath, c.Source, c.CloneCallableAST = path, sourceName, clone
	}()
	result := c.Program.evaluate(c.Engine, c.Scope, parsed.Expr, c)
	attachSource(&result, c)
	if result.Diagnostic.Source == name && result.Diagnostic.SourceText == "" {
		d := result.Diagnostic
		d.SourceText = text
		result.Diagnostic = d.Clone(c.Run)
		d.SourceText = ""
		d.Free(c.Run)
	}
	return result
}

// attachContextFrames appends outer caller frames after the immediate context.
// Owned diagnostics release every
// frame label, so borrowed context labels are cloned before attaching.
func attachContextFrames(result *Result, context *Context) {
	if result.Diagnostic.Code == "" || len(context.Frames) == 0 {
		return
	}
	a := context.Run
	if a == nil {
		a = mem.System
	}
	for i := range context.Frames {
		frame := context.Frames[i]
		caller := *context
		caller.Run, caller.Source = a, frame.Source
		// Caller-supplied locations are already authored, not combined AST offsets.
		caller.Program = nil
		attachNamedFrame(result, &caller, source.Span{Start: frame.Span.Start, End: frame.Span.End}, frame.Kind, frame.Label)
	}
}

// attachDefinition locates a definition in its own source. The caller's context
// can come from another file, whose offsets do not apply to the definition.
func (p *Program) attachDefinition(result *Result, context *Context, d *definition.Definition) {
	previousSource, previousEntry, previousOrigin := context.Source, context.EntrySource, context.SourceOrigin
	if d.Expression != nil {
		context.EntrySource, context.SourceOrigin = d.Expression.EntrySource, d.Expression.SourceOrigin
		if context.EntrySource != nil {
			context.Source = context.EntrySource.Name
		} else if context.SourceOrigin > 0 && p.Script != nil {
			context.Source = p.Script.Source.Name
		}
	}
	attachNamedFrame(result, context, d.Span, "definition", d.Name)
	attachSource(result, context)
	context.Source, context.EntrySource, context.SourceOrigin = previousSource, previousEntry, previousOrigin
}

// EvaluateDefinition evaluates one lazy value definition in the caller's phase.
// Planning uses it to resolve only definitions reached by its active expression.
func (p *Program) EvaluateDefinition(key core.ResourceKey, context *Context) Result {
	if p == nil || key.Kind != core.ResourceDefinition {
		return failure(context.Run, "REF_MISSING", source.Span{}, "unknown definition")
	}
	for i := range p.Definitions {
		d := p.Definitions[i]
		if d.Name != key.Name {
			continue
		}
		previousEngine, previousScope, previousRequests := context.Engine, context.Scope, context.Requests
		result := p.definitionValue(nil, d, p.Scope, context)
		context.Engine, context.Scope, context.Requests = previousEngine, previousScope, previousRequests
		p.attachDefinition(&result, context, d)
		return result
	}
	return failure(context.Run, "REF_MISSING", source.Span{}, "unknown definition: "+key.Name)
}

func attachSource(result *Result, context *Context) {
	if result.Diagnostic.ExitOnly() {
		return
	}
	// Context and program sources outlive their diagnostic results. Diagnostics
	// borrowed from engine nodes must not be cloned or freed here; owned
	// diagnostics copy the source so Free releases it consistently.
	if result.Diagnostic.Code != "" && context.Source != "" && result.Diagnostic.Source == "" {
		span := source.Span{Start: result.Diagnostic.Span.Start, End: result.Diagnostic.Span.End}
		location := context.Program.LocateSource(context.Source, span)
		if context.EntrySource == nil && context.Program != nil && context.SourceOrigin > 0 && context.SourceOrigin <= len(context.Program.SourceParts) {
			part := context.Program.SourceParts[context.SourceOrigin-1]
			location = Location{Source: part.Name, Span: source.Span{Start: span.Start - part.Start + part.Offset, End: span.End - part.Start + part.Offset}}
			for i := range part.Includes {
				frame := part.Includes[i]
				if result.Diagnostic.Owned {
					frame.Kind, frame.Label, frame.Source = owned(context.Run, frame.Kind), owned(context.Run, frame.Label), owned(context.Run, frame.Source)
				}
				result.Diagnostic.Frames = append(result.Diagnostic.Frames, frame)
			}
		}
		result.Diagnostic.Span = diagnostic.Span{Start: location.Span.Start, End: location.Span.End}
		if result.Diagnostic.Owned {
			result.Diagnostic.Source = cloneFailureText(context.Run, location.Source)
		} else {
			result.Diagnostic.Source = location.Source
		}
	}
	if result.Diagnostic.Code != "" && result.Diagnostic.SourceText == "" && context.EntrySource != nil && result.Diagnostic.Source == context.EntrySource.Name {
		result.Diagnostic.SourceText = context.EntrySource.Text
	}
}
