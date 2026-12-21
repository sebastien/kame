// Package program compiles Kame scripts and materializes their targets.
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
	"kame/lang/template"
)

type Freshness int

const (
	Fresh Freshness = iota
	Stale
	Unknown
)

type Plan struct {
	Target                string
	Key                   core.ResourceKey
	Rule                  *rule.Rule
	Generator             string
	GeneratorDependencies []string
	RuleSpan              diagnostic.Span
	Body                  []rule.RecipeLine
	Captures              []template.CaptureValue
	Arguments             []ArgumentValue
	Configuration         []string
	Tools                 []Tool
	Inputs                []string
	// StaticInputs are literal and template inputs as authored.
	StaticInputs []string
	// DynamicInputs are the values resolved from expression-form rule inputs.
	// They remain separate so inspection can distinguish authored edges from
	// resources discovered by evaluating definitions.
	DynamicInputs          []string
	ResourceInputs         []PlanInput
	ResolvedInputs         []string
	ResolvedResourceInputs []PlanInput
	Resolved               bool
	Outputs                []string
	Freshness              Freshness
}

type PlanInput struct {
	OrderOnly   bool
	SequenceEnd bool
	// Group is the authored one-based group, including gaps from empty expansions.
	Group int
	// Computed distinguishes expression-origin inputs from coincident literals.
	Computed bool
	Display  string
	Key      core.ResourceKey
}

type PlanResult struct {
	Plan       Plan
	Diagnostic diagnostic.Diagnostic
	Waiting    bool
}

func (p *Plan) Free(a mem.Allocator) {
	if p == nil {
		return
	}
	mem.FreeString(a, p.Target)
	mem.FreeString(a, p.Generator)
	freeStrings(a, p.GeneratorDependencies)
	if p.Key.Name != "" {
		p.Key.Free(a)
	}
	for i := range p.Captures {
		mem.FreeString(a, p.Captures[i].Name)
		mem.FreeString(a, p.Captures[i].Text)
	}
	freeArguments(a, p.Arguments)
	for i := range p.Inputs {
		mem.FreeString(a, p.Inputs[i])
	}
	for i := range p.StaticInputs {
		mem.FreeString(a, p.StaticInputs[i])
	}
	for i := range p.DynamicInputs {
		mem.FreeString(a, p.DynamicInputs[i])
	}
	for i := range p.ResourceInputs {
		mem.FreeString(a, p.ResourceInputs[i].Display)
		p.ResourceInputs[i].Key.Free(a)
	}
	for i := range p.ResolvedInputs {
		mem.FreeString(a, p.ResolvedInputs[i])
	}
	for i := range p.ResolvedResourceInputs {
		mem.FreeString(a, p.ResolvedResourceInputs[i].Display)
		p.ResolvedResourceInputs[i].Key.Free(a)
	}
	for i := range p.Outputs {
		mem.FreeString(a, p.Outputs[i])
	}
	mem.FreeSlice(nil, p.Captures)
	mem.FreeSlice(nil, p.Inputs)
	mem.FreeSlice(nil, p.StaticInputs)
	mem.FreeSlice(nil, p.DynamicInputs)
	mem.FreeSlice(nil, p.ResourceInputs)
	mem.FreeSlice(nil, p.ResolvedInputs)
	mem.FreeSlice(nil, p.ResolvedResourceInputs)
	mem.FreeSlice(nil, p.Outputs)
	freeTools(a, p.Tools)
	freeStrings(a, p.Configuration)
	*p = Plan{}
}

type EventKind int

const (
	TargetStarted EventKind = iota
	ProcessStarted
	ProcessExited
	Stdout
	Stderr
	DependencyDiscovered
	Effect
	TargetValue
	TargetCompleted
	TargetFailed
	TargetCancelled
	CacheWarning
	ServiceState
	TargetReason
	ProcessSnapshot
	TargetEstimate
	InputWarning
)

type Event struct {
	// Deadline for delivery of cleanup output, not a public event field.
	FinalizationDeadlineNS int64
	Decision               string
	Reason                 string
	Message                string
	Aspect                 string
	Kind                   EventKind
	Target                 string
	Key                    core.ResourceKey
	NodeID                 int64
	Generation             int64
	Attempt                int64
	RequestID              int64
	DependencyID           int64
	DependencyKey          core.ResourceKey
	Effect                 string
	State                  string
	Program                string
	Argv                   []string
	RuntimeMS              int64
	EstimateMS             int64
	HasRuntime             bool
	// Native presentation timing; not part of the structured event schema.
	MonotonicNS      int64
	HasMonotonic     bool
	DisplayTruncated bool
	Span             diagnostic.Span
	Data             []byte
	Value            core.Value
	Diagnostic       diagnostic.Diagnostic
	Exit             diagnostic.Termination
	Cached           bool
	Truncated        bool
}

type EventResult struct {
	Event Event
	OK    bool
}

type Handle struct {
	Session       *Session
	Program       *Program
	Root          *core.Root
	Node          *core.Node
	Target        string
	Definition    bool
	valueRevision int64
}

type HandleResult struct {
	Result Result
	Done   bool
}
type HandleStart struct {
	Handle     *Handle
	Diagnostic diagnostic.Diagnostic
}

func (e *Event) Free(a mem.Allocator) {
	mem.FreeString(a, e.Decision)
	mem.FreeString(a, e.Reason)
	mem.FreeString(a, e.Message)
	mem.FreeString(a, e.Aspect)
	mem.FreeString(a, e.Target)
	if e.Key.Name != "" {
		e.Key.Free(a)
	}
	if e.DependencyKey.Name != "" {
		e.DependencyKey.Free(a)
	}
	mem.FreeString(a, e.Program)
	freeStrings(a, e.Argv)
	mem.FreeSlice(nil, e.Data)
	e.Value.Free(a)
	e.Diagnostic.Free(a)
	*e = Event{}
}

func (h *Handle) Free() {
	if h == nil || h.Program == nil {
		return
	}
	p := h.Program
	h.retainSessionStatement()
	if h.Root != nil {
		p.Engine.Release(h.Root)
		// A caller may drop its final handle without issuing Cancel. Forward the
		// resulting engine cancellation immediately so process groups do not wait
		// for another runtime tick that may never occur.
		p.drainCancellations()
	}
	if h.Session != nil {
		p.Eval.ReleaseStatement(h.Node)
		p.CollectProcesses()
	}
	mem.FreeString(p.Alloc, h.Target)
	*h = Handle{}
	mem.Free(p.Alloc, h)
}

type Options struct {
	Watch bool
	// Borrow a descriptor without reading ahead or closing the caller's stream.
	HasInput    bool
	InputFD     int
	PrintResult bool
	// Session compilation verifies source-dependent CLI options after parsing.
	RequireRuleWork    bool
	RequireProcessWork bool
	// TrackTimings records advisory wall-clock history, never freshness evidence.
	TrackTimings bool
	// TimingNow optionally supplies monotonic nanoseconds for a forwarding host.
	// Its caller-owned clock must remain alive until the Program is freed.
	TimingNow   func(any) int64
	TimingClock any
	// Host executes recipe scripts and services the runtime's filesystem and
	// clock. Compile transfers ownership to the Program, which releases it
	// during Program.Free.
	Host        host.ProgramHost
	Directory   string
	Shell       []string
	Environment []string
	// Defines explicitly overrides declared values with literal NAME=VALUE text.
	Defines []string
	// Parameters is authored shorthand: definition overrides, target arguments,
	// or assignment-shaped targets, classified against registered declarations.
	Parameters      []string
	ToolOverrides   []string
	RemoteExecutors []host.ExecutorDescriptor
	DryRun          bool
	// Force bypasses file freshness checks and cached-task lookup for this run.
	Force            bool
	RetainBytes      int
	CaptureLimit     int
	CacheRetainBytes int
	CacheDisabled    bool
	// CacheManifestMax is the encoded fingerprint cap in bytes. Zero selects the
	// 16 MiB spec default. Tests inject a smaller cap to pin overflow boundaries.
	CacheManifestMax int
	TimeoutMS        int64
	RetryCount       int
	Verbose          bool
	Jobs             int
	Grants           []eval.Grant
	// ForwardRequests routes evaluator host requests to an embedding host
	// instead of servicing them locally. The wasm runtime sets it so the
	// JavaScript host can service filesystem, environment, and process work
	// asynchronously. Native callers leave it false.
	ForwardRequests bool
	// DeclarationRead returns an owned candidate list for a scan and kind mask.
	// An empty completion suspends registration until the scan is available.
	DeclarationRead   func(any, string, int) core.Completion
	DeclarationSource func(any, string) core.Completion
	DeclarationHost   any
	// CompositionDiscoveries were observed while selecting source fragments.
	CompositionDiscoveries []DeclarationSnapshot
	// ServiceRetainer owns watch-session services across program generations.
	// ServiceGeneration identifies the replacement graph using it.
	ServiceRetainer   *ServiceRetainer
	ServiceGeneration uint64
	// SharedHost means the caller owns Options.Host and Program.Free must not
	// release it; retained watch services keep using it across generations.
	SharedHost bool
	// RequestIDBase reserves prior host request identities in replacement watch
	// programs so retained process events cannot collide with new requests.
	RequestIDBase     int64
	EvalRequestIDBase int64
	// ResolveTool returns an allocator-owned executable path when a reached
	// recipe references a tool. A nil callback uses paths supplied by the host.
	ResolveTool func(mem.Allocator, string, string, []string) string
	// Ownership records actual production before effects and after successful
	// publication. The caller owns State and the project cleanup lease until
	// shutdown; producers hold it shared and cleanup takes it exclusively.
	Ownership      func(any, *Program, []string, string, bool) diagnostic.Diagnostic
	OwnershipState any
	// LockResources serializes concurrent producers on declared artifact paths
	// and on target names whose recipes have no declared outputs. It runs
	// before effects, and UnlockResources follows terminal completion.
	LockResources       func(any, []LockedResource) diagnostic.Diagnostic
	UnlockResources     func(any, []LockedResource)
	ResourcesState      any
	AutomaticClean      func(any, *Program) diagnostic.Diagnostic
	AutomaticCleanState any
}

// LockedResource is one producer-held resource: a canonical output path or a
// target name. Kind distinguishes the two namespaces for lock reporting.
type LockedResource struct {
	Name string
	Kind string
}

// Tool records a globally declared command and its resolved executable path.
type Tool struct {
	Name        string
	Path        string
	Resolved    bool
	Observed    bool
	Declarative bool
}

type Program struct {
	productionDirty      bool
	productionRevision   int64
	productionValidation any
	productionChanges    []core.ResourceKey
	deferredTerminal     []int
	// definitionEnvironment caches bindDefinitionEnvironment's last identity.
	definitionEnvironment definitionEnvironment
	// Instance indexes (indexInstances): the first indexedInstances instances
	// are indexed by node and artifact, and by rule, captures and arguments.
	instanceNodes    map[*core.Node]int
	instanceKeys     map[instanceKey]int
	indexedInstances int
	// nodeInstances lists every instance of a node (inspection instances can
	// share one); serviceInstances lists the service rule instances.
	nodeInstances    map[*core.Node][]int
	serviceInstances []int
	// cacheDirectories remembers scanned cache directories (pruneCacheDirectory).
	cacheDirectories map[string]*cacheDirectory

	RecordReaders       []recordReaderOwner
	RecordRequests      []host.Request
	AutomaticClean      func(any, *Program) diagnostic.Diagnostic
	AutomaticCleanState any
	automaticCleanRule  *rule.Rule
	Alloc               mem.Allocator
	Engine              *core.Engine
	Eval                *eval.Program
	Parsed              *script.Script
	ParsedOwned         bool
	Host                host.ProgramHost
	// HostStops collects host stop reports for the owner (TakeHostStops).
	HostStops []HostStop
	// ResumeForeground makes host resumes return a released terminal
	// handoff to the resumed request (052 fg).
	ResumeForeground bool
	// BackgroundNode reports nodes of background jobs, whose graphs attach
	// the terminal without taking its foreground (052).
	BackgroundNode          func(nodeID int64) bool
	Options                 Options
	services                *ServiceRetainer
	serviceGeneration       uint64
	servicePins             map[int64]*core.Root
	serviceRetireProcess    map[int64]*serviceRetireWait
	serviceRetireRequest    map[int64]*serviceRetireWait
	servicesDetached        bool
	servicesReloadDetached  bool
	Rules                   []registeredRule
	literalOutputs          map[core.ResourceKey]literalProducer
	buildShell              *expr.Expr
	ResolvedRules           []*rule.Rule
	ScopedRules             []*rule.Rule
	RuleDeclarations        map[*rule.Rule]declarationScope
	GeneratedBatchUsage     map[*expr.Expr]generatedBatchUsage
	firstGenerateSpan       source.Span
	declarationDiscoveries  []declarationDiscovery
	declarationSources      []DeclarationSnapshot
	declarationSourceValues map[string]core.Completion
	declarationIncludes     []*script.Script
	declarationIncludeStack []string
	declarationImportRoots  map[*core.Node]*core.Root
	registrationPending     bool
	GeneratedRuleMeta       []generatedRuleMeta
	Tools                   []Tool
	// Configuration owns the effective literal definition overrides.
	Configuration []string
	// ParameterDefinitions owns shorthand operands consumed as definition
	// overrides, so target normalization can omit them; these are not declarations.
	ParameterDefinitions []string
	SourceSignature      core.Signature
	Instances            []instance
	Events               []Event
	// Optional observation around actual scheduler dispatch, never a work request.
	ObserveWork func(*core.Node, string, bool)
	// Prepared dispatch batches let a freestanding host publish work before a
	// synchronous evaluator call. Selection/order are the same as a normal tick.
	workPrepared        bool
	workDispatching     bool
	collectingProcesses bool
	workReady           []*core.Node
	workIndex           int
	activeJobs          []jobSlot
	nextRequest         int64
	Pending             []pendingRequest
	epoch               int64
	// Forwarding mirrors Options.ForwardRequests; Outbound holds requests an
	// embedding host must service and complete.
	InspectionWaiting bool
	pendingInspection any
	Forwarding        bool
	// SessionPolicy makes legacy recipe launches inherit runner capability grants.
	SessionPolicy bool
	Outbound      []host.Request
}

type pendingRequest struct {
	ForeignShell     bool
	TypedCapture     bool
	CaptureStdout    bool
	CaptureStderr    bool
	StdoutLimit      int64
	StderrLimit      int64
	StdoutBytes      int64
	StderrBytes      int64
	CaptureOverflow  bool
	Graph            core.Value // owned prepared topology for live inspection, never stdout
	Capture          bool
	Stream           bool
	Program          string
	Argv             []string
	DisplayTruncated bool
	Started          bool
	StartedNS        int64
	ID               int64
	NodeID           int64
	Generation       int64
	Attempt          int64
}

// ServiceConfig owns the validated, bounded lifecycle policy for one service
// rule. Empty probe argv means that probe is disabled.
type ServiceConfig struct {
	ReadyArgv       []string
	ReadyInterval   int64
	ReadyTimeout    int64
	HealthArgv      []string
	HealthInterval  int64
	HealthFailures  int64
	RestartAttempts int64
	RestartBackoff  int64
	StopGrace       int64
	LogBytes        int64
}

func (c *ServiceConfig) Free(a mem.Allocator) {
	freeStrings(a, c.ReadyArgv)
	freeStrings(a, c.HealthArgv)
	*c = ServiceConfig{}
}

type registeredRule struct{ Rule *rule.Rule }
type generatedRuleMeta struct {
	Rule         *rule.Rule
	Dependencies []string
}
type instance struct {
	timingKey              [32]byte
	timingStarted          int64
	timingEstimate         int64
	timingReady            bool
	timingPending          bool
	timingExecuted         bool
	timingExecutedAt       int64
	Artifacts              []*core.Node
	OwnershipPaths         []string
	Resources              []LockedResource
	ReasonIdentities       []reasonIdentity
	Service                ServiceConfig
	ServiceState           string
	ServiceProcessID       int64
	ServiceReady           bool
	ServiceReadyDeadline   int64
	ServiceNextProbe       int64
	ServiceProbeID         int64
	ServiceProbeHealth     bool
	ServiceClockID         int64
	ServiceTimerID         int64
	ServiceNextHealth      int64
	ServiceHealthFailures  int64
	ServiceRestartCount    int64
	ServiceRestartPending  bool
	ServiceRestartDeadline int64
	ServiceRestartTimerID  int64
	Shell                  []string
	Kash                   bool
	KameExpression         *expr.Expr
	Executor               string
	ExecutorVersion        string
	ExecutionInputs        []host.ExecutionArtifact
	ExecutionOutputs       []string
	ExecutionKey           [32]byte
	MetadataEnvironment    []string
	EnvironmentRead        []string
	EnvironmentUnset       []string
	// Terminal is the rule metadata's terminal-handoff grant (051).
	Terminal             eval.TerminalAuthority
	SettingsDependencies []string
	SettingsDiagnostic   diagnostic.Diagnostic
	KashRunning          bool
	KashContext          *eval.Context
	KashPrepared         bool
	KashPreparing        bool
	// Environment owns the resolved child-process assignments.
	Environment []string
	// BodyWrites are canonical paths a bare task's own body wrote this run.
	BodyWrites          []string
	EnvironmentClaimed  bool
	EnvironmentConflict bool
	NewerInputs         *newerInputState
	FileContext         *fileContextState
	FileContextReady    bool
	PreflightChecked    bool
	FileContextKey      [32]byte
	AcceptedRecord      core.SignatureRecord
	Rule                *rule.Rule
	Captures            []template.CaptureValue
	Node                *core.Node
	Plan                Plan
	retained            *RetainedService
	// Inspection instances resolve read-only inputs, definitions, or artifact status. They must not
	// satisfy normal target lookup or participate in build execution.
	Inspection           bool
	InspectionStatus     *inspectionStatusState
	inspectionRoot       *core.Root
	ForwardEffects       *forwardEffectsState
	VerifyOutputs        bool
	VerifyPending        bool
	VerifyIndex          int
	Script               string
	LineSpans            []diagnostic.Span
	Operations           []string
	CacheFingerprint     [32]byte
	CacheManifest        []byte
	CacheStdout          []byte
	CacheStderr          []byte
	CacheStdoutTruncated bool
	CacheStderrTruncated bool
	CacheReady           bool
	cacheStartedAt       int64
	cachePending         bool
	cacheWaitingLock     bool
	cacheLockHeld        bool
	cacheLockStripe      int
	retryCount           int
	started              bool
	startedGeneration    int64
	terminalEmitted      bool
	terminalGeneration   int64
	valueRevision        int64
	satisfiedEpoch       int64
	runEpoch             int64
	// readyInputs are this generation's resolved inputs, all requested and
	// current when the engine's change stamp was readyChanges and the run
	// epoch was readyEpoch (see produce).
	readyInputs     *readyInputs
	readyGeneration int64
	readyChanges    int64
	readyEpoch      int64
}

type readyInputs struct {
	inputs    []string
	resources []PlanInput
	// values are the rule frame's input values built from inputs and the
	// resources at valuesResources, with their signature (see render).
	values          []core.Value
	valuesSignature core.Signature
	valuesResources *PlanInput
	valuesBuilt     bool
}

func (r *readyInputs) free(a mem.Allocator) {
	if r != nil {
		freeStrings(a, r.inputs)
		freePlanInputs(a, r.resources, true)
		freeValues(a, r.values)
	}
}

type selection struct {
	Rule       *rule.Rule
	Output     rule.Target // Borrowed matched declaration output and authored span.
	Captures   []template.CaptureValue
	Arguments  []ArgumentValue
	Target     string
	Diagnostic diagnostic.Diagnostic
	Ambiguous  bool
}

// ArgumentValue is a bound named target argument. It remains separate from
// file-pattern captures throughout planning and instance identity.
type ArgumentValue struct {
	Name  string
	Value string
}

type CompileResult struct {
	Program             *Program
	Diagnostics         []diagnostic.Diagnostic
	Discoveries         []DeclarationSnapshot
	RegistrationPending bool
}
type CompileSource struct {
	Name string
	Text string
	Lang string
	// Signature identifies original file bytes, not this split fragment.
	Signature core.Signature
	// SourceDirectory is an absolute lexical loading base, never a display label.
	SourceDirectory string
	// Offset is the byte position of Text in its original source file.
	Offset int
	// Includes borrows the outer-to-inner authored inclusion path for this part.
	Includes []diagnostic.Frame
}

// Free releases the compilation envelope, not the Program. Retain a successful
// Program before calling Free; its lifetime ends with Program.Free.
func (r *CompileResult) Free(a mem.Allocator) {
	for i := range r.Diagnostics {
		r.Diagnostics[i].Free(a)
	}
	mem.FreeSlice(nil, r.Diagnostics)
	for i := range r.Discoveries {
		r.Discoveries[i].Free(a)
	}
	mem.FreeSlice(nil, r.Discoveries)
	*r = CompileResult{}
}
