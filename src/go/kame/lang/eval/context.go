package eval

import (
	"kame/core"
	"kame/diagnostic"
	"kame/host"
	"kame/internal/mem"
	"kame/lang/expr"
	"kame/lang/source"
	"path"
	"slices"
	"strconv"
	"strings"
)

type Context struct {
	generator     *generator
	asyncHandle   *ProcessHandle
	commandOutput *commandOutput
	functionStage *functionStage
	// Stream predicates may compute values, but may not observe or mutate host
	// state, suspend, start processes, or dynamically parse code.
	PurePredicate         bool
	Program               *Program
	Engine                *core.EngineContext
	TrackUnvalidatedReads bool
	Scope                 *Scope
	Run                   mem.Allocator
	Requests              *host.Queue
	Cwd                   string
	StageDirectory        string
	DirectoryGrantRoot    string
	FollowDirectoryRead   bool
	FollowDirectoryWrite  bool
	AllowExternalSource   bool
	Environment           []string
	Unit                  *ExecutionUnit
	DirectUnit            *ExecutionUnit // direct session only; captures use a different Unit
	nativeSource          *kashSourceState
	SupportsForeignShell  func(string) bool
	CloseForeignShell     func(int64)
	StageEnvironment      []string
	EnvironmentUnset      []string
	// HasEnvironment binds a complete snapshot, including an empty environment.
	HasEnvironment     bool
	captureListMember  *expr.Expr
	captureListOutcome *commandListOperand
	// DefinitionNamespace identifies an immutable runtime environment and phase.
	DefinitionNamespace    [32]byte
	HasDefinitionNamespace bool
	ScriptGroup            int64
	Deferred               *DeferScope
	PrepareDeferred        *expr.Expr
	Finalizing             bool
	CleanupDeadlineNS      int64 // Inherited cleanup budget; scopes cannot restart it.
	RecipeNode             int64
	// RecipeOutput publishes reached stdout and stderr alongside live process output.
	RecipeOutput func(Effect)
	// WriteObserver receives each path the body writes through the evaluator:
	// redirections, tee, write! and publish!. Opaque child writes are unknown.
	WriteObserver  func(string)
	TimeoutMS      int64
	TrackRuleCalls bool
	ruleCallFrames []diagnostic.Frame
	Frames         []diagnostic.Frame
	Source         string
	SourceOrigin   int
	EntrySource    *source.Source `json:"-"`
	Grants         []Grant
	Inputs         []core.Value
	Outputs        []core.Value
	Args           []core.Value
	HasArgs        bool
	RuleFrames     []RuleFrame
	Effects        []Effect
	WritePaths     []string
	Span           source.Span
	OperationName  string
	// CallPath distinguishes repeated calls of the same authored AST on a node.
	CallPath           string
	operationArguments []*expr.Expr
	packedTarget       *expr.Expr
	Phase              Phase
	ResolveDefinition  DefinitionResolver
	// DeclarationFiles is the planning-only snapshot operation. It cannot
	// be used to read file contents or perform a general host request.
	DeclarationFiles          func(any, string, string, source.Span, int) Result
	SourceSelection           bool
	ResolveDeclarationImport  func(any, *core.Node) Result
	ResolverState             any
	DependencyObserver        func(any, core.ResourceKey)
	DependencyContextObserver func(any, core.ResourceKey, *Context)
	// DirectHostRequests bypasses build-graph dependency discovery for host
	// operations. Embedders with an explicit request/completion loop use it to
	// obtain each host value directly from their capability provider.
	DirectHostRequests bool
	CommandGlob        bool // The current wildcard call came from command argv.
	ToolResolver       func(any, string) (string, bool)
	// OperationObserver records the stable operation identity used by a render.
	// It is observational only and must not mutate evaluation state.
	OperationObserver func(any, string, string)
	// RenderStack tracks file templates currently being rendered for
	// TPL_CYCLE detection. Entries are Run-owned canonical paths.
	RenderStack        []string
	denied             bool
	phaseInvalid       bool
	activeCapabilities []Capability
	operationStart     int
	operationEnd       int
	captureBudget      int
	captureBudgetStart int
	captureBudgetEnd   int
	completionConsumed bool
	RecoverFailures    bool
	DisableMemo        bool
	sequencedOperand   bool // Reached let/exit operands retain in-flight progress.
	loopDepth          int  // Native function and constructed-script boundaries reset it.
	pureValueBlock     bool
	pureLoopIterations int
	InputClosed        bool // Capture, background and cleanup cannot recover invocation input.
	// Terminal is the recipe's terminal-handoff authority from rule metadata.
	Terminal   TerminalAuthority
	RecordBody bool // Body commands cannot steal the next record's default input.
	// TerminalBackground marks an interactive session's & graph that would
	// otherwise have been a foreground statement: it attaches the terminal
	// without taking its foreground (052 job control).
	TerminalBackground bool
	// Dynamic expressions must not lend callable ASTs past their parse lifetime.
	CloneCallableAST      bool
	FinalizationForbidden bool
	evaluationDepth       int
	finalizer             *FinalizerState
	deferred              bool
	dependencyFailure     diagnostic.Diagnostic
}

type operationState struct {
	CallPath     string
	SourceOrigin int
	EntrySource  *source.Source `json:"-"`
	NodeID       int64
	Generation   int64
	Start        int
	End          int
	Value        any
	Free         ContextFree
}

// OperationState survives a suspended application on one engine generation.
// Independently parsed sources can reuse spans, so source origin is part of its key.
// Operations use it only for progress that must not be replayed after a wait.
// operationStateKey identifies a suspended operation's state.
type operationStateKey struct {
	CallPath     string
	SourceOrigin int
	EntrySource  *source.Source
	NodeID       int64
	Start, End   int
}

// operationStateIndex finds the context's state. A build reading N files
// retains N states, so a linear search would make it quadratic.
func (c *Context) operationStateIndex() (operationStateKey, int, bool) {
	key := operationStateKey{CallPath: c.CallPath, SourceOrigin: c.SourceOrigin, EntrySource: c.EntrySource, NodeID: c.Engine.NodeID(), Start: c.operationStart, End: c.operationEnd}
	i, ok := c.Program.operationStateIndex[key]
	return key, i, ok
}

func (s *operationState) key() operationStateKey {
	return operationStateKey{CallPath: s.CallPath, SourceOrigin: s.SourceOrigin, EntrySource: s.EntrySource, NodeID: s.NodeID, Start: s.Start, End: s.End}
}

// removeOperationState frees state i and moves the last state into its place.
func (p *Program) removeOperationState(i int) {
	state := &p.OperationStates[i]
	if state.Free != nil {
		state.Free(p.Alloc, state.Value)
	}
	delete(p.operationStateIndex, state.key())
	mem.FreeString(p.Alloc, state.CallPath)
	last := len(p.OperationStates) - 1
	if i != last {
		p.OperationStates[i] = p.OperationStates[last]
		p.operationStateIndex[p.OperationStates[i].key()] = i
	}
	p.OperationStates[last] = operationState{}
	p.OperationStates = p.OperationStates[:last]
}

func (c *Context) OperationState() any {
	if c == nil || c.Program == nil || c.Engine == nil {
		return nil
	}
	_, i, ok := c.operationStateIndex()
	if !ok {
		return nil
	}
	state := &c.Program.OperationStates[i]
	if state.Generation == c.Engine.Generation() {
		return state.Value
	}
	if state.Free != nil {
		state.Free(c.Program.Alloc, state.Value)
	}
	state.Generation, state.Value, state.Free = c.Engine.Generation(), nil, nil
	return nil
}
func (c *Context) SetOperationState(value any, free ContextFree) {
	if c == nil || c.Program == nil || c.Engine == nil {
		return
	}
	key, i, ok := c.operationStateIndex()
	if ok {
		state := &c.Program.OperationStates[i]
		state.Value, state.Free, state.Generation = value, free, c.Engine.Generation()
		return
	}
	key.CallPath = owned(c.Program.Alloc, c.CallPath)
	if c.Program.operationStateIndex == nil {
		c.Program.operationStateIndex = map[operationStateKey]int{}
	}
	c.Program.operationStateIndex[key] = len(c.Program.OperationStates)
	c.Program.OperationStates = append(c.Program.OperationStates, operationState{CallPath: key.CallPath, SourceOrigin: c.SourceOrigin, EntrySource: c.EntrySource, NodeID: c.Engine.NodeID(), Generation: c.Engine.Generation(), Start: c.operationStart, End: c.operationEnd, Value: value, Free: free})
}
func (c *Context) ClearOperationState() {
	if c == nil || c.Program == nil || c.Engine == nil {
		return
	}
	if _, i, ok := c.operationStateIndex(); ok {
		c.Program.removeOperationState(i)
	}
}

type Phase int

// UntrackedHostRead marks computations whose external results cannot be
// revalidated from a file/environment manifest alone.
const UntrackedHostRead = "\x00untracked-host-read"

func (c *Context) UnvalidatedRead() {
	if c.Engine != nil {
		c.Engine.Observe(core.ResourceKey{Kind: core.ResourceOperation, Name: UntrackedHostRead}, core.ContentSignature([]byte("untracked-host-read-v1")))
	}
}

const (
	EvaluatePhase Phase = iota
	PlanningPhase
	// ResolvingPhase permits read-only host requests while resolving rule inputs.
	// It rejects effects, writes, and process execution.
	ResolvingPhase
	RenderingPhase
)

type DefinitionResolver func(any, core.ResourceKey, *Context) Result

type EffectKind int

const (
	EffectOut EffectKind = iota
	EffectErr
	EffectPublication
	EffectWrite
	// ProcessWrite records a process-owned path, not bytes to write on commit.
	EffectProcessWrite
)

type Effect struct {
	// Host-only transport metadata; never grants authority or enters value data.
	FinalizationDeadlineNS int64
	Kind                   EffectKind
	Data                   []byte
	Span                   source.Span
	replayID               *byte
}

func (e Effect) clone() Effect {
	e.Data = slices.Clone(e.Data)
	return e
}

func (e *Effect) Free(a mem.Allocator) {
	mem.FreeSlice(nil, e.Data)
	*e = Effect{}
}
func FreeEffects(a mem.Allocator, effects []Effect) {
	for i := range effects {
		effects[i].Free(a)
	}
	mem.FreeSlice(nil, effects)
}

func (c *Context) Emit(kind EffectKind, data []byte) {
	if c.PurePredicate {
		c.phaseInvalid = true
		return
	}
	if c.Phase == PlanningPhase || c.Phase == ResolvingPhase || c.Phase == RenderingPhase {
		c.phaseInvalid = true
		return
	}
	if c.Program != nil && c.Program.DryRun && (kind == EffectOut || kind == EffectErr) {
		return
	}
	if kind == EffectProcessWrite {
		c.ObserveWrite(string(data))
	}
	c.Effects = append(c.Effects, Effect{Kind: kind, Data: slices.Clone(data), Span: c.Span, FinalizationDeadlineNS: c.CleanupDeadlineNS})
}
func (c *Context) EmitWrite(name string, data []byte) {
	if c.Phase == PlanningPhase || c.Phase == ResolvingPhase || c.Phase == RenderingPhase {
		c.phaseInvalid = true
		return
	}
	c.ObserveWrite(name)
	c.Effects = append(c.Effects, Effect{Kind: EffectWrite, Data: slices.Clone(data), Span: c.Span})
	c.WritePaths = append(c.WritePaths, owned(c.Run, name))
}

// ObserveWrite reports a file the body writes through the evaluator.
func (c *Context) ObserveWrite(name string) {
	if c.WriteObserver != nil {
		c.WriteObserver(name)
	}
}

func (c *Context) PhaseInvalid() bool { return c.phaseInvalid }

func (c *Context) ArgumentSpan(index int) source.Span {
	if index >= 0 && index < len(c.operationArguments) {
		return c.operationArguments[index].Span
	}
	return c.Span
}

// ArgumentTextSpan maps a byte range of an operand's text to its source when
// the operand is an uninterpolated literal without escapes, so that each text
// byte has one authored byte.
func (c *Context) ArgumentTextSpan(index int, within source.Span) (source.Span, bool) {
	if index < 0 || index >= len(c.operationArguments) {
		return source.Span{}, false
	}
	e := expr.Ungroup(c.operationArguments[index])
	if e == nil || e.Kind != expr.String || len(e.Parts) != 1 || e.Parts[0].Expr != nil || within.Start < 0 || within.End > len(e.Parts[0].Text) {
		return source.Span{}, false
	}
	part := e.Parts[0]
	quotes := (e.Span.End - e.Span.Start - len(part.Text))
	if quotes != 2 {
		return source.Span{}, false
	}
	start := e.Span.Start + 1
	return source.Span{Start: start + within.Start, End: start + within.End}, true
}

func (c *Context) MarkPhaseInvalid() { c.phaseInvalid = true }

// RuleFrame supplies the inputs and outputs for one enclosing rule evaluation.
// Selectors use the most recently pushed frame.
type RuleFrame struct {
	ServiceRule bool
	FileRule    bool
	NewerInputs []core.Value
	Captures    []core.Value
	Inputs      []core.Value
	Outputs     []core.Value
	// InputFiles are the consumed inputs that name files. The body may read
	// them without a separate read grant.
	InputFiles []string
	// Signature is FrameSignature of the lists, when the frame's creator
	// computed it once; memo scopes otherwise hash the lists on every use.
	Signature core.Signature
	// InputsSignature, when available, is the signature of the Inputs list,
	// which FrameSignature then does not recompute.
	InputsSignature core.Signature
}

// FrameSignature digests a frame's inputs, outputs, newer inputs and
// captures, or is unavailable when a value cannot be hashed.
func FrameSignature(frame *RuleFrame) core.Signature {
	d := core.NewDigest()
	inputs := frame.InputsSignature
	if inputs.Mode == core.SignatureUnavailable {
		inputs = core.ValueSignature(core.Value{Kind: core.List, List: frame.Inputs})
	}
	outputs := core.ValueSignature(core.Value{Kind: core.List, List: frame.Outputs})
	newer := core.ValueSignature(core.Value{Kind: core.List, List: frame.NewerInputs})
	if !inputs.Equal(inputs) || !outputs.Equal(outputs) || !newer.Equal(newer) {
		return core.Signature{}
	}
	d.Write(inputs.Digest[:])
	d.Write(outputs.Digest[:])
	d.Write(newer.Digest[:])
	if len(frame.Captures) != 0 {
		captures := core.ValueSignature(core.Value{Kind: core.List, List: frame.Captures})
		if !captures.Equal(captures) {
			return core.Signature{}
		}
		d.Text("captures")
		d.Write(captures.Digest[:])
	}
	signature := core.Signature{Mode: core.SignatureContent}
	d.Sum(signature.Digest[:])
	return signature
}

func (c *Context) allowed(capability Capability) bool {
	for i := range c.Grants {
		if c.Grants[i].Capability == capability {
			return true
		}
	}
	return false
}

// Allows checks an unrestricted grant or a lexical root/name grant. Filesystem
// operations pass their canonical path; environment operations pass the name.
func (c *Context) Allows(capability Capability, name string) bool {
	a := c.Run
	if a == nil {
		a = mem.System
	}
	canonicalName := name
	if capability != Env {
		canonicalName = canonicalGrantName(a, c.Cwd, name)
		defer mem.FreeString(a, canonicalName)
	}
	grantDirectory := c.Cwd
	if c.Unit != nil && c.Program != nil && c.Program.DefinitionCwd != "" {
		grantDirectory = c.Program.DefinitionCwd
	}
	for i := range c.Grants {
		grant := c.Grants[i]
		if grant.Capability != capability {
			continue
		}
		if len(grant.Names) == 0 {
			return true
		}
		for j := range grant.Names {
			rootName := grant.Names[j]
			if capability == Env {
				if rootName == name {
					return true
				}
				continue
			}
			if (capability == Read && c.FollowDirectoryRead || capability == Write && c.FollowDirectoryWrite) &&
				c.DirectoryGrantRoot != "" && rootName == c.DirectoryGrantRoot {
				rootName = c.Cwd
			}
			root := canonicalGrantName(a, grantDirectory, rootName)
			allowed := canonicalName == root || (len(canonicalName) > len(root) && len(root) != 0 && canonicalName[:len(root)] == root && (root[len(root)-1] == '/' || canonicalName[len(root)] == '/'))
			mem.FreeString(a, root)
			if allowed {
				return true
			}
		}
	}
	return capability == Read && c.readsDeclaredInput(a, grantDirectory, canonicalName)
}

// readsDeclaredInput lets a running rule body read exactly the files its rule
// consumes. Its child processes can already open them, so this applies only
// under an unrestricted run grant and never widens a narrowed policy.
func (c *Context) readsDeclaredInput(a mem.Allocator, directory string, name string) bool {
	if len(c.RuleFrames) == 0 || c.Phase == PlanningPhase || c.Phase == ResolvingPhase {
		return false
	}
	unrestricted := false
	for i := range c.Grants {
		unrestricted = unrestricted || c.Grants[i].Capability == Run && len(c.Grants[i].Names) == 0
	}
	if !unrestricted {
		return false
	}
	for _, input := range c.RuleFrames[len(c.RuleFrames)-1].InputFiles {
		file := canonicalGrantName(a, directory, input)
		matches := file == name
		mem.FreeString(a, file)
		if matches {
			return true
		}
	}
	return false
}

// File URI grants and native path grants name the same filesystem objects.
// Resource identity remains a URI in dependency keys; this conversion is only
// for access-policy comparisons.
func canonicalGrantName(a mem.Allocator, cwd string, name string) string {
	if core.IsResourceURIName(name) {
		parsed := core.ParseResourceURI(a, name)
		if parsed.Error == "" {
			if parsed.URI.Scheme == "file" {
				canonical := path.Clean(parsed.URI.Path)
				parsed.URI.Free()
				return canonical
			}
			canonical := parsed.URI.Canonical(a)
			parsed.URI.Free()
			return canonical
		}
		parsed.URI.Free()
	}
	return canonicalPath(a, cwd, name)
}

// CanonicalPath returns a Run-owned path using the evaluator's resource rules.
func (c *Context) CanonicalPath(name string) string {
	return canonicalPath(c.Run, c.Cwd, name)
}

func canonicalPath(a mem.Allocator, cwd string, name string) string {
	if core.IsResourceURIName(name) {
		parsed := core.ParseResourceURI(a, name)
		if parsed.Error == "" {
			canonical := parsed.URI.Canonical(a)
			parsed.URI.Free()
			return canonical
		}
		return owned(a, name)
	}
	if path.IsAbs(name) {
		return path.Clean(name)
	}
	if cwd == "" {
		return path.Clean(name)
	}
	return path.Join(cwd, name)
}

func (c *Context) Dependency(key core.ResourceKey) bool {
	if c.PurePredicate {
		c.phaseInvalid = true
		return false
	}
	if c.Engine == nil {
		return false
	}
	resourcePath := ""
	if key.Kind == core.ResourceFile {
		resourcePath = canonicalPath(c.Run, c.Cwd, key.Name)
		key.Name = resourcePath
	}
	if c.DependencyContextObserver != nil {
		c.DependencyContextObserver(c.ResolverState, key, c)
	} else if c.DependencyObserver != nil {
		c.DependencyObserver(c.ResolverState, key)
	}
	current := false
	if c.finalizer != nil {
		current = c.Engine.TryDependency(key)
		if d := c.Engine.DependencyDiagnostic(key); d.Code != "" {
			c.dependencyFailure.Free(c.Run)
			c.dependencyFailure = d.Clone(c.Run)
			current = false
		}
	} else {
		current = c.Engine.Dependency(key)
	}
	mem.FreeString(c.Run, resourcePath)
	return current
}

// Value returns a borrowed current dependency value after Dependency accepted it.
func (c *Context) Value(key core.ResourceKey) core.CurrentValue {
	if c.Engine == nil {
		return core.CurrentValue{}
	}
	resourcePath := ""
	if key.Kind == core.ResourceFile {
		resourcePath = canonicalPath(c.Run, c.Cwd, key.Name)
		key.Name = resourcePath
	}
	current := c.Engine.Value(key)
	mem.FreeString(c.Run, resourcePath)
	return current
}

// Observe records a host read using the same path identity as graph edges.
func (c *Context) Observe(key core.ResourceKey, aspect core.ObservationAspect, signature core.Signature) {
	if c.Engine == nil {
		return
	}
	resourcePath := ""
	if key.Kind == core.ResourceFile {
		resourcePath = canonicalPath(c.Run, c.Cwd, key.Name)
		key.Name = resourcePath
	}
	c.Engine.ObserveAspect(key, aspect, signature)
	mem.FreeString(c.Run, resourcePath)
}

// Submit queues an owned request and records its generated ID on the active
// engine node. The host completes it using the request correlation data.
func (c *Context) Submit(kind host.RequestKind, payload core.Value) int64 {
	if c.PurePredicate {
		c.phaseInvalid = true
		return 0
	}
	if c.deferred {
		return 0
	}
	if c.finalizer != nil && c.Engine != nil && c.Program.FinalizationNow != nil {
		deadline := c.Program.FinalizerDeadline(c.Engine.NodeID())
		if deadline != 0 && c.Program.FinalizationNow(c.Program.FinalizationHost) >= deadline {
			c.finalizer.Expired = true
			return 0
		}
	}
	if c.Phase == PlanningPhase {
		c.phaseInvalid = true
		return 0
	}
	if (c.Phase == ResolvingPhase || c.Phase == RenderingPhase) && kind != host.RequestReadFile && kind != host.RequestEnvironment {
		c.phaseInvalid = true
		return 0
	}
	if !c.requestAllowed(kind, payload) {
		c.denied = true
		return 0
	}
	if c.Engine == nil || c.Requests == nil {
		return 0
	}
	id := c.Requests.Submit(c.Engine.NodeID(), c.Engine.Generation(), c.Engine.Attempt(), kind, payload)
	// Internal monotonic clock requests only service deadlines and scheduling.
	// The user-visible clock operation separately records its unvalidated read.
	if id != 0 && (c.TrackUnvalidatedReads || kind != host.RequestProcess) && kind != host.RequestReadFile && kind != host.RequestEnvironment && kind != host.RequestMonotonicTime && kind != host.RequestProcessStageIO {
		c.UnvalidatedRead()
	}
	if id != 0 {
		if kind == host.RequestProcess {
			if stage := c.functionStage; stage != nil && stage.node != nil && stage.node.ID == c.Engine.NodeID() {
				stage.bodyProcessID = id
			}
			c.observeProcessEnvironment(payload)
			if c.commandOutput != nil && host.PayloadBool(payload, "stream") {
				c.Program.registerCommandOutput(id, c.commandOutput)
			}
			if c.asyncHandle != nil {
				c.asyncHandle.task.processSubmitted(id, c)
			}
		}
		c.Engine.Submit(id)
	}
	return id
}

// submitSource is evaluator-only: no public operation or read grant can issue
// an authored source load. The host still decides whether it supports the kind.
func (c *Context) submitSource(name string) int64 {
	if c == nil || c.PurePredicate || c.Engine == nil || c.Requests == nil || !path.IsAbs(name) || strings.ContainsAny(name, "\x00") {
		return 0
	}
	request := core.NewString(c.Run, name)
	id := c.Requests.Submit(c.Engine.NodeID(), c.Engine.Generation(), c.Engine.Attempt(), host.RequestLoadSource, request)
	request.Free(c.Run)
	if id != 0 {
		if c.Program.sourceRequests == nil {
			c.Program.sourceRequests = make(map[string]bool)
		}
		c.Program.sourceRequests[strings.Clone(name)] = true
		c.Engine.Submit(id)
	}
	return id
}

func (c *Context) requestAllowed(kind host.RequestKind, payload core.Value) bool {
	if kind == host.RequestForeignShell {
		shell := host.PayloadText(payload, "shell")
		return shell != "" && c.DirectUnit != nil && c.Unit == c.DirectUnit && authorizeExecutable(c, shell)
	}
	if kind == host.RequestProcessStageIO {
		stage := c.functionStage
		if stage == nil || stage.node == nil || c.Engine == nil {
			return false
		}
		owner := stage.node
		if host.PayloadText(payload, host.FieldOp) == host.StageWatch {
			owner = stage.watcher
		}
		return owner != nil && c.Engine.NodeID() == owner.ID &&
			host.PayloadInt(payload, "process") == stage.graph && host.PayloadInt(payload, "stage") == int64(stage.index)
	}
	if kind == host.RequestLoadSource || kind == host.RequestProcessSignal {
		return false
	}
	if kind == host.RequestRecordRead {
		if host.PayloadBool(payload, "stdin") {
			return c.Program != nil && c.Program.InputSupplied && !c.InputClosed && host.PayloadPath(payload) == ""
		}
		return c.Allows(Read, host.PayloadPath(payload))
	}
	var capability Capability
	switch kind {
	case host.RequestPublishFile:
		staged := host.PayloadText(payload, "staged")
		destination := host.PayloadText(payload, "destination")
		return staged != "" && destination != "" && c.Allows(Read, staged) && c.Allows(Write, staged) && c.Allows(Write, destination)
	case host.RequestReadFile:
		capability = Read
	case host.RequestWriteFile:
		capability = Write
	case host.RequestProcess:
		capability = Run
		if parent := host.PayloadStageParent(payload); parent.Graph != 0 {
			stage := c.functionStage
			if stage == nil || stage.graph != parent.Graph || stage.index != parent.Index {
				return false
			}
		}
		input, output := host.PayloadText(payload, host.FieldInput), host.PayloadText(payload, host.FieldOutput)
		if (input != "" && !c.Allows(Read, input)) || (output != "" && !c.Allows(Write, output)) {
			return false
		}
		stages := host.PayloadStages(payload)
		kinds := host.PayloadList(payload, "kinds")
		setups := host.PayloadSetups(payload)
		hasEmission, hasExecutable := false, false
		for i := range stages {
			if i < len(setups) {
				input, output := host.PayloadText(setups[i], host.FieldInput), host.PayloadText(setups[i], host.FieldOutput)
				errorPath := host.PayloadText(setups[i], host.FieldError)
				if (input != "" && !c.Allows(Read, input)) || (output != "" && !c.Allows(Write, output)) || (errorPath != "" && !c.Allows(Write, errorPath)) {
					return false
				}
			}
			// Operators the host implements launch no command, so there is no
			// executable to authorize. "each" carries a command template and does.
			if i < len(kinds) {
				if operator := host.LookupOperatorKind(kinds[i].Text); operator != nil && !operator.Argv {
					hasEmission = hasEmission || operator.Kind == "emit" || operator.Kind == "callable"
					continue
				}
			}
			hasExecutable = true
			if stages[i].Kind != core.List || len(stages[i].List) == 0 || stages[i].List[0].Kind != core.String || !authorizeExecutable(c, stages[i].List[0].Text) {
				return false
			}
		}
		if hasEmission && !hasExecutable {
			return true
		}
	case host.RequestEnvironment:
		capability = Env
	default:
		for i := range c.activeCapabilities {
			unrestricted := false
			for j := range c.Grants {
				if c.Grants[j].Capability == c.activeCapabilities[i] && len(c.Grants[j].Names) == 0 {
					unrestricted = true
					break
				}
			}
			if !unrestricted {
				return false
			}
		}
		return true
	}
	name := host.PayloadPath(payload)
	if name == "" {
		for i := range c.Grants {
			if c.Grants[i].Capability == capability && len(c.Grants[i].Names) == 0 {
				return true
			}
		}
		return false
	}
	if kind == host.RequestReadFile && host.PayloadText(payload, host.FieldOp) == host.OpWildcard && strings.IndexByte(name, '\\') >= 0 {
		// Escapes encode matching provenance, not different filesystem authority.
		a := c.Run
		if a == nil {
			a = mem.System
		}
		decoded := slices.Clone([]byte(name))
		n := 0
		for i := 0; i < len(name); i++ {
			if name[i] == '\\' && i+1 < len(name) {
				i++
			}
			decoded[n] = name[i]
			n++
		}
		allowed := c.Allows(capability, string(decoded[:n]))
		mem.FreeSlice(nil, decoded)
		return allowed
	}
	return c.Allows(capability, name)
}

// Resume binds a retained context to a new engine call and its completion.
func (c *Context) Resume(engine *core.EngineContext) {
	c.Engine, c.Requests = engine, c.Program.Requests
	c.completionConsumed, c.denied, c.phaseInvalid = false, false, false
}

// Completion returns the host completion that resumed this evaluation, if any.
func (c *Context) Completion() core.Completion {
	if c.Engine == nil || c.completionConsumed {
		return core.Completion{}
	}
	return c.Engine.Completion()
}
func (c *Context) TakeCompletion() core.Completion {
	completion := c.Completion()
	if completion.RequestID != 0 {
		c.completionConsumed = true
	}
	return completion
}

// Call borrows already evaluated values; the caller retains their ownership.
func (c *Context) Call(callable core.Value, values []core.Value) Result {
	if c == nil {
		return failure(mem.System, "EXPR_INVALID", source.Span{}, "expected a function")
	}
	if c.Program == nil || callable.Kind != core.Callable {
		return failure(c.Run, "EXPR_INVALID", source.Span{}, "expected a function")
	}
	// Embedders can supply malformed/cyclic graphs. Validate before Clone,
	// which (unlike operation validation) assumes a finite owned tree.
	for i := range values {
		if !borrowableValue(values[i], 0) {
			return failure(c.Run, "EXPR_INVALID", c.Span, "argument nesting must be below 256; cyclic values are unsupported")
		}
	}
	owned := c.Program.spareCallArgs
	if cap(owned) >= len(values) {
		c.Program.spareCallArgs = nil
		owned = owned[:len(values)]
	} else {
		owned = make([]core.Value, len(values))
	}
	for i := range values {
		owned[i] = borrowValue(c.Run, values[i])
	}
	result := c.Program.callValues(callable.Handle.(*Function), owned, c, c.Span)
	freeValues(c.Run, owned)
	if cap(owned) <= 3 && cap(owned) > cap(c.Program.spareCallArgs) {
		c.Program.spareCallArgs = owned[:0]
	}
	return result
}

func borrowableValue(value core.Value, depth int) bool {
	if depth >= 256 {
		return false
	}
	for i := range value.List {
		if !borrowableValue(value.List[i], depth+1) {
			return false
		}
	}
	for i := range value.Record {
		if !borrowableValue(value.Record[i].Value, depth+1) {
			return false
		}
	}
	return true
}

// CallAt supplies a stable ordinal for callbacks resumed within a collection
// operation. Identical arguments at different indexes are still distinct calls.
func (c *Context) CallAt(callable core.Value, values []core.Value, index int) Result {
	previous := c.CallPath
	c.CallPath = invocationPath(c.Run, previous, c.Span.Start, index)
	r := c.Call(callable, values)
	mem.FreeString(c.Run, c.CallPath)
	c.CallPath = previous
	return r
}

// CallEachAt invokes a collection callback with its fixed arguments and, when
// the callable declares one more parameter, the item's key: a list position
// or a record field name.
func (c *Context) CallEachAt(callable core.Value, values []core.Value, key core.Value, index int) Result {
	args := slices.Clip(values)
	if c.accepts(callable, len(values)+1) {
		args = append(args, key)
	}
	return c.CallAt(callable, args, index)
}

// accepts reports whether a callable declares at least count parameters.
func (c *Context) accepts(callable core.Value, count int) bool {
	if c.Program == nil || callable.Kind != core.Callable {
		return false
	}
	function, ok := callable.Handle.(*Function)
	if !ok {
		return false
	}
	if function.NativeCall != nil {
		return function.Arity >= count
	}
	if function.Kind == FunctionOperation {
		operation := c.Program.operationForCallable(function)
		if operation == nil {
			return false
		}
		if operation.MaxArity < 0 {
			return operation.MinArity >= count
		}
		return operation.MaxArity >= count
	}
	return len(function.Parameters) >= count
}

func invocationPath(_ mem.Allocator, parent string, start int, end int) string {
	var buf [96]byte
	b := append(append(buf[:0], parent...), '/')
	b = append(strconv.AppendInt(b, int64(start), 10), ':')
	b = strconv.AppendInt(b, int64(end), 10)
	return string(b)
}

// FreeCallable releases a temporary function after an operation has finished
// invoking it. Named functions remain owned by their lexical scope.
func (c *Context) FreeCallable(callable *core.Value) { freeCallables(c.Run, callable) }
