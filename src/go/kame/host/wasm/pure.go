package wasm

import (
	"kame/core"
	"kame/diagnostic"
	"kame/internal/mem"
	"kame/lang/eval"
	"kame/lang/expr"
	"kame/lang/rule"
	"kame/lang/script"
	"kame/operations"
)

// PureResult is intentionally byte-oriented at the module boundary. Text and
// diagnostics remain owned by the supplied allocator until Free. SpanStart and
// SpanEnd carry a parse diagnostic's source range when one is available.
type PureResult struct {
	Text       string
	Code       string
	Message    string
	HostNeeded bool
	SpanStart  int
	SpanEnd    int
}

func (r *PureResult) Free(a mem.Allocator) {
	if r == nil {
		return
	}
	mem.FreeString(a, r.Text)
	mem.FreeString(a, r.Code)
	mem.FreeString(a, r.Message)
	*r = PureResult{}
}

func pureText(a mem.Allocator, text string) string {
	if text == "" {
		return ""
	}
	return core.NewString(a, text).Text
}

// parseFailure clones the first parse diagnostic's message and span so callers
// report the specific syntax error rather than a generic one. It frees the
// script.
func parseFailure(a mem.Allocator, parsed *script.Script) PureResult {
	message := "source contains invalid syntax"
	spanStart, spanEnd := 0, 0
	if len(parsed.Diagnostics) != 0 {
		message = parsed.Diagnostics[0].Message
		spanStart = parsed.Diagnostics[0].Span.Start
		spanEnd = parsed.Diagnostics[0].Span.End
	}
	out := PureResult{Code: pureText(a, "PARSE_ERR"), Message: pureText(a, message), SpanStart: spanStart, SpanEnd: spanEnd}
	parsed.Free()
	return out
}

func compilationFailure(a mem.Allocator, diagnostics []diagnostic.Diagnostic) PureResult {
	if len(diagnostics) == 0 {
		return PureResult{Code: pureText(a, "PARSE_ERR"), Message: pureText(a, "source cannot be compiled")}
	}
	d := diagnostics[0]
	return PureResult{Code: pureText(a, d.Code), Message: pureText(a, d.Message), SpanStart: d.Span.Start, SpanEnd: d.Span.End}
}

// EvaluatePure compiles and evaluates exactly one expression. It provides the
// wasm target's initial no-host vertical slice; requests are surfaced as
// HostNeeded instead of being serviced implicitly.
func EvaluatePure(a mem.Allocator, text string) PureResult {
	return EvaluateSourcePure(a, "", text)
}

// EvaluateSourcePure evaluates expression against one compiled source text.
// It is the synchronous, host-free half of the instance ABI.
func EvaluateSourcePure(a mem.Allocator, source string, text string) PureResult {
	parsed := script.ParseKameFile(a, "<wasm-source>", source)
	if len(parsed.Diagnostics) != 0 {
		return parseFailure(a, parsed)
	}
	parsedExpression := rule.ParseExpression(a, "<wasm-expr>", text)
	if len(parsedExpression.Diagnostics) != 0 || parsedExpression.Expr == nil {
		code, message := "PARSE_ERR", "expected one valid expression"
		start, end := 0, 0
		if len(parsedExpression.Diagnostics) != 0 {
			d := parsedExpression.Diagnostics[0]
			code, message, start, end = d.Code, d.Message, d.Span.Start, d.Span.End
		}
		result := PureResult{Code: pureText(a, code), Message: pureText(a, message), SpanStart: start, SpanEnd: end}
		parsedExpression.Free()
		parsed.Free()
		return result
	}
	result := evaluateParsed(a, parsed, parsedExpression.Expr)
	parsedExpression.Free()
	return result
}

// ValidateSource performs the compilation phase that is independent of a
// requested expression. The C ABI uses it before retaining copied source in an
// instance slot.
func ValidateSource(a mem.Allocator, source string) PureResult {
	parsed := script.ParseKameFile(a, "<wasm-source>", source)
	if len(parsed.Diagnostics) != 0 {
		return parseFailure(a, parsed)
	}
	registry := eval.NewRegistry(a)
	operations.Register(registry)
	engine := core.NewEngine(a)
	compiled := eval.CompileChecked(a, engine, parsed, registry)
	if compiled.Program == nil {
		out := compilationFailure(a, compiled.Diagnostics)
		compiled.Free(a)
		engine.Free()
		registry.Free()
		parsed.Free()
		return out
	}
	compiled.Program.Free()
	compiled.Free(a)
	engine.Free()
	registry.Free()
	parsed.Free()
	return PureResult{}
}

func resolvePureDefinition(state any, key core.ResourceKey, context *eval.Context) eval.Result {
	return state.(*eval.Program).EvaluateDefinition(key, context)
}

func evaluateParsed(a mem.Allocator, parsed *script.Script, expression *expr.Expr) PureResult {
	defer parsed.Free()
	registry := eval.NewRegistry(a)
	operations.Register(registry)
	defer registry.Free()
	engine := core.NewEngine(a)
	defer engine.Free()
	compiled := eval.CompileChecked(a, engine, parsed, registry)
	defer compiled.Free(a)
	program := compiled.Program
	if program == nil {
		return compilationFailure(a, compiled.Diagnostics)
	}
	defer program.Free()
	context := &eval.Context{Program: program, Scope: program.Scope, Run: a, Grants: []eval.Grant{{Capability: eval.Read}}, ResolveDefinition: resolvePureDefinition, ResolverState: program}
	result := program.EvaluateWith(expression, context)
	defer result.Free(a)
	eval.FreeEffects(a, context.Effects)
	if result.Waiting {
		return PureResult{HostNeeded: true, Code: pureText(a, "HOST_REQUIRED"), Message: pureText(a, "expression requires a host request")}
	}
	if result.Diagnostic.Code != "" {
		d := result.Diagnostic
		return PureResult{Code: pureText(a, d.Code), Message: pureText(a, d.Message), SpanStart: d.Span.Start, SpanEnd: d.Span.End}
	}
	return PureResult{Text: eval.Display(a, result.Value)}
}
