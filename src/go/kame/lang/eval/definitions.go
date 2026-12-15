package eval

import (
	"kame/core"
	"kame/diagnostic"
	"kame/host"
	"kame/internal/mem"
	"kame/lang/definition"
	"kame/lang/expr"
	"kame/lang/script"
	"kame/lang/source"
	"slices"
)

// RecordReaderCloser releases evaluator-owned record readers when a loop ends,
// is cancelled, or the execution boundary shuts down. ID zero releases all.
type RecordReaderCloser interface {
	CloseRecordReader(id int64)
}

type Program struct {
	generators map[*generator]struct{}
	// CommandAlias supplies driver-owned argv prefixes for literal command heads.
	// Prefixes are expanded once, before normal executable lookup and authorization.
	CommandAlias      func(any, string) []core.Value
	CommandAliasState any
	// SessionTool resolves live shell lookup to an owned explicit path before
	// dependency tracking, so changing PATH never invalidates running jobs.
	SessionTool      func(any, mem.Allocator, string, string) string
	SessionToolState any
	// SessionHistory emits rows for an interactive history command stage.
	SessionHistory func(scope string) string
	ToolOverrides  []string // Borrowed invocation configuration.
	// ExitBoundary is enabled only by a host runtime establishing an execution boundary.
	ExitBoundary       bool
	StreamStates       []*captureState
	OperationFunctions []*Function
	kashSelector       *Function
	Modules            []*kashModule
	ConstructedRules   []*ConstructedRule
	authoredImports    []*authoredImport
	sourceRequests     map[string]bool
	ModuleEnvironment  []string // Borrowed invocation configuration used for home-relative imports.
	ModuleWatch        bool
	NextScriptGroup    int64
	DeferScopes        []*DeferScope
	DeferStopping      bool
	// ProcessesQuiet must wait for host terminal delivery, not just node cancellation.
	ProcessesQuiet      func(any, int64, int64) bool
	ProcessesQuietState any
	// DryRun suppresses invocation-owned process, write and output effects.
	DryRun       bool
	CaptureLimit int
	// GeneratedFile identifies reads that may be deferred during dry-run.
	GeneratedFile      func(any, string) bool
	GeneratedFileState any
	Alloc              mem.Allocator
	Engine             *core.Engine
	Script             *script.Script
	Registry           *Registry
	Requests           *host.Queue
	commandOutputs     map[int64]*commandOutput
	Scope              *Scope
	declarationScopes  []*Scope
	declarationValues  map[string]definition.Override
	// Explicit CLI definition overrides take precedence over target KAME_NAME values.
	explicitDefinitionOverrides []string
	// Definitions is the canonical lookup list, borrowing authored ASTs, aggregates,
	// or literal replacements owned by their engine-node states.
	Definitions []*definition.Definition
	// Aggregates retains ownership even when a literal replaces the canonical AST.
	Aggregates          []*definition.Definition
	Nodes               []definitionNode
	Diagnostics         []diagnostic.Diagnostic
	OperationStates     []operationState
	operationStateIndex map[operationStateKey]int
	// environmentDigest* memoize the memo-scope digest of one immutable snapshot.
	environmentDigestInput []string
	environmentDigestValue core.Signature
	// processEnvironment* memoize the process-environment observation signature.
	processEnvironmentBase  *string
	processEnvironmentLen   int
	processEnvironmentValue core.Signature
	OperationMemos          []*operationMemo
	memoValidations         memoValidations
	spareOperandPair        []core.Value // empty slots; kept on the program because contexts can be copied
	spareCallArgs           []core.Value
	spareCallScope          *Scope
	Processes               []*processTask
	callableProcessOutcomes map[*ProcessHandle]struct{}
	nextProcess             int
	// ProcessStarted attributes a new async graph before it can complete.
	ProcessStarted     func(int64, *ProcessHandle)
	releasedStatements []*core.Node
	finalizers         []*FinalizerState
	// The driver must keep polling through cancellation and acknowledge reaping
	// before cleanup. A missing driver rejects finally! before arming it.
	FinalizationNow      func(any) int64
	FinalizationQuiet    func(any, int64, int64) bool
	FinalizationHost     any
	FinalizationReadOnly bool
	finalizationCause    diagnostic.Diagnostic
	SourceParts          []SourcePart
	// Grants provide the ambient capability policy for lazy definitions. Rule
	// rendering supplies its own context policy from the runtime.
	Grants []Grant
	// DefinitionDependencyObserver installs runtime resources needed by lazy
	// definitions evaluated as standalone engine nodes.
	DefinitionDependencyObserver        func(any, core.ResourceKey)
	DefinitionDependencyState           any
	DefinitionDependencyContextObserver func(any, core.ResourceKey, *Context)
	// DefinitionEffectSink receives successful standalone-definition effects.
	// Rule rendering keeps effects on its Context for the build runtime instead.
	DefinitionEffectSink  func(any, Effect)
	DefinitionEffectState any
	// DirectHostRequests applies the embedding host's request loop to lazy
	// definitions instead of requiring native build-graph resources.
	DirectHostRequests bool
	DefinitionArgs     []core.Value
	DefinitionArgsSet  bool
	DefinitionCwd      string
	InputSupplied      bool // Boundary supplied borrowed data stdin; never a reusable input identity.
	// Terminal marks an interactive session on a terminal: foreground statement
	// graphs receive the terminal instead of piped standard streams.
	Terminal bool
	// OutputPassthrough marks a session whose presentation output is written
	// unobserved to the invocation's descriptors: foreground statement graphs
	// may write there directly instead of through the host relay.
	OutputPassthrough  bool
	NextRecordReader   int64
	RecordReaderCloser RecordReaderCloser // ID zero releases all body readers on shutdown.
	Valid              bool
}

// CompileResult separates registration diagnostics from an executable program.
// Program is nil whenever Diagnostics contains an error.
type CompileResult struct {
	Program     *Program
	Diagnostics []diagnostic.Diagnostic
}

func (r *CompileResult) Free(a mem.Allocator) {
	for i := range r.Diagnostics {
		r.Diagnostics[i].Free(a)
	}
	mem.FreeSlice(nil, r.Diagnostics)
	*r = CompileResult{}
}

// CompileChecked performs registration preflight before adding engine nodes.
func CompileChecked(a mem.Allocator, engine *core.Engine, parsed *script.Script, registry *Registry) CompileResult {
	return compileChecked(a, engine, parsed, registry, false)
}

// CompileCheckedForProgram leaves imports and declaration blocks for the
// program to register after it installs source identities and configuration.
func CompileCheckedForProgram(a mem.Allocator, engine *core.Engine, parsed *script.Script, registry *Registry) CompileResult {
	return compileChecked(a, engine, parsed, registry, true)
}

func compileChecked(a mem.Allocator, engine *core.Engine, parsed *script.Script, registry *Registry, programDeclarations bool) CompileResult {
	result := CompileResult{}
	if parsed == nil {
		return result
	}
	captured := parsed.ValidateAssignments()
	for i := range parsed.Diagnostics {
		if parsed.Diagnostics[i].Severity != source.Error {
			continue
		}
		result.Diagnostics = append(result.Diagnostics, diagnostic.Diagnostic{Code: parsed.Diagnostics[i].Code, Severity: diagnostic.Error, Message: parsed.Diagnostics[i].Message, Span: diagnostic.Span{Start: parsed.Diagnostics[i].Span.Start, End: parsed.Diagnostics[i].Span.End}})
	}
	names := make(map[string]*definition.Definition)
	for i := range parsed.Items {
		item := parsed.Items[i]
		if item.Kind == script.SessionCommand {
			result.Diagnostics = append(result.Diagnostics, diagnostic.Diagnostic{Code: "FEATURE_UNSUP", Severity: diagnostic.Error, Message: "session commands require interactive initialization or a login profile", Span: diagnostic.Span{Start: item.Span.Start, End: item.Span.End}})
		}
		if unresolvedSourceDeclaration(item, programDeclarations) {
			result.Diagnostics = append(result.Diagnostics, diagnostic.Diagnostic{Code: "FEATURE_UNSUP", Severity: diagnostic.Error, Message: "source composition must be resolved before registration", Span: diagnostic.Span{Start: item.Span.Start, End: item.Span.End}})
			continue
		}
		if item.Kind != script.Definition || item.Definition == nil {
			continue
		}
		if previous := names[item.Definition.Name]; previous != nil {
			if item.Definition.Eager && previous.Eager {
				continue
			}
			if item.Definition.Default && !previous.Eager {
				continue
			}
			if item.Definition.Contribution && !previous.Function && !previous.Eager {
				continue
			}
			result.Diagnostics = append(result.Diagnostics, duplicateDefinition(a, parsed, previous, item.Definition))
		} else {
			names[item.Definition.Name] = item.Definition
		}
	}
	if len(result.Diagnostics) != 0 {
		return result
	}
	result.Program = compile(a, engine, parsed, registry, programDeclarations)
	if result.Program != nil {
		result.Program.retainCapturedLets(captured)
	}
	return result
}

type definitionNode struct {
	Name string
	Node *core.Node
}

func Compile(a mem.Allocator, engine *core.Engine, parsed *script.Script, registry *Registry) *Program {
	return compile(a, engine, parsed, registry, false)
}

func compile(a mem.Allocator, engine *core.Engine, parsed *script.Script, registry *Registry, programDeclarations bool) *Program {
	if engine == nil || parsed == nil {
		return nil
	}
	p := mem.Alloc[Program](a)
	p.Alloc, p.Engine, p.Script, p.Registry = a, engine, parsed, registry
	p.Requests = host.NewQueue(a)
	p.Valid = true
	p.Scope = newScope(a, nil)
	for i := range parsed.Diagnostics {
		d := parsed.Diagnostics[i]
		if d.Severity != source.Error {
			continue
		}
		p.Valid = false
		p.Diagnostics = append(p.Diagnostics, diagnostic.Diagnostic{Code: d.Code, Severity: diagnostic.Error, Message: d.Message, Span: diagnostic.Span{Start: d.Span.Start, End: d.Span.End}})
	}
	for i := range parsed.Items {
		item := parsed.Items[i]
		if item.Kind == script.SessionCommand {
			p.Valid = false
			p.Diagnostics = append(p.Diagnostics, diagnostic.Diagnostic{Code: "FEATURE_UNSUP", Severity: diagnostic.Error, Message: "session commands require interactive initialization or a login profile", Span: diagnostic.Span{Start: item.Span.Start, End: item.Span.End}})
		}
		if unresolvedSourceDeclaration(item, programDeclarations) {
			p.Valid = false
			p.Diagnostics = append(p.Diagnostics, diagnostic.Diagnostic{Code: "FEATURE_UNSUP", Severity: diagnostic.Error, Message: "source composition must be resolved before registration", Span: diagnostic.Span{Start: item.Span.Start, End: item.Span.End}})
		}
	}
	if !p.Valid {
		return p
	}
	for i := range parsed.Items {
		item := parsed.Items[i]
		if item.Kind != script.Definition || item.Definition == nil {
			continue
		}
		d := item.Definition
		if d.Contribution {
			p.registerContribution(d)
			continue
		}
		if existing := p.Scope.lookup(d.Name); existing != nil && !(d.Eager && existing.Kind == bindingEager) {
			if d.Default && existing.Kind != bindingEager {
				continue
			}
			p.Valid = false
			for j := 0; j < i; j++ {
				previous := parsed.Items[j].Definition
				if previous != nil && previous.Name == d.Name {
					p.Diagnostics = append(p.Diagnostics, duplicateDefinition(a, parsed, previous, d))
					break
				}
			}
			continue
		}
		if d.Eager {
			p.Scope.reserveEager(d.Expression, false)
			continue
		}
		if d.Function {
			p.registerFunction(d)
			continue
		}
		p.registerLazy(d)
	}
	return p
}

func unresolvedSourceDeclaration(item script.ScriptItem, programDeclarations bool) bool {
	if item.Kind == script.Include {
		return true
	}
	return !programDeclarations && (item.Module != nil || (item.Kind == script.Composition && script.CompositionLoadsSources(item.Branches)))
}

func (p *Program) registerFunction(d *definition.Definition) *Function {
	function := mem.Alloc[Function](p.Alloc)
	function.Kind, function.Parameters, function.Expression, function.Scope, function.ParametersOwned, function.Definition = FunctionDefinition, convertParameters(p.Alloc, d.Parameters), d.Expression, p.Scope, true, d
	p.Scope.setFunction(d.Name, function)
	return function
}

func (p *Program) registerLazy(d *definition.Definition) {
	p.Scope.setDefinition(d.Name)
	p.Definitions = append(p.Definitions, d)
	context := mem.Alloc[definitionState](p.Alloc)
	context.Program, context.Definition = p, d
	node := p.Engine.AddOwned(core.ResourceKey{Kind: core.ResourceDefinition, Name: d.Name}, evaluateDefinition, context, freeDefinitionState)
	node.Restartable = true
	p.Nodes = append(p.Nodes, definitionNode{Name: owned(p.Alloc, d.Name), Node: node})
}

func duplicateDefinition(a mem.Allocator, parsed *script.Script, previous, current *definition.Definition) diagnostic.Diagnostic {
	tips := []string{"remove the duplicate declaration or unintended repeated include"}
	if !previous.Function && !current.Function {
		tips[0] = "use ?= for an intended module default; otherwise remove the duplicate declaration or unintended repeated include"
		if previous.Expression != nil && current.Expression != nil && previous.Expression.Kind == expr.List && current.Expression.Kind == expr.List {
			tips[0] = "use += for an intended list contribution or ?= for a module default; otherwise remove the duplicate declaration or unintended repeated include"
		}
	}
	related := []diagnostic.Related{{Message: "original declaration", Source: parsed.Source.Name, Span: diagnostic.Span{Start: previous.NameSpan.Start, End: previous.NameSpan.End}}}
	d := diagnostic.Diagnostic{Source: parsed.Source.Name, Code: "DEF_INVALID", Severity: diagnostic.Error, Message: "duplicate definition: " + current.Name, Span: diagnostic.Span{Start: current.NameSpan.Start, End: current.NameSpan.End}, Related: related, Tips: tips}
	return d.Clone(a)
}

// Free releases evaluator-owned compilation state. The parsed script and registry
// are owned by their callers and must outlive the program's engine nodes.
func (p *Program) Free() {
	if p == nil {
		return
	}
	for generator := range p.generators {
		generator.releaseCapture()
	}
	for i := range p.finalizers {
		freeFinalizer(p.Alloc, p.finalizers[i])
	}
	mem.FreeSlice(nil, p.finalizers)
	for i := range p.explicitDefinitionOverrides {
		mem.FreeString(p.Alloc, p.explicitDefinitionOverrides[i])
	}
	mem.FreeSlice(nil, p.explicitDefinitionOverrides)
	p.freeSourceParts()
	p.freeDefers()
	for i := range p.Processes {
		freeProcessTask(p.Alloc, p.Processes[i])
	}
	mem.FreeSlice(nil, p.Processes)
	p.Processes = nil
	for handle := range p.callableProcessOutcomes {
		freeValueWithCallables(mem.System, &handle.outcome)
	}
	p.callableProcessOutcomes = nil
	for _, scope := range p.declarationScopes {
		scope.Free()
	}
	mem.FreeSlice(nil, p.declarationScopes)
	p.Scope.Free()
	p.Requests.Free()
	for i := range p.Nodes {
		mem.FreeString(p.Alloc, p.Nodes[i].Name)
	}
	for i := range p.OperationStates {
		mem.FreeString(p.Alloc, p.OperationStates[i].CallPath)
		if p.OperationStates[i].Free != nil {
			p.OperationStates[i].Free(p.Alloc, p.OperationStates[i].Value)
		}
	}
	mem.FreeSlice(nil, p.Nodes)
	mem.FreeSlice(nil, p.OperationStates)
	mem.FreeSlice(nil, p.StreamStates)
	for i := range p.OperationMemos {
		p.freeOperationMemo(p.OperationMemos[i])
	}
	mem.FreeSlice(nil, p.OperationMemos)
	for _, rule := range p.ConstructedRules {
		rule.free(p.Alloc)
	}
	for i := range p.Modules {
		p.Modules[i].Free()
	}
	mem.FreeSlice(nil, p.Modules)
	mem.Free(p.Alloc, p.kashSelector)
	for i := range p.OperationFunctions {
		mem.Free(p.Alloc, p.OperationFunctions[i])
	}
	mem.FreeSlice(nil, p.OperationFunctions)
	for i := range p.Aggregates {
		definition.Free(p.Alloc, p.Aggregates[i])
	}
	mem.FreeSlice(nil, p.Aggregates)
	mem.FreeSlice(nil, p.Definitions)
	for i := range p.Diagnostics {
		p.Diagnostics[i].Free(p.Alloc)
	}
	for i := range p.Grants {
		mem.FreeSlice(nil, p.Grants[i].Names)
	}
	for i := range p.DefinitionArgs {
		p.DefinitionArgs[i].Free(p.Alloc)
	}
	mem.FreeString(p.Alloc, p.DefinitionCwd)
	mem.FreeSlice(nil, p.Diagnostics)
	mem.FreeSlice(nil, p.Grants)
	mem.FreeSlice(nil, p.DefinitionArgs)
	mem.Free(p.Alloc, p)
}

// SetGrants installs the capability policy used when lazy definitions run as
// standalone engine nodes.
func (p *Program) SetGrants(grants []Grant) {
	if p == nil {
		return
	}
	for i := range p.Grants {
		mem.FreeSlice(nil, p.Grants[i].Names)
	}
	mem.FreeSlice(nil, p.Grants)
	p.Grants = nil
	for i := range grants {
		grant := Grant{Capability: grants[i].Capability, Names: slices.Clone(grants[i].Names)}
		p.Grants = append(p.Grants, grant)
	}
}

// SetDefinitionDependencyObserver configures resource registration for lazy
// definitions. The runtime owns state for at least as long as this Program.
func (p *Program) SetDefinitionDependencyObserver(observer func(any, core.ResourceKey), state any) {
	if p == nil {
		return
	}
	p.DefinitionDependencyObserver, p.DefinitionDependencyState = observer, state
}

// SetDefinitionEffectSink installs the output destination for standalone lazy
// definitions. It is called only after an evaluation completes successfully.
func (p *Program) SetDefinitionEffectSink(sink func(any, Effect), state any) {
	if p == nil {
		return
	}
	p.DefinitionEffectSink, p.DefinitionEffectState = sink, state
}

// SetDefinitionArgs owns cloned storage; callable handles remain caller-borrowed.
func (p *Program) SetDefinitionArgs(values []core.Value) {
	if p == nil {
		return
	}
	for i := range p.DefinitionArgs {
		p.DefinitionArgs[i].Free(p.Alloc)
	}
	mem.FreeSlice(nil, p.DefinitionArgs)
	p.DefinitionArgs = nil
	for i := range values {
		p.DefinitionArgs = append(p.DefinitionArgs, values[i].Clone(p.Alloc))
	}
	p.DefinitionArgsSet = true
}

// SetDefinitionCwd supplies the working directory to standalone lazy
// definitions. Rule rendering supplies Cwd through its own evaluation context.
func (p *Program) SetDefinitionCwd(cwd string) {
	if p == nil {
		return
	}
	mem.FreeString(p.Alloc, p.DefinitionCwd)
	p.DefinitionCwd = owned(p.Alloc, cwd)
}

func (p *Program) Definition(name string) *core.Node {
	if p == nil || !p.Valid || p.Engine == nil {
		return nil
	}
	if n := p.Engine.Lookup(core.ResourceKey{Kind: core.ResourceDefinition, Name: name}); n != nil {
		if state, ok := n.Context.(*definitionState); ok && state.Program == p && !state.Scoped {
			return n
		}
	}
	return nil
}

type definitionState struct {
	Program               *Program
	Definition            *definition.Definition
	Owned                 bool
	Environment           []string
	Namespace             [32]byte
	Scoped                bool
	HasEnvironment        bool
	HasNamespace          bool
	FinalizationForbidden bool
	InputClosed           bool
	RecordBody            bool
	InputBound            bool
	InputGeneration       int64
	RuleFrames            []RuleFrame
	InvalidRuleFrames     bool
	Phase                 Phase
}

// bindInputPolicy records demand-time input policy once per generation. A
// scoped definition keeps the caller's policy; an unscoped definition starts
// open and outside a record body for each new generation.
func (s *definitionState) bindInputPolicy(generation int64, closed bool, recordBody bool) {
	s.InputClosed, s.RecordBody = closed, recordBody
	s.InputBound, s.InputGeneration = true, generation
}

func freeDefinitionState(a mem.Allocator, value any) {
	state := value.(*definitionState)
	if state.Owned {
		definition.Free(a, state.Definition)
	}
	for i := range state.Environment {
		mem.FreeString(a, state.Environment[i])
	}
	mem.FreeSlice(nil, state.Environment)
	for i := range state.RuleFrames {
		freeValues(a, state.RuleFrames[i].Inputs)
		freeValues(a, state.RuleFrames[i].Outputs)
		freeValues(a, state.RuleFrames[i].NewerInputs)
		freeValues(a, state.RuleFrames[i].Captures)
	}
	mem.FreeSlice(nil, state.RuleFrames)
	mem.Free(a, state)
}

func evaluateDefinition(c *core.EngineContext, nodeID int64) core.ProducerResult {
	_ = nodeID
	state := mem.Alloc[definitionSourceState](c.Allocator())
	state.Alloc = c.Allocator()
	if !c.AttachSource(core.NewSource(c.Allocator(), pollDefinition, freeDefinitionSource, state)) {
		mem.Free(c.Allocator(), state)
		return core.ProducerFailed
	}
	return core.ProducerActive
}

// definitionSourceState owns source-lifetime allocation state. Published
// definition values immediately return to dependency waiting, so each wake
// evaluates one latest dependency snapshot without a busy loop.
type definitionSourceState struct {
	Alloc           mem.Allocator
	SkipAfterStream bool
}

func pollDefinition(c *core.EngineContext, source *core.Source, atom *core.Atom) core.PollResult {
	state := source.State.(*definitionSourceState)
	if state.SkipAfterStream {
		state.SkipAfterStream = false
		return core.PollWaiting
	}
	definition := c.Context().(*definitionState)
	result := definition.Program.definition(c, definition)
	if c.Failed() && result.Diagnostic.Code == "" {
		d := c.Diagnostic()
		atom.Kind, atom.Diagnostic = core.AtomFailed, d.Clone(c.Allocator())
		return core.PollEmitted
	}
	if result.Waiting {
		return core.PollWaiting
	}
	if result.Diagnostic.Code != "" {
		atom.Kind, atom.Diagnostic = core.AtomFailed, result.Diagnostic
		return core.PollEmitted
	}
	if result.Stream != nil {
		stream := mem.Alloc[operationStreamState](state.Alloc)
		stream.Alloc, stream.Source, stream.Definition = state.Alloc, result.Stream, state
		result.Stream = nil
		atom.Kind = core.AtomNested
		atom.Nested = core.NewSource(state.Alloc, pollOperationStream, freeOperationStream, stream)
		return core.PollEmitted
	}
	if result.Completed {
		return core.PollWaiting
	}
	if result.Value.HasStream() {
		span := definition.Definition.Expression.Span
		result.Free(state.Alloc)
		atom.Kind = core.AtomFailed
		atom.Diagnostic = failure(state.Alloc, "EXPR_INVALID", span, "a definition cannot publish a stream").Diagnostic
		return core.PollEmitted
	}
	if result.Value.HasTransientCallable() {
		freeCallables(state.Alloc, &result.Value)
		result.Value.Free(state.Alloc)
		location := definition.Program.LocateSource(definition.Program.Script.Source.Name, definition.Definition.Expression.Span)
		if origin := definition.Definition.Expression.SourceOrigin; origin > 0 && origin <= len(definition.Program.SourceParts) {
			part := definition.Program.SourceParts[origin-1]
			span := definition.Definition.Expression.Span
			span.Start, span.End = span.Start-part.Start+part.Offset, span.End-part.Start+part.Offset
			location = Location{Source: part.Name, Span: span}
		}
		atom.Kind = core.AtomFailed
		atom.Diagnostic = diagnostic.Diagnostic{Source: location.Source, Code: "EXPR_INVALID", Severity: diagnostic.Error, Message: "callable is invocation-scoped and cannot be stored as a definition; apply it immediately (for example, with map)", Span: diagnostic.Span{Start: location.Span.Start, End: location.Span.End}}
		if entry := definition.Definition.Expression.EntrySource; entry != nil {
			atom.Diagnostic.Source, atom.Diagnostic.SourceText = entry.Name, entry.Text
			span := definition.Definition.Expression.Span
			atom.Diagnostic.Span = diagnostic.Span{Start: span.Start, End: span.End}
		}
		return core.PollEmitted
	}
	atom.Kind, atom.Value, atom.Wait = core.AtomValue, result.Value, true
	return core.PollEmitted
}

type operationStreamState struct {
	Alloc      mem.Allocator
	Source     *core.Source
	Definition *definitionSourceState
}

func pollOperationStream(c *core.EngineContext, source *core.Source, atom *core.Atom) core.PollResult {
	state := source.State.(*operationStreamState)
	return state.Source.Poll(c, state.Source, atom)
}

func freeOperationStream(source *core.Source) {
	state := source.State.(*operationStreamState)
	core.FreeSource(state.Alloc, state.Source)
	state.Definition.SkipAfterStream = true
	mem.Free(state.Alloc, state)
}

func freeDefinitionSource(source *core.Source) {
	state := source.State.(*definitionSourceState)
	mem.Free(state.Alloc, state)
}

func (p *Program) definition(engine *core.EngineContext, state *definitionState) Result {
	if !state.InputBound || state.InputGeneration != engine.Generation() {
		if state.Scoped {
			state.bindInputPolicy(engine.Generation(), state.InputClosed, state.RecordBody)
		} else {
			state.bindInputPolicy(engine.Generation(), false, false)
		}
	}
	d := state.Definition
	context := &Context{Program: p, Engine: engine, Scope: p.Scope, Run: p.Alloc, Requests: p.Requests, Cwd: p.DefinitionCwd, Source: p.Script.Source.Name, Grants: p.Grants, Args: p.DefinitionArgs, HasArgs: p.DefinitionArgsSet, DependencyObserver: p.DefinitionDependencyObserver, ResolverState: p.DefinitionDependencyState, DirectHostRequests: p.DirectHostRequests}
	context.InputClosed = state.InputClosed
	context.RecordBody = state.RecordBody
	if state.Scoped {
		context.TrackUnvalidatedReads = true
		context.Environment, context.HasEnvironment = state.Environment, state.HasEnvironment
		context.DefinitionNamespace, context.HasDefinitionNamespace = state.Namespace, state.HasNamespace
		context.Phase = state.Phase
		context.FinalizationForbidden = state.FinalizationForbidden
		context.RuleFrames = state.RuleFrames
		context.DependencyContextObserver = p.DefinitionDependencyContextObserver
		// Definitions inherit the caller's read-only render policy.
	}
	result := Result{}
	if state.InvalidRuleFrames {
		result = failure(p.Alloc, "EXPR_INVALID", d.Span, "rule frame values require stable content signatures")
	} else {
		result = p.definitionValue(engine, d, p.Scope, context)
	}
	if engine == nil || !engine.Failed() {
		attachNamedFrame(&result, context, d.Span, "definition", d.Name)
	}
	attachSource(&result, context)
	if !result.Waiting && !result.Completed && result.Stream == nil && result.Diagnostic.Code == "" && !result.Value.HasCallable() && p.DefinitionEffectSink != nil {
		for i := range context.Effects {
			p.DefinitionEffectSink(p.DefinitionEffectState, context.Effects[i])
		}
	}
	FreeEffects(p.Alloc, context.Effects)
	return result
}

func (p *Program) definitionValue(engine *core.EngineContext, d *definition.Definition, scope *Scope, context *Context) Result {
	if d.Aggregate {
		previous := context.Engine
		context.Engine = engine
		result := p.aggregateValue(d, scope, context)
		context.Engine = previous
		return result
	}
	return p.evaluate(engine, scope, d.Expression, context)
}

func convertParameters(a mem.Allocator, values []definition.Parameter) []expr.Parameter {
	result := make([]expr.Parameter, len(values))
	for i := range values {
		result[i] = expr.Parameter{Name: values[i].Name, Span: values[i].Span, Rest: values[i].Rest}
	}
	return result
}
