package program

import (
	"kame/core"
	"kame/diagnostic"
	"kame/internal/mem"
	"kame/lang/eval"
	"kame/lang/rule"
	"kame/lang/template"
	"path"
	"slices"
	"strings"
)

type inputsResult struct {
	Inputs         []string
	DynamicInputs  []string
	ResourceInputs []PlanInput
	Owned          bool
	Waiting        bool
	Diagnostic     diagnostic.Diagnostic
}

func (p *Program) cacheBlockedByBareTask(entry *instance) bool {
	inputs, resources := entry.Plan.Inputs, entry.Plan.ResourceInputs
	if entry.Plan.Resolved {
		inputs, resources = entry.Plan.ResolvedInputs, entry.Plan.ResolvedResourceInputs
	}
	for i := range inputs {
		if i < len(resources) && resources[i].OrderOnly {
			continue
		}
		if i < len(resources) && resources[i].Key.Kind == core.ResourceFile {
			continue
		}
		if isFileName(inputs[i]) {
			continue
		}
		selected := p.selectRule(inputs[i])
		freeArguments(p.Alloc, selected.Arguments)
		mem.FreeString(p.Alloc, selected.Target)
		selected.Diagnostic.Free(p.Alloc)
		if selected.Rule != nil && selected.Rule.Kind == rule.TaskRule {
			freeCaptures(p.Alloc, selected.Captures)
			return true
		}
		freeCaptures(p.Alloc, selected.Captures)
	}
	for i := range entry.Node.Dynamic {
		dependency := entry.Node.Dynamic[i]
		if slices.Contains(entry.Node.OrderOnly, dependency) {
			continue
		}
		index := p.instanceIndex(dependency)
		if index >= 0 && p.Instances[index].Rule.Kind == rule.TaskRule {
			return true
		}
		if index >= 0 && p.Instances[index].Rule.Kind == rule.CachedTaskRule && p.cacheBlockedByBareTask(&p.Instances[index]) {
			return true
		}
	}
	return false
}

func (p *Program) emitCachedLog(entry *instance, kind EventKind, data []byte, truncated bool) {
	if len(data) == 0 && !truncated {
		return
	}
	event := Event{Kind: kind, Target: entry.Plan.Target, Key: entry.Node.Key, NodeID: entry.Node.ID, Generation: entry.Node.Generation, Attempt: entry.Node.Attempt, Cached: true, Truncated: truncated}
	if len(data) != 0 {
		event.Data = slices.Clone(data)
	}
	p.emit(event)
}

func hasPublication(effects []eval.Effect) bool {
	for i := range effects {
		if effects[i].Kind == eval.EffectPublication {
			return true
		}
	}
	return false
}
func publicationSpan(effects []eval.Effect) diagnostic.Span {
	for i := range effects {
		if effects[i].Kind == eval.EffectPublication {
			return diagnostic.Span{Start: effects[i].Span.Start, End: effects[i].Span.End}
		}
	}
	return diagnostic.Span{}
}
func validateEffects(a mem.Allocator, entry *instance, effects []eval.Effect) diagnostic.Diagnostic {
	if hasPublication(effects) && (entry.Rule.Kind != rule.FileRule || len(entry.Plan.Outputs) != 1) {
		return failureAt(a, "EXPR_INVALID", publicationSpan(effects), "publishing a body value requires one file output")
	}
	return diagnostic.Diagnostic{}
}

func (p *Program) commitEffects(entry *instance, effects []eval.Effect, writePaths []string, dryRun bool) diagnostic.Diagnostic {
	writeIndex := 0
	for _, effect := range effects {
		span := diagnostic.Span{Start: effect.Span.Start, End: effect.Span.End}
		p.emit(Event{Kind: Effect, Target: entry.Plan.Target, Key: entry.Node.Key, NodeID: entry.Node.ID, Generation: entry.Node.Generation, Attempt: entry.Node.Attempt, RequestID: entry.Node.HostRequestID, Span: span, Data: slices.Clone(effect.Data), Effect: effectName(effect.Kind)})
		switch effect.Kind {
		case eval.EffectOut:
			p.emitNode(entry.Node, entry.Plan.Target, Stdout, span, effect.Data)
			if entry.Rule.Kind == rule.CachedTaskRule {
				p.cacheAppend(&entry.CacheStdout, &entry.CacheStdoutTruncated, effect.Data, p.Options.CacheRetainBytes)
			}
		case eval.EffectErr:
			p.emitNode(entry.Node, entry.Plan.Target, Stderr, span, effect.Data)
			if entry.Rule.Kind == rule.CachedTaskRule {
				p.cacheAppend(&entry.CacheStderr, &entry.CacheStderrTruncated, effect.Data, p.Options.CacheRetainBytes)
			}
		case eval.EffectWrite, eval.EffectPublication:
			var output string
			if effect.Kind == eval.EffectPublication {
				output = entry.Plan.Outputs[0]
			} else {
				if writeIndex >= len(writePaths) {
					return failure(p.Alloc, "FS_ERR", "missing write path")
				}
				output = writePaths[writeIndex]
				writeIndex++
			}
			if !dryRun {
				name := p.canonicalTarget(output, true)
				ok := p.mkdirParent(name) && p.Host.WriteFileAtomic(name, effect.Data, 0o644, false) == nil
				mem.FreeString(p.Alloc, name)
				if !ok {
					return failure(p.Alloc, "FS_ERR", "cannot write file")
				}
			}
		}
	}
	return diagnostic.Diagnostic{}
}

func effectName(kind eval.EffectKind) string {
	if kind == eval.EffectProcessWrite {
		return "process-write"
	}
	if kind == eval.EffectOut {
		return "out"
	}
	if kind == eval.EffectErr {
		return "err"
	}
	if kind == eval.EffectPublication {
		return "publish"
	}
	return "write"
}

func (p *Program) resolveInputs(c *core.EngineContext, entry *instance) inputsResult {
	index := p.instanceIndex(entry.Node)
	if !hasExpressionInput(entry.Rule) {
		return inputsResult{Inputs: entry.Plan.Inputs, ResourceInputs: entry.Plan.ResourceInputs}
	}
	var inputs []string
	var dynamicInputs []string
	var resourceInputs []PlanInput
	authored := entry.Rule
	group := 1
	for i := range authored.Inputs {
		if i > 0 && authored.Inputs[i-1].SequenceEnd {
			group++
			if !p.Instances[index].Inspection {
				requested := p.requestInputs(c, index, inputs, resourceInputs)
				if requested.Waiting || requested.Diagnostic.Code != "" {
					freeStrings(p.Alloc, inputs)
					freeStrings(p.Alloc, dynamicInputs)
					freePlanInputs(p.Alloc, resourceInputs, true)
					return requested
				}
			}
		}
		// A prior expression/barrier can grow the instance slice.
		entry = &p.Instances[index]
		input := authored.Inputs[i]
		if input.Kind != rule.InputExpression && input.Kind != rule.InputString && input.Kind != rule.InputWildcard {
			inputs = append(inputs, p.renderStaticInput(input, entry.Captures))
			text := inputs[len(inputs)-1]
			kind := core.ResourceTarget
			if input.Kind == rule.InputPath {
				kind = core.ResourceFile
			}
			resourceInputs = append(resourceInputs, PlanInput{OrderOnly: input.OrderOnly, SequenceEnd: input.SequenceEnd, Group: group, Display: cloneText(p.Alloc, text), Key: core.NewResourceKey(p.Alloc, kind, text)})
			continue
		}
		if input.Template == nil || (input.Kind == rule.InputExpression && (len(input.Template.Parts) != 1 || (input.Template.Parts[0].Kind != template.Expression && input.Template.Parts[0].Kind != template.Reference) || input.Template.Parts[0].Expr == nil)) {
			freeStrings(p.Alloc, inputs)
			freeStrings(p.Alloc, dynamicInputs)
			freePlanInputs(p.Alloc, resourceInputs, true)
			return inputsResult{Diagnostic: failure(p.Alloc, "EXPR_INVALID", "invalid rule input expression")}
		}
		values, outputs := makeRuleInputValues(p.Alloc, inputs, resourceInputs), makeValues(p.Alloc, entry.Plan.Outputs)
		dependencyState := renderDependencyState{Program: p, Index: index, Inspection: entry.Inspection}
		captures := captureValues(p.Alloc, entry.Captures)
		defer freeValues(p.Alloc, captures)
		context := &eval.Context{Program: p.Eval, Engine: c, Scope: p.Eval.Scope, Run: p.Alloc, Cwd: p.Options.Directory, Environment: entry.Environment, HasEnvironment: entry.EnvironmentClaimed, Source: p.Parsed.Source.Name, Grants: p.Options.Grants, Args: p.Eval.DefinitionArgs, HasArgs: p.Eval.DefinitionArgsSet, Phase: eval.ResolvingPhase, ResolverState: &dependencyState, DependencyObserver: observeRenderDependency, OperationObserver: observeRenderOperation, ToolResolver: resolveRenderTool, RuleFrames: []eval.RuleFrame{{Inputs: values, Outputs: outputs, Captures: captures}}}
		if entry.Inspection {
			context.Environment, context.HasEnvironment = p.Options.Environment, p.Options.Environment != nil
		}
		p.bindDefinitionEnvironment(context)
		scope := p.ruleScope(context, entry.Rule, entry.Captures, entry.Plan.Arguments)
		context.Scope = scope
		result := p.evaluateInput(input, context)
		scope.Free()
		freeValues(p.Alloc, values)
		freeValues(p.Alloc, outputs)
		if context.PhaseInvalid() || len(context.Effects) != 0 {
			eval.FreeEffects(p.Alloc, context.Effects)
			d := result.Diagnostic
			result.Diagnostic = diagnostic.Diagnostic{}
			result.Free(p.Alloc)
			freeStrings(p.Alloc, inputs)
			freeStrings(p.Alloc, dynamicInputs)
			freePlanInputs(p.Alloc, resourceInputs, true)
			if d.Code != "" {
				return inputsResult{Diagnostic: d}
			}
			return inputsResult{Diagnostic: failure(p.Alloc, "PHASE_INVALID", "build effects are invalid while planning")}
		}
		if result.Waiting {
			freeStrings(p.Alloc, inputs)
			freeStrings(p.Alloc, dynamicInputs)
			freePlanInputs(p.Alloc, resourceInputs, true)
			return inputsResult{Waiting: true}
		}
		if result.Diagnostic.Code != "" {
			freeStrings(p.Alloc, inputs)
			freeStrings(p.Alloc, dynamicInputs)
			freePlanInputs(p.Alloc, resourceInputs, true)
			return inputsResult{Diagnostic: result.Diagnostic}
		}
		before := len(inputs)
		if d := p.appendInputValue(&inputs, &resourceInputs, result.Value); d.Code != "" {
			result.Value.Free(p.Alloc)
			freeStrings(p.Alloc, inputs)
			freeStrings(p.Alloc, dynamicInputs)
			freePlanInputs(p.Alloc, resourceInputs, true)
			return inputsResult{Diagnostic: d}
		}
		result.Value.Free(p.Alloc)
		for j := before; j < len(resourceInputs); j++ {
			resourceInputs[j].OrderOnly = input.OrderOnly
			resourceInputs[j].Computed = true
			resourceInputs[j].Group = group
		}
		if input.SequenceEnd && len(resourceInputs) > before {
			resourceInputs[len(resourceInputs)-1].SequenceEnd = true
		}
		for j := before; j < len(inputs); j++ {
			dynamicInputs = append(dynamicInputs, cloneText(p.Alloc, inputs[j]))
		}
	}
	// Dependency discovery can append rule instances, invalidating the entry
	// pointer passed by the producer. Reacquire it by stable node identity.
	if index < 0 || index >= len(p.Instances) {
		freeStrings(p.Alloc, inputs)
		freeStrings(p.Alloc, dynamicInputs)
		freePlanInputs(p.Alloc, resourceInputs, true)
		return inputsResult{Diagnostic: failure(p.Alloc, "HOST_FAIL", "input resolver instance disappeared")}
	}
	entry = &p.Instances[index]
	freeStrings(p.Alloc, entry.Plan.ResolvedInputs)
	freePlanInputs(p.Alloc, entry.Plan.ResolvedResourceInputs, true)
	entry.Plan.ResolvedInputs = cloneStrings(p.Alloc, inputs)
	entry.Plan.ResolvedResourceInputs = clonePlanInputs(p.Alloc, resourceInputs)
	entry.Plan.Resolved = true
	return inputsResult{Inputs: inputs, DynamicInputs: dynamicInputs, ResourceInputs: resourceInputs, Owned: true}
}

func (p *Program) appendInputValue(inputs *[]string, resourceInputs *[]PlanInput, value core.Value) diagnostic.Diagnostic {
	a := p.Alloc
	if value.Kind == core.Nil {
		return diagnostic.Diagnostic{}
	}
	if value.IsPathText() || value.Kind == core.Pattern {
		name := value.Text
		if strings.HasPrefix(name, "~/") {
			var ok bool
			name, ok = p.expandInvocationHome(name)
			if !ok {
				return failure(a, "RES_INVALID", "home-relative input requires an absolute HOME")
			}
		}
		text := cloneText(a, name)
		*inputs = append(*inputs, text)
		*resourceInputs = append(*resourceInputs, PlanInput{Display: cloneText(a, text), Key: core.NewResourceKey(a, core.ResourceTarget, text)})
		return diagnostic.Diagnostic{}
	}
	if value.Kind == core.Resource {
		key := value.Resource()
		text := cloneText(a, key.Name)
		*inputs = append(*inputs, text)
		*resourceInputs = append(*resourceInputs, PlanInput{Display: cloneText(a, text), Key: key.Clone(a)})
		return diagnostic.Diagnostic{}
	}
	if value.Kind != core.List {
		return failure(a, "EXPR_INVALID", "rule input expression must produce strings, resources, lists, or nil")
	}
	for i := range value.List {
		if d := p.appendInputValue(inputs, resourceInputs, value.List[i]); d.Code != "" {
			return d
		}
	}
	return diagnostic.Diagnostic{}
}

func cloneStrings(a mem.Allocator, values []string) []string {
	var out []string
	for i := range values {
		out = append(out, cloneText(a, values[i]))
	}
	return out
}
func clonePlanInputs(a mem.Allocator, values []PlanInput) []PlanInput {
	var out []PlanInput
	for i := range values {
		out = append(out, PlanInput{OrderOnly: values[i].OrderOnly, SequenceEnd: values[i].SequenceEnd, Group: values[i].Group, Computed: values[i].Computed, Display: cloneText(a, values[i].Display), Key: values[i].Key.Clone(a)})
	}
	return out
}

func makeValues(a mem.Allocator, names []string) []core.Value {
	var out []core.Value
	for i := range names {
		out = append(out, core.NewString(a, names[i]))
	}
	return out
}
func freeValues(a mem.Allocator, values []core.Value) {
	for i := range values {
		values[i].Free(a)
	}
	mem.FreeSlice(nil, values)
}
func freeStrings(a mem.Allocator, values []string) {
	for i := range values {
		mem.FreeString(a, values[i])
	}
	mem.FreeSlice(nil, values)
}
func freeOwnedStrings(a mem.Allocator, values []string, owned bool) {
	if owned {
		freeStrings(a, values)
	}
}
func freePlanInputs(a mem.Allocator, values []PlanInput, owned bool) {
	if !owned {
		return
	}
	for i := range values {
		mem.FreeString(a, values[i].Display)
		values[i].Key.Free(a)
	}
	mem.FreeSlice(nil, values)
}

func (p *Program) mkdirParent(name string) bool {
	parent := ""
	if core.IsResourceURIName(name) {
		parsed := core.ParseResourceURI(mem.System, name)
		if parsed.Error != "" {
			parsed.URI.Free()
			return false
		}
		if parsed.URI.Scheme == "mem" {
			parsed.URI.Free()
			return true
		}
		// Traverse decoded path segments, then retain URI identity for the host.
		// path.Dir on the whole URI collapses :// and creates local "file:" trees.
		directory := path.Dir(parsed.URI.Path)
		mem.FreeString(mem.System, parsed.URI.Path)
		parsed.URI.Path = directory
		if directory == "/" {
			parsed.URI.Free()
			return true
		}
		parent = parsed.URI.Canonical(mem.System)
		parsed.URI.Free()
	} else {
		parent = path.Dir(name)
	}
	defer mem.FreeString(mem.System, parent)
	if parent == "." || parent == "/" {
		return true
	}
	info := p.Host.Stat(parent)
	if info.Exists {
		return info.Info.IsDir
	}
	// The recursive walk is deliberately lexical; output paths have already been normalized.
	if !p.mkdirParent(parent) {
		return false
	}
	if p.Host.Mkdir(parent, 0o755) == nil {
		return true
	}
	info = p.Host.Stat(parent)
	return info.Exists && info.Info.IsDir
}

// Automatic input selectors expose content inputs only; order-only inputs still
// appear in plans and remain scheduling prerequisites.
// ruleInputFiles selects the consumed inputs that name files, not logical targets.
func ruleInputFiles(names []string, resources []PlanInput) []string {
	var files []string
	for i := range names {
		if i < len(resources) && !resources[i].OrderOnly && resources[i].Key.Kind == core.ResourceFile {
			files = append(files, names[i])
		}
	}
	return files
}

func makeRuleInputValues(a mem.Allocator, names []string, resources []PlanInput) []core.Value {
	var out []core.Value
	for i := range names {
		if i < len(resources) && resources[i].OrderOnly {
			continue
		}
		out = append(out, core.NewString(a, names[i]))
	}
	return out
}
