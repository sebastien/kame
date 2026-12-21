package program

import (
	"kame/core"
	"kame/diagnostic"
	"kame/internal/mem"
	"kame/lang/eval"
	"kame/lang/rule"
	"kame/lang/source"
	"slices"
	"strings"
)

type renderResult struct {
	Commands   string
	Effects    []eval.Effect
	WritePaths []string
	LineSpans  []diagnostic.Span
	Waiting    bool
	Deferred   bool
	Diagnostic diagnostic.Diagnostic
}
type renderDependencyState struct {
	Program    *Program
	Index      int
	Inspection bool
}

func (p *Program) render(c *core.EngineContext, entry *instance, names []string) renderResult {
	if entry.Kash {
		b := strings.Builder{}
		var spans []diagnostic.Span
		for i := range entry.Rule.Body {
			line := entry.Rule.Body[i]
			if i != 0 {
				b.WriteByte('\n')
			}
			b.WriteString(line.Text)
			spans = append(spans, diagnostic.Span{Start: line.Span.Start, End: line.Span.End})
		}
		result := renderResult{Commands: cloneText(p.Alloc, b.String()), LineSpans: spans}
		b.Reset()
		return result
	}
	body := entry.Rule.Body
	resources := entry.Plan.ResourceInputs
	if entry.Plan.Resolved {
		resources = entry.Plan.ResolvedResourceInputs
	}
	// A resumed body renders again with the same ready inputs; reuse their
	// values and signature rather than rebuilding and hashing all N each time.
	var inputs []core.Value
	inputsSignature := core.Signature{}
	if ready := entry.readyInputs; ready != nil && len(names) != 0 && len(ready.inputs) == len(names) && &ready.inputs[0] == &names[0] {
		resourcesID := (*PlanInput)(nil)
		if len(resources) != 0 {
			resourcesID = &resources[0]
		}
		if !ready.valuesBuilt || ready.valuesResources != resourcesID {
			freeValues(p.Alloc, ready.values)
			ready.values = makeRuleInputValues(p.Alloc, names, resources)
			ready.valuesSignature = core.ValueSignature(core.Value{Kind: core.List, List: ready.values})
			ready.valuesResources, ready.valuesBuilt = resourcesID, true
		}
		inputs, inputsSignature = ready.values, ready.valuesSignature
	} else {
		inputs = makeRuleInputValues(p.Alloc, names, resources)
		defer freeValues(p.Alloc, inputs)
	}
	outputs := makeValues(p.Alloc, entry.Plan.Outputs)
	defer freeValues(p.Alloc, outputs)
	captures := captureValues(p.Alloc, entry.Captures)
	defer freeValues(p.Alloc, captures)
	dependencyState := renderDependencyState{Program: p, Index: p.instanceIndex(entry.Node)}
	var newer []core.Value
	if entry.NewerInputs != nil {
		newer = entry.NewerInputs.Values
	}
	context := mem.Alloc[eval.Context](p.Alloc)
	*context = eval.Context{Program: p.Eval, Engine: c, Scope: p.Eval.Scope, Run: p.Alloc, Cwd: p.Options.Directory, Environment: entry.Environment, HasEnvironment: true, Source: p.Parsed.Source.Name, Grants: p.Options.Grants, Args: p.Eval.DefinitionArgs, HasArgs: p.Eval.DefinitionArgsSet, Phase: eval.RenderingPhase, ResolverState: &dependencyState, DependencyObserver: observeRenderDependency, OperationObserver: observeRenderOperation, ToolResolver: resolveRenderTool, RuleFrames: []eval.RuleFrame{{Inputs: inputs, InputFiles: ruleInputFiles(names, resources), Outputs: outputs, FileRule: entry.Rule.Kind == rule.FileRule, ServiceRule: entry.Rule.Kind == rule.ServiceRule, NewerInputs: newer, Captures: captures}}}
	// Hash the frame once per render rather than in every memo scope.
	context.RuleFrames[0].InputsSignature = inputsSignature
	context.RuleFrames[0].Signature = eval.FrameSignature(&context.RuleFrames[0])
	p.bindDefinitionEnvironment(context)
	context.TrackUnvalidatedReads = true
	context.WriteObserver = p.bodyWriteObserver(p.instanceIndex(entry.Node))
	scope := p.ruleScope(context, entry.Rule, entry.Captures, entry.Plan.Arguments)
	context.Scope = scope
	defer scope.Free()
	if entry.KameExpression != nil {
		return p.renderKame(entry, context)
	}
	if entry.Rule.BodyDoc != nil {
		return p.renderDocument(entry, context)
	}
	b := strings.Builder{}
	defer b.Reset()
	var spans []diagnostic.Span
	deferred := false
	for i := range body {
		if body[i].Template == nil {
			if len(spans) != 0 {
				b.WriteByte('\n')
			}
			b.WriteString(body[i].Text)
			spans = append(spans, diagnostic.Span(body[i].Span))
			continue
		}
		result := p.Eval.Render(p.Alloc, body[i].Template, scope, context)
		if result.Waiting {
			mem.FreeSlice(nil, spans)
			eval.FreeEffects(p.Alloc, context.Effects)
			freeStrings(p.Alloc, context.WritePaths)
			mem.Free(p.Alloc, context)
			return renderResult{Waiting: true}
		}
		if result.Diagnostic.Code != "" {
			if p.Options.DryRun && result.Diagnostic.Code == "READ_DEFERRED" {
				result.Free(p.Alloc)
				deferred = true
				continue
			}
			mem.FreeSlice(nil, spans)
			eval.FreeEffects(p.Alloc, context.Effects)
			freeStrings(p.Alloc, context.WritePaths)
			mem.Free(p.Alloc, context)
			return renderResult{Diagnostic: result.Diagnostic}
		}
		if result.Value.Kind != core.String && result.Value.Kind != core.Pattern {
			result.Value.Free(p.Alloc)
			mem.FreeSlice(nil, spans)
			eval.FreeEffects(p.Alloc, context.Effects)
			freeStrings(p.Alloc, context.WritePaths)
			mem.Free(p.Alloc, context)
			return renderResult{Diagnostic: failure(p.Alloc, "EXPR_INVALID", "recipe line is not text")}
		}
		if len(spans) != 0 {
			b.WriteByte('\n')
		}
		b.WriteString(result.Value.Text)
		spans = append(spans, diagnostic.Span(body[i].Span))
		result.Value.Free(p.Alloc)
	}
	var effects []eval.Effect
	for i := range context.Effects {
		effects = append(effects, eval.Effect{Kind: context.Effects[i].Kind, Data: slices.Clone(context.Effects[i].Data), Span: context.Effects[i].Span})
	}
	eval.FreeEffects(p.Alloc, context.Effects)
	var writePaths []string
	for i := range context.WritePaths {
		writePaths = append(writePaths, cloneText(p.Alloc, context.WritePaths[i]))
		mem.FreeString(p.Alloc, context.WritePaths[i])
	}
	mem.FreeSlice(nil, context.WritePaths)
	result := renderResult{Commands: cloneText(p.Alloc, b.String()), Effects: effects, WritePaths: writePaths, LineSpans: spans, Deferred: deferred}
	mem.Free(p.Alloc, context)
	return result
}

// The expression computes data; publication belongs to the rule, not evaluation.
func (p *Program) renderKame(entry *instance, context *eval.Context) renderResult {
	defer mem.Free(p.Alloc, context)
	expression := entry.KameExpression
	result := p.Eval.EvaluateWith(expression, context)
	defer eval.FreeEffects(p.Alloc, context.Effects)
	defer freeStrings(p.Alloc, context.WritePaths)
	defer result.Free(p.Alloc)
	defer eval.ReleaseCallable(p.Alloc, &result.Value)
	if result.Waiting {
		return renderResult{Waiting: true}
	}
	if result.Diagnostic.Code != "" {
		if p.Options.DryRun && result.Diagnostic.Code == "READ_DEFERRED" {
			return renderResult{Deferred: true}
		}
		d := result.Diagnostic
		result.Diagnostic = diagnostic.Diagnostic{}
		return renderResult{Diagnostic: d}
	}
	span := expression.Span
	if context.PhaseInvalid() || len(context.Effects) != 0 {
		return renderResult{Diagnostic: failureAt(p.Alloc, "PHASE_INVALID", diagnostic.Span{Start: span.Start, End: span.End}, "Kame bodies compute artifact content without effects")}
	}
	effect, d := p.ruleBodyOutput(result.Value, span)
	if d.Code != "" {
		return renderResult{Diagnostic: d}
	}
	return renderResult{Effects: []eval.Effect{effect}}
}

// Both body forms publish through the same atomic and forwarded output path.
func (p *Program) ruleBodyOutput(value core.Value, span source.Span) (eval.Effect, diagnostic.Diagnostic) {
	var data []byte
	switch value.Kind {
	case core.String:
		data = []byte(value.Text)
	case core.Bytes:
		data = value.Bytes
	default:
		return eval.Effect{}, failureAt(p.Alloc, "EXPR_INVALID", diagnostic.Span{Start: span.Start, End: span.End}, "a rule body must return text or bytes; use json for structured content")
	}
	return eval.Effect{Kind: eval.EffectPublication, Data: slices.Clone(data), Span: span}, diagnostic.Diagnostic{}
}

func diagnosticFromSource(a mem.Allocator, code string, message string, start int, end int, src string) diagnostic.Diagnostic {
	return diagnostic.Diagnostic{Code: cloneText(a, code), Severity: diagnostic.Error, Message: cloneText(a, message), Source: cloneText(a, src), Span: diagnostic.Span{Start: start, End: end}, Owned: true}
}

func (p *Program) renderDocument(entry *instance, context *eval.Context) renderResult {
	doc := entry.Rule.BodyDoc
	body := entry.Rule.Body
	if len(doc.Diagnostics) != 0 {
		d := doc.Diagnostics[0]
		eval.FreeEffects(p.Alloc, context.Effects)
		freeStrings(p.Alloc, context.WritePaths)
		mem.Free(p.Alloc, context)
		return renderResult{Diagnostic: diagnosticFromSource(p.Alloc, d.Code, d.Message, d.Span.Start, d.Span.End, doc.Source.Name)}
	}
	result := p.Eval.EvaluateWith(doc.Root, context)
	if result.Waiting {
		eval.FreeEffects(p.Alloc, context.Effects)
		freeStrings(p.Alloc, context.WritePaths)
		mem.Free(p.Alloc, context)
		return renderResult{Waiting: true}
	}
	if result.Diagnostic.Code != "" {
		eval.FreeEffects(p.Alloc, context.Effects)
		freeStrings(p.Alloc, context.WritePaths)
		mem.Free(p.Alloc, context)
		if p.Options.DryRun && result.Diagnostic.Code == "READ_DEFERRED" {
			result.Free(p.Alloc)
			return renderResult{Deferred: true}
		}
		return renderResult{Diagnostic: result.Diagnostic}
	}
	if result.Value.Kind != core.String {
		result.Value.Free(p.Alloc)
		eval.FreeEffects(p.Alloc, context.Effects)
		freeStrings(p.Alloc, context.WritePaths)
		mem.Free(p.Alloc, context)
		return renderResult{Diagnostic: failure(p.Alloc, "EXPR_INVALID", "recipe document is not text")}
	}
	script := result.Value.Text
	// Trim a single trailing newline for shell parity with per-line rendering.
	// Document bodies preserve endings; per-line joins without trailing NL.
	if len(script) != 0 && script[len(script)-1] == '\n' {
		script = script[:len(script)-1]
		// Strip a trailing \r for CRLF bodies.
		if len(script) != 0 && script[len(script)-1] == '\r' {
			script = script[:len(script)-1]
		}
	}
	var spans []diagnostic.Span
	if script != "" && len(body) != 0 {
		// Single authored span covering the recipe body.
		first := body[0].Span
		last := body[len(body)-1].Span
		spans = append(spans, diagnostic.Span{Start: first.Start, End: last.End})
	}
	var effects []eval.Effect
	for i := range context.Effects {
		effects = append(effects, eval.Effect{Kind: context.Effects[i].Kind, Data: slices.Clone(context.Effects[i].Data), Span: context.Effects[i].Span})
	}
	eval.FreeEffects(p.Alloc, context.Effects)
	var writePaths []string
	for i := range context.WritePaths {
		writePaths = append(writePaths, cloneText(p.Alloc, context.WritePaths[i]))
		mem.FreeString(p.Alloc, context.WritePaths[i])
	}
	mem.FreeSlice(nil, context.WritePaths)
	out := renderResult{Commands: cloneText(p.Alloc, script), Effects: effects, WritePaths: writePaths, LineSpans: spans}
	result.Value.Free(p.Alloc)
	mem.Free(p.Alloc, context)
	return out
}

func generatedFile(value any, name string) bool {
	p := value.(*Program)
	canonical := p.canonicalTarget(name, true)
	index := p.instanceIndex(p.Engine.Lookup(core.ResourceKey{Kind: core.ResourceFile, Name: canonical}))
	mem.FreeString(p.Alloc, canonical)
	return index >= 0 && p.Instances[index].Rule.Kind == rule.FileRule
}

func observeRenderDependency(value any, key core.ResourceKey) {
	state := value.(*renderDependencyState)
	if key.Name == "" {
		return
	}
	p := state.Program
	if state.Inspection {
		observeInspectionDependency(p, key)
		return
	}
	if key.Kind == core.ResourceTool {
		p.observeToolDependency(key)
		return
	}
	if key.Kind == core.ResourceEnvironment || key.Kind == core.ResourceGlob {
		state := mem.Alloc[externalValueState](p.Alloc)
		state.Program, state.Name, state.Kind = p, cloneText(p.Alloc, key.Name), key.Kind
		if p.Engine.AddOwned(key, produceExternalValue, state, freeExternalValueState) == nil {
			freeExternalValueState(p.Alloc, state)
		}
		return
	}
	resolved := p.instanceFor(key.Name)
	if resolved.Diagnostic.Code == "" || (resolved.Diagnostic.Code == "TGT_NO_RULE" && key.Kind == core.ResourceFile) {
		if resolved.Node == nil && key.Kind == core.ResourceFile {
			external := mem.Alloc[externalFileState](p.Alloc)
			external.Program, external.Name = p, cloneText(p.Alloc, key.Name)
			if p.Engine.AddOwned(key, produceExternalFile, external, freeExternalFileState) == nil {
				freeExternalFileState(p.Alloc, external)
			}
		}
	}
	resolved.Plan.Free(p.Alloc)
	resolved.Diagnostic.Free(p.Alloc)
	if state.Index < 0 || state.Index >= len(p.Instances) {
		return
	}
	if resolved.Node != nil {
		child := p.instanceIndex(resolved.Node)
		if child >= 0 && !p.claimEnvironment(child, p.Instances[state.Index].Environment) {
			p.Instances[state.Index].EnvironmentConflict = true
			return
		}
		p.adoptTask(resolved.Node, p.Instances[state.Index].runEpoch)
	}
	entry := &p.Instances[state.Index]
	p.emit(Event{Kind: DependencyDiscovered, Target: entry.Plan.Target, Key: entry.Node.Key, NodeID: entry.Node.ID, Generation: entry.Node.Generation, Attempt: entry.Node.Attempt, DependencyKey: key})
}

func resolveRenderTool(value any, name string) (string, bool) {
	state := value.(*renderDependencyState)
	return state.Program.toolPath(name)
}

// observeInspectionDependency provides only external resources to read-only
// inspection. In particular it never calls instanceFor: discovering a file
// rule here would turn a read-only inspection into recipe execution.
func observeInspectionDependency(value any, key core.ResourceKey) {
	p := value.(*Program)
	if key.Name == "" {
		return
	}
	if node := p.Engine.Lookup(key); node != nil && node.Interest == 0 && node.State == core.NodeCancelled {
		p.restartInspectionNode(node)
	}
	if key.Kind == core.ResourceTool {
		p.observeToolDependency(key)
		return
	}
	if key.Kind == core.ResourceEnvironment || key.Kind == core.ResourceGlob {
		state := mem.Alloc[externalValueState](p.Alloc)
		state.Program, state.Name, state.Kind = p, cloneText(p.Alloc, key.Name), key.Kind
		if p.Engine.AddOwned(key, produceExternalValue, state, freeExternalValueState) == nil {
			freeExternalValueState(p.Alloc, state)
		}
		return
	}
	if key.Kind == core.ResourceFile {
		state := mem.Alloc[externalFileState](p.Alloc)
		state.Program, state.Name = p, cloneText(p.Alloc, key.Name)
		if p.Engine.AddOwned(key, produceExternalFile, state, freeExternalFileState) == nil {
			freeExternalFileState(p.Alloc, state)
		}
	}
}

// observeDefinitionDependency supplies external resources to lazy definitions.
// Definitions have no rule-instance event identity, so this intentionally only
// registers resources and never emits a target dependency event.
func observeDefinitionDependency(value any, key core.ResourceKey) {
	p := value.(*Program)
	if key.Name == "" {
		return
	}
	if key.Kind == core.ResourceTool {
		p.observeToolDependency(key)
		return
	}
	if key.Kind == core.ResourceEnvironment || key.Kind == core.ResourceGlob {
		state := mem.Alloc[externalValueState](p.Alloc)
		state.Program, state.Name, state.Kind = p, cloneText(p.Alloc, key.Name), key.Kind
		if p.Engine.AddOwned(key, produceExternalValue, state, freeExternalValueState) == nil {
			freeExternalValueState(p.Alloc, state)
		}
		return
	}
	resolved := p.instanceFor(key.Name)
	if resolved.Diagnostic.Code == "" || (resolved.Diagnostic.Code == "TGT_NO_RULE" && key.Kind == core.ResourceFile) {
		if resolved.Node == nil && key.Kind == core.ResourceFile {
			state := mem.Alloc[externalFileState](p.Alloc)
			state.Program, state.Name = p, cloneText(p.Alloc, key.Name)
			if p.Engine.AddOwned(key, produceExternalFile, state, freeExternalFileState) == nil {
				freeExternalFileState(p.Alloc, state)
			}
		}
	}
	resolved.Plan.Free(p.Alloc)
	resolved.Diagnostic.Free(p.Alloc)
}

func observeRenderOperation(value any, name string, version string) {
	state := value.(*renderDependencyState)
	if state.Index < 0 || state.Index >= len(state.Program.Instances) {
		return
	}
	entry := &state.Program.Instances[state.Index]
	identity := name + "\x00" + version
	for i := range entry.Operations {
		if entry.Operations[i] == identity {
			return
		}
	}
	entry.Operations = append(entry.Operations, cloneText(state.Program.Alloc, identity))
}

// Lazy definition reads can discover produced files just as recipe expressions
// do. Bind those producers before adding the demanding engine edge.
func observeScopedDefinitionDependency(value any, key core.ResourceKey, context *eval.Context) {
	p := value.(*Program)
	p.Eval.DefinitionDependencyObserver(value, key)
	if key.Kind != core.ResourceFile && key.Kind != core.ResourceTarget && key.Kind != core.ResourceTask {
		return
	}
	node := p.Engine.Lookup(key)
	index := p.instanceIndex(node)
	if index >= 0 && !p.Instances[index].Inspection && !p.claimEnvironment(index, context.Environment) {
		context.Engine.Fail(p.environmentFailure(index, "definition prerequisite has a different recipe environment"))
	}
}
