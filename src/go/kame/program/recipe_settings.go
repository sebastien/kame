package program

import (
	"kame/core"
	"kame/diagnostic"
	"kame/host"
	"kame/internal/mem"
	"kame/lang/eval"
	"kame/lang/expr"
	"kame/lang/rule"
	"kame/lang/script"
	"kame/lang/source"
	"slices"
	"strconv"
	"strings"
)

type recipeSettingsResolver struct {
	Program      *Program
	Resolving    []string
	Dependencies []string
}

func invocationRecipePath(a mem.Allocator, retry int) string {

	return cloneText(a, "recipe/"+strconv.Itoa(retry))
}

func resolveRecipeDefinition(value any, key core.ResourceKey, c *eval.Context) eval.Result {
	state := value.(*recipeSettingsResolver)
	if slices.Contains(state.Resolving, key.Name) {
		return eval.Result{Diagnostic: failure(state.Program.Alloc, "DEP_CYCLE", "definition cycle")}
	}
	if !slices.Contains(state.Dependencies, key.Name) {
		state.Dependencies = append(state.Dependencies, cloneText(state.Program.Alloc, key.Name))
	}
	state.Resolving = append(state.Resolving, key.Name)
	r := state.Program.Eval.EvaluateDefinition(key, c)
	state.Resolving = state.Resolving[:len(state.Resolving)-1]
	return r
}

// Settings are evaluated in planning policy before any dependency recipe runs.
// Registration remains pure; the producer later observes reached definitions.
func (p *Program) recipeSettings(index int) diagnostic.Diagnostic {
	entry := &p.Instances[index]
	mem.FreeString(p.Alloc, entry.Executor)
	mem.FreeString(p.Alloc, entry.ExecutorVersion)
	entry.Executor = cloneText(p.Alloc, "local")
	entry.ExecutorVersion = cloneText(p.Alloc, "local-v1")
	state := recipeSettingsResolver{Program: p}
	c := &eval.Context{Program: p.Eval, Scope: p.Eval.Scope, Run: p.Alloc, Cwd: p.Options.Directory, Source: p.Parsed.Source.Name, Grants: p.Options.Grants, Args: p.Eval.DefinitionArgs, HasArgs: p.Eval.DefinitionArgsSet, Phase: eval.PlanningPhase, ResolveDefinition: resolveRecipeDefinition, ResolverState: &state}
	scope := p.ruleScope(c, entry.Rule, entry.Captures, entry.Plan.Arguments)
	c.Scope = scope
	defer scope.Free()
	defer p.freeSettingsContext(&state, c)
	freeStrings(p.Alloc, entry.SettingsDependencies)
	entry.SettingsDependencies = nil
	defer p.saveSettingsDependencies(index, &state)
	var shell core.Value
	var metadata core.Value
	if entry.Rule.Metadata != nil {
		r := p.Eval.EvaluateWith(entry.Rule.Metadata, c)
		if r.Waiting || r.Diagnostic.Code != "" {
			return p.settingsFailure(&r, c)
		}
		metadata = r.Value
	}
	defer metadata.Free(p.Alloc)
	if c.PhaseInvalid() || len(c.Effects) != 0 {
		return failureAt(p.Alloc, "PHASE_INVALID", diagnostic.Span{Start: entry.Rule.Header.Start, End: entry.Rule.Header.End}, "recipe settings cannot perform effects")
	}
	if entry.Rule.Kind == rule.ServiceRule {
		span := diagnostic.Span{Start: entry.Rule.Header.Start, End: entry.Rule.Header.End}
		if entry.Rule.Metadata != nil {
			span = diagnostic.Span{Start: entry.Rule.Metadata.Span.Start, End: entry.Rule.Metadata.Span.End}
		}
		var config ServiceConfig
		d := parseServiceConfig(p.Alloc, metadata, span, &config)
		if d.Code != "" {
			return d
		}
		entry.Service.Free(p.Alloc)
		entry.Service = config
	}
	explicit := false
	for i := range metadata.Record {
		field := metadata.Record[i]
		if field.Key == "executor" {
			if entry.Rule.Kind != rule.FileRule {
				continue
			}
			if field.Value.Kind != core.String || strings.IndexByte(field.Value.Text, 0) >= 0 {
				return failure(p.Alloc, "EXPR_INVALID", "executor metadata requires a local or registered remote executor string")
			}
			if field.Value.Text == "local" {
				continue
			}
			if !strings.HasPrefix(field.Value.Text, "remote:") || len(field.Value.Text) == len("remote:") {
				return failure(p.Alloc, "EXPR_INVALID", "executor metadata must be local or remote:NAME")
			}
			name := field.Value.Text[len("remote:"):]
			found := false
			for j := range p.Options.RemoteExecutors {
				executor := p.Options.RemoteExecutors[j]
				if executor.Name == name && executor.Version != "" {
					mem.FreeString(p.Alloc, entry.Executor)
					mem.FreeString(p.Alloc, entry.ExecutorVersion)
					entry.Executor = cloneText(p.Alloc, executor.Name)
					entry.ExecutorVersion = cloneText(p.Alloc, executor.Version)
					found = true
					break
				}
			}
			if !found {
				return failure(p.Alloc, "FEATURE_UNSUP", "remote executor is not configured: "+name)
			}
		}
		if field.Key == "shell" {
			shell, explicit = field.Value, true
		}
	}
	var global eval.Result
	if entry.Rule.BodyExpression == nil && !explicit && p.Eval.Definition("SHELL") != nil {
		key := core.ResourceKey{Kind: core.ResourceDefinition, Name: "SHELL"}
		global = resolveRecipeDefinition(&state, key, c)
		if global.Waiting || global.Diagnostic.Code != "" {
			return p.settingsFailure(&global, c)
		}
		shell, explicit = global.Value, true
	}
	defer global.Free(p.Alloc)
	if c.PhaseInvalid() || len(c.Effects) != 0 {
		return failureAt(p.Alloc, "PHASE_INVALID", diagnostic.Span{Start: entry.Rule.Header.Start, End: entry.Rule.Header.End}, "recipe settings cannot perform effects")
	}
	freeStrings(p.Alloc, entry.Shell)
	entry.Shell = nil
	entry.Kash = false
	expr.Free(p.Alloc, entry.KameExpression)
	entry.KameExpression = nil
	expressionBody := entry.Rule.BodyExpression != nil
	if expressionBody {
		if entry.Rule.Kind != rule.FileRule || len(entry.Plan.Outputs) != 1 || entry.Executor != "local" {
			return failureAt(p.Alloc, "EXPR_INVALID", diagnostic.Span{Start: entry.Rule.Header.Start, End: entry.Rule.Header.End}, "expression body requires exactly one local file output")
		}
		entry.KameExpression = expr.Clone(p.Alloc, entry.Rule.BodyExpression)
	} else if explicit {
		if p.Eval.IsKashSelector(shell) {
			entry.Kash = true
		} else if shell.Kind == core.String && shell.Text != "" && strings.IndexByte(shell.Text, 0) < 0 {
			entry.Shell = append(entry.Shell, cloneText(p.Alloc, shell.Text))
			entry.Shell = append(entry.Shell, cloneText(p.Alloc, "-c"))
		} else if shell.Kind == core.List && len(shell.List) != 0 {
			for i := range shell.List {
				v := shell.List[i]
				if v.Kind != core.String || strings.IndexByte(v.Text, 0) >= 0 || (i == 0 && v.Text == "") {
					return failureAt(p.Alloc, "EXPR_INVALID", diagnostic.Span{Start: entry.Rule.Header.Start, End: entry.Rule.Header.End}, "shell requires kash, an executable string, or a nonempty string argv list")
				}
				entry.Shell = append(entry.Shell, cloneText(p.Alloc, v.Text))
			}
		} else {
			return failureAt(p.Alloc, "EXPR_INVALID", diagnostic.Span{Start: entry.Rule.Header.Start, End: entry.Rule.Header.End}, "shell requires kash, an executable string, or a nonempty string argv list")
		}
	} else {
		entry.Kash = true
	}
	if !entry.Kash && !expressionBody {
		for i := range entry.Rule.RecipeDiagnostics {
			d := entry.Rule.RecipeDiagnostics[i]
			if d.Severity >= source.Error {
				return failureAt(p.Alloc, d.Code, diagnostic.Span{Start: d.Span.Start, End: d.Span.End}, d.Message)
			}
		}
	}
	freeStrings(p.Alloc, entry.MetadataEnvironment)
	entry.MetadataEnvironment = nil
	for i := range metadata.Record {
		field := metadata.Record[i]
		if field.Key != "env" {
			continue
		}
		if field.Value.Kind != core.Record {
			return failureAt(p.Alloc, "EXPR_INVALID", diagnostic.Span{Start: entry.Rule.Metadata.Span.Start, End: entry.Rule.Metadata.Span.End}, "env metadata requires a record of strings")
		}
		for j := range field.Value.Record {
			assignment := field.Value.Record[j]
			if !validEnvironmentName(assignment.Key) || assignment.Value.Kind != core.String || strings.IndexByte(assignment.Value.Text, 0) >= 0 {
				return failureAt(p.Alloc, "EXPR_INVALID", diagnostic.Span{Start: entry.Rule.Metadata.Span.Start, End: entry.Rule.Metadata.Span.End}, "env metadata requires valid names and string values without NUL")
			}
			entry.MetadataEnvironment = append(entry.MetadataEnvironment, cloneText(p.Alloc, assignment.Key+"="+assignment.Value.Text))
		}
	}
	if c.PhaseInvalid() || len(c.Effects) != 0 {
		return failureAt(p.Alloc, "PHASE_INVALID", diagnostic.Span{Start: entry.Rule.Header.Start, End: entry.Rule.Header.End}, "recipe settings cannot perform effects")
	}
	if d := p.environmentAuthority(entry, metadata); d.Code != "" {
		return d
	}
	return p.terminalSettings(entry, metadata)
}

func (p *Program) environmentAuthority(entry *instance, metadata core.Value) diagnostic.Diagnostic {
	entry.EnvironmentRead, entry.EnvironmentUnset = nil, nil
	for _, setting := range metadata.Record {
		if setting.Key != "authority" {
			continue
		}
		span := diagnostic.Span{Start: entry.Rule.Metadata.Span.Start, End: entry.Rule.Metadata.Span.End}
		if setting.Value.Kind != core.Record {
			return failureAt(p.Alloc, "EXPR_INVALID", span, "authority metadata requires a record")
		}
		for _, field := range setting.Value.Record {
			var names *[]string
			switch field.Key {
			case "read":
				names = &entry.EnvironmentRead
			case "unset":
				names = &entry.EnvironmentUnset
			default:
				return failureAt(p.Alloc, "EXPR_INVALID", span, "authority metadata accepts only read and unset")
			}
			if field.Value.Kind != core.List {
				return failureAt(p.Alloc, "EXPR_INVALID", span, "authority requires a list of environment names")
			}
			for _, value := range field.Value.List {
				if value.Kind != core.String || !validEnvironmentName(value.Text) || slices.Contains(*names, value.Text) {
					return failureAt(p.Alloc, "EXPR_INVALID", span, "authority requires distinct valid environment names")
				}
				*names = append(*names, strings.Clone(value.Text))
			}
		}
	}
	return diagnostic.Diagnostic{}
}

// terminalSettings validates the tty and foreground metadata of 051. Only
// true and false are valid; absence is false, and foreground needs tty.
// Kash recipes receive the grant; other recipe bodies cannot apply it.
func (p *Program) terminalSettings(entry *instance, metadata core.Value) diagnostic.Diagnostic {
	entry.Terminal = eval.TerminalAuthority{}
	span := diagnostic.Span{Start: entry.Rule.Header.Start, End: entry.Rule.Header.End}
	if entry.Rule.Metadata != nil {
		span = diagnostic.Span{Start: entry.Rule.Metadata.Span.Start, End: entry.Rule.Metadata.Span.End}
	}
	for i := range metadata.Record {
		field := metadata.Record[i]
		if field.Key != "tty" && field.Key != "foreground" {
			continue
		}
		if field.Value.Kind != core.Bool {
			return failureAt(p.Alloc, "EXPR_INVALID", span, field.Key+" metadata requires true or false")
		}
		if field.Key == "tty" {
			entry.Terminal.TTY = field.Value.Bool
		} else {
			entry.Terminal.Foreground = field.Value.Bool
		}
	}
	if entry.Terminal.Foreground && !entry.Terminal.TTY {
		return failureAt(p.Alloc, "EXPR_INVALID", span, "foreground metadata requires tty: true")
	}
	// A declaration without a body has no recipe to authorize.
	if entry.Terminal.TTY && !entry.Kash && (len(entry.Rule.Body) != 0 || entry.Rule.BodyExpression != nil) {
		return failureAt(p.Alloc, "FEATURE_UNSUP", span, "terminal handoff requires a Kash recipe")
	}
	return diagnostic.Diagnostic{}
}

func (p *Program) freeSettingsContext(state *recipeSettingsResolver, c *eval.Context) {
	mem.FreeSlice(nil, state.Resolving)
	eval.FreeEffects(p.Alloc, c.Effects)
	freeStrings(p.Alloc, c.WritePaths)
}

func (p *Program) saveSettingsDependencies(index int, state *recipeSettingsResolver) {
	p.Instances[index].SettingsDependencies = state.Dependencies
}

func (p *Program) settingsFailure(r *eval.Result, c *eval.Context) diagnostic.Diagnostic {
	d := r.Diagnostic
	r.Diagnostic = diagnostic.Diagnostic{}
	r.Free(p.Alloc)
	if d.Code != "" {
		return d
	}
	if c.PhaseInvalid() {
		return failure(p.Alloc, "PHASE_INVALID", "recipe settings cannot perform effects")
	}
	return failure(p.Alloc, "EXPR_INVALID", "recipe settings could not be resolved without effects")
}

func validEnvironmentName(name string) bool {
	if name == "" {
		return false
	}
	for i := range name {
		b := name[i]
		if b == '_' || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (i > 0 && b >= '0' && b <= '9') {
			continue
		}
		return false
	}
	return true
}

func (p *Program) environmentFailure(index int, message string) diagnostic.Diagnostic {
	d := p.Instances[index].SettingsDiagnostic
	if d.Code != "" {
		return d.Clone(p.Alloc)
	}
	return failure(p.Alloc, "ENV_CONFLICT", message)
}

// Recipe execution retains its rule frame across structured evaluation.
func (p *Program) kashContext(c *core.EngineContext, index int) *eval.Context {
	entry := &p.Instances[index]
	names, resources := entry.Plan.Inputs, entry.Plan.ResourceInputs
	if entry.Plan.Resolved {
		names, resources = entry.Plan.ResolvedInputs, entry.Plan.ResolvedResourceInputs
	}
	inputs := makeRuleInputValues(p.Alloc, names, resources)
	outputs := makeValues(p.Alloc, entry.Plan.Outputs)
	state := mem.Alloc[renderDependencyState](p.Alloc)
	*state = renderDependencyState{Program: p, Index: index}
	frames := make([]eval.RuleFrame, 1)
	frames[0] = eval.RuleFrame{Inputs: inputs, InputFiles: ruleInputFiles(names, resources), Outputs: outputs, Captures: captureValues(p.Alloc, entry.Captures), FileRule: entry.Rule.Kind == rule.FileRule, ServiceRule: entry.Rule.Kind == rule.ServiceRule}
	if entry.NewerInputs != nil {
		for i := range entry.NewerInputs.Values {
			frames[0].NewerInputs = append(frames[0].NewerInputs, entry.NewerInputs.Values[i].Clone(p.Alloc))
		}
	}
	context := mem.Alloc[eval.Context](p.Alloc)
	*context = eval.Context{Program: p.Eval, Engine: c, Scope: p.Eval.Scope, Run: p.Alloc, Cwd: p.Options.Directory, Source: p.Parsed.Source.Name, Grants: p.Options.Grants, Environment: entry.Environment, HasEnvironment: true, TimeoutMS: p.Options.TimeoutMS, Args: p.Eval.DefinitionArgs, HasArgs: p.Eval.DefinitionArgsSet, Phase: eval.EvaluatePhase, ResolverState: state, DependencyObserver: observeRenderDependency, OperationObserver: observeRenderOperation, ToolResolver: resolveRenderTool, RuleFrames: frames}
	p.bindDefinitionEnvironment(context)
	context.Scope = p.ruleScope(context, entry.Rule, entry.Captures, entry.Plan.Arguments)
	context.RecipeNode = entry.Node.ID
	context.RecipeOutput = func(effect eval.Effect) {
		p.commitEffects(&p.Instances[index], []eval.Effect{effect}, nil, false)
	}
	context.WriteObserver = p.bodyWriteObserver(index)
	context.SourceOrigin = entry.Rule.SourceOrigin
	context.Unit = &eval.ExecutionUnit{}
	context.EnvironmentUnset = entry.EnvironmentUnset
	if len(entry.EnvironmentRead) != 0 {
		context.Grants = append(slices.Clone(context.Grants), eval.Grant{Capability: eval.Env, Names: entry.EnvironmentRead})
	}
	context.Terminal = entry.Terminal
	if context.Terminal.TTY {
		context.Terminal.StageTTY, context.Terminal.StageForeground = kashUsesSetup(p.Alloc, entry.Script, "tty"), kashUsesSetup(p.Alloc, entry.Script, "foreground")
	}
	return context
}

// kashUsesSetup reports whether any stage of a recipe's own Kash text sets key.
func kashUsesSetup(a mem.Allocator, text string, key string) bool {
	parsed := script.ParseKashRuleBody(a, "<recipe>", text)
	defer parsed.Free()
	for _, item := range parsed.Items {
		if expr.UsesSetup(item.Expression, key) || (item.Definition != nil && expr.UsesSetup(item.Definition.Expression, key)) {
			return true
		}
	}
	return false
}

func (p *Program) freeKashContext(context *eval.Context) {
	context.Scope.Free()
	for i := range context.RuleFrames {
		freeValues(p.Alloc, context.RuleFrames[i].Inputs)
		freeValues(p.Alloc, context.RuleFrames[i].Outputs)
		freeValues(p.Alloc, context.RuleFrames[i].NewerInputs)
		freeValues(p.Alloc, context.RuleFrames[i].Captures)
	}
	mem.FreeSlice(nil, context.RuleFrames)
	eval.FreeEffects(p.Alloc, context.Effects)
	freeStrings(p.Alloc, context.WritePaths)
	mem.Free(p.Alloc, context.ResolverState.(*renderDependencyState))
	mem.Free(p.Alloc, context)
}

// Direct Kash offsets map exactly back to the authored recipe bytes.
func (p *Program) kashDiagnostic(index int, d diagnostic.Diagnostic) diagnostic.Diagnostic {
	return p.kashDiagnosticText(index, p.Instances[index].Script, d)
}

func (p *Program) kashDiagnosticText(index int, text string, d diagnostic.Diagnostic) diagnostic.Diagnostic {
	if !d.Owned {
		d = d.Clone(p.Alloc)
	}
	entry := &p.Instances[index]
	authoredLocation := func(span diagnostic.Span) eval.Location {
		return p.targetLocation(rule.Target{SourceOrigin: entry.Rule.SourceOrigin, Span: source.Span{
			Start: kashAuthoredOffset(entry, text, span.Start), End: kashAuthoredOffset(entry, text, span.End),
		}})
	}
	for i := range d.Frames {
		frame := &d.Frames[i]
		if frame.Source != "<recipe>" {
			continue
		}
		location := authoredLocation(frame.Span)
		mem.FreeString(p.Alloc, frame.Source)
		frame.Source = cloneText(p.Alloc, location.Source)
		frame.SourceText = ""
		frame.Span = diagnostic.Span{Start: location.Span.Start, End: location.Span.End}
	}
	if d.Source == "" || d.Source == "<recipe>" {
		location := authoredLocation(d.Span)
		mem.FreeString(p.Alloc, d.Source)
		d.Source = cloneText(p.Alloc, location.Source)
		d.SourceText = ""
		d.Span = diagnostic.Span{Start: location.Span.Start, End: location.Span.End}
	}
	return d
}

func kashAuthoredOffset(entry *instance, text string, offset int) int {
	line, start := 0, 0
	for i := 0; i < len(text) && i < offset; i++ {
		if text[i] == '\n' {
			line++
			start = i + 1
		}
	}
	if line >= len(entry.LineSpans) {
		return entry.Rule.Header.End
	}
	span := entry.LineSpans[line]
	position := span.Start + offset - start
	if position > span.End {
		position = span.End
	}
	return position
}

func (p *Program) validateRenderedKash(index int, text string) diagnostic.Diagnostic {
	parsed := script.ParseKashRuleBody(p.Alloc, "<recipe>", text)
	defer parsed.Free()
	if len(parsed.Diagnostics) == 0 {
		return diagnostic.Diagnostic{}
	}
	sourceDiagnostic := parsed.Diagnostics[0]
	d := failureAt(p.Alloc, sourceDiagnostic.Code, diagnostic.Span{Start: sourceDiagnostic.Span.Start, End: sourceDiagnostic.Span.End}, sourceDiagnostic.Message)
	return p.kashDiagnosticText(index, text, d)
}

// Resume structured Kash work after each process or dependency completion.
// Freshness and cache checks have already selected this recipe for execution.
func (p *Program) continueKashRecipe(c *core.EngineContext, index int) core.ProducerResult {
	entry := &p.Instances[index]
	if p.Forwarding && entry.Rule.Kind == rule.FileRule && !entry.KashPrepared {
		if entry.KashPreparing {
			completion := c.Completion()
			if completion.RequestID == 0 {
				return core.ProducerWaiting
			}
			if completion.Diagnostic.Code != "" {
				p.failRule(c, index, completion.Diagnostic)
				return core.ProducerFailed
			}
			completion.Value.Free(p.Alloc)
			entry.KashPrepared, entry.KashPreparing = true, false
		} else {
			payload := host.RecipeExecutionPayload(p.Alloc, "", entry.Plan.Outputs, nil, nil)
			p.nextRequest++
			p.Outbound = append(p.Outbound, host.Request{ID: p.nextRequest, NodeID: c.NodeID(), Generation: c.Generation(), Attempt: c.Attempt(), Kind: host.RequestPrepareOutputs, Payload: payload})
			c.Submit(p.nextRequest)
			entry.KashPreparing = true
			return core.ProducerSubmitted
		}
	}
	if entry.KashContext == nil {
		entry.KashContext = p.kashContext(c, index)
		entry.KashContext.Resume(c)
		// A cache, timing, or output-preparation completion belongs to the producer.
		entry.KashContext.TakeCompletion()
	} else {
		entry.KashContext.Resume(c)
	}
	context := entry.KashContext
	eval.FreeEffects(p.Alloc, context.Effects)
	freeStrings(p.Alloc, context.WritePaths)
	context.Effects, context.WritePaths = nil, nil
	callPath := invocationRecipePath(p.Alloc, entry.retryCount)
	context.CallPath = callPath
	defer mem.FreeString(p.Alloc, callPath)
	result := p.Eval.RunKash(entry.Script, context, entry.Rule.Header)
	defer result.Free(p.Alloc)
	if result.Waiting {
		return core.ProducerWaiting
	}
	entry = &p.Instances[index]
	entry.KashRunning = false
	if result.Diagnostic.Exit.Requested {
		status := result.Diagnostic.Exit.Status
		if result.Diagnostic.ExitOnly() && status == 0 {
			result.Diagnostic.Free(p.Alloc)
		} else {
			if result.Diagnostic.ExitOnly() {
				result.Diagnostic.Free(p.Alloc)
				result.Diagnostic = failure(p.Alloc, "RECIPE_FAIL", "recipe exited unsuccessfully")
				result.Diagnostic.Cause = diagnostic.Cause{Kind: cloneText(p.Alloc, "exit"), HasStatus: true, Status: status}
			}
			result.Diagnostic.Exit = diagnostic.Termination{}
		}
	}
	if result.Diagnostic.Code != "" {
		if entry.retryCount < p.Options.RetryCount && !result.Diagnostic.Protected && result.Diagnostic.Code != "EXEC_CANCELLED" && result.Diagnostic.Code != "PARSE_ERR" {
			entry.retryCount++
			mem.FreeSlice(nil, entry.CacheStdout)
			mem.FreeSlice(nil, entry.CacheStderr)
			entry.CacheStdout, entry.CacheStderr = nil, nil
			entry.CacheStdoutTruncated, entry.CacheStderrTruncated = false, false
			entry.KashRunning = true
			result.Free(p.Alloc)
			return p.continueKashRecipe(c, index)
		}
		d := p.kashDiagnostic(index, result.Diagnostic)
		result.Diagnostic = diagnostic.Diagnostic{}
		p.failRule(c, index, d)
		return core.ProducerFailed
	}
	mem.FreeString(p.Alloc, entry.Script)
	entry.Script = ""
	if result.Returned && result.Value.Kind != core.Nil {
		span := entry.Rule.Header
		if entry.Rule.Kind != rule.FileRule || len(entry.Plan.Outputs) != 1 {
			d := failureAt(p.Alloc, "EXPR_INVALID", diagnostic.Span{Start: span.Start, End: span.End}, "returning an artifact value requires one file output")
			p.failRule(c, index, d)
			return core.ProducerFailed
		}
		effect, d := p.ruleBodyOutput(result.Value, span)
		if d.Code != "" {
			p.failRule(c, index, d)
			return core.ProducerFailed
		}
		context.Effects = append(context.Effects, effect)
	}
	if d := validateEffects(p.Alloc, entry, context.Effects); d.Code != "" {
		p.failRule(c, index, d)
		return core.ProducerFailed
	}
	if p.Forwarding {
		pending := mem.Alloc[forwardEffectsState](p.Alloc)
		pending.WritePaths = cloneStrings(p.Alloc, context.WritePaths)
		for i := range context.Effects {
			effect := context.Effects[i]
			pending.Effects = append(pending.Effects, eval.Effect{Kind: effect.Kind, Span: effect.Span, Data: slices.Clone(effect.Data)})
		}
		entry.ForwardEffects = pending
		return p.continueForwardEffects(c, index)
	}
	if len(context.WritePaths) != 0 || hasPublication(context.Effects) {
		if d := p.beginOwnership(entry, "", context.Effects, context.WritePaths); d.Code != "" {
			p.failRule(c, index, d)
			return core.ProducerFailed
		}
	}
	if d := p.commitEffects(entry, context.Effects, context.WritePaths, false); d.Code != "" {
		p.failRule(c, index, d)
		return core.ProducerFailed
	}
	// An executed file recipe publishes its artifact path after verifying outputs.
	// finishRecipe also commits the existing cached-task key and context stamp.
	return p.finishRecipe(c, index, "")
}
