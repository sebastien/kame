package wasm

import (
	"bytes"
	"kame/cli"
	"kame/core"
	"kame/diagnostic"
	"kame/host"
	json "kame/internal/jsonstream"
	"kame/internal/mem"
	"kame/lang/eval"
	"kame/lang/expr"
	"kame/lang/rule"
	"kame/lang/script"
	"kame/operations"
	"kame/program"
	"slices"
)

// Runtime is the portable, single-owner state machine used by the wasm ABI.
// It deliberately neither performs host work nor creates a thread.
type Runtime struct {
	FinalizationEnabled  bool
	FinalizationNS       int64
	FinalizationRequests []host.Request
	Alloc                mem.Allocator
	Arena                *Heap
	OwnArena             bool
	Engine               *core.Engine
	Eval                 *eval.Program
	Parsed               *script.Script
	Registry             *eval.Registry
	Node                 *core.Node
	Expr                 *expr.Expr
	ExprParsed           *expr.Result
	// Target mode uses the portable build runtime with an in-memory host. It is
	// mutually exclusive with the single-expression mode above.
	Host                        *MemoryHost
	Program                     *program.Program
	expressionProgram           *program.Program // Owns the evaluator and engine for composed expressions.
	Session                     *program.Session
	BuildSources                []program.CompileSource
	BuildCompositionDiscoveries []program.DeclarationSnapshot
	BuildDefines                []string
	BuildParameters             []string
	BuildToolOverrides          []string
	BuildEnvironment            []string
	BuildForce                  bool
	BuildTrackTimings           bool
	BuildJobs                   int
	BuildTimeoutMS              int64
	BuildRetryCount             int
	BuildRetainBytes            int
	BuildCaptureLimit           int
	declarationRequests         declarationRequests
	declarationSnapshots        []program.DeclarationSnapshot
	Handle                      *program.Handle
	Watching                    bool
	watchCanceled               bool
	Finalizing                  bool
	WatchHandles                []*program.Handle
	Environment                 []string
	ToolPaths                   []program.Tool
	services                    *program.ServiceRetainer
	serviceGeneration           uint64
	InspectionGrants            []eval.Grant
	InspectionPolicy            bool
	Forwarding                  bool
	EventJSON                   []byte
	Effects                     []eval.Effect
	EffectIndex                 int
	// Directory is owned by Alloc. It defaults to "."; hosts use SetDirectory
	// to replace the working directory the build runtime canonicalizes against.
	Directory string
}

type runtimeState struct {
	Runtime *Runtime
}

type RuntimeResult struct {
	Exit       diagnostic.Termination
	Value      core.Value
	Diagnostic core.Diagnostic
	Done       bool
}

type RuntimeStart struct {
	Runtime *Runtime
	Result  PureResult
}

func runtimeAllocator(r *Runtime) mem.Allocator {
	if r != nil {
		return r.Alloc
	}
	return mem.System
}

func (r *RuntimeResult) Free(a mem.Allocator) {
	r.Value.Free(a)
	r.Diagnostic.Free(a)
	*r = RuntimeResult{}
}

// NewRuntime compiles source without performing filesystem or process work.
func NewRuntime(a mem.Allocator, source string) RuntimeStart {
	return newRuntime(a, nil, "<wasm-source>", source)
}

// NewKameRuntime compiles a named Kame program for embedding operations.
func NewKameRuntime(a mem.Allocator, name, text string) RuntimeStart {
	return newRuntime(a, nil, name, text)
}

// NewRuntimeIn creates an instance whose logical lifetime is bounded by buf.
// The private heap descriptor uses mem.System and is released by Runtime.Free.
// Failed construction returns diagnostics owned by mem.System, not buf.
// name labels the source in diagnostics; an empty name keeps the default.
func NewRuntimeIn(buf []byte, name string, source string) RuntimeStart {
	arena := mem.Alloc[Heap](mem.System)
	*arena = NewHeap(buf)
	result := newRuntime(arena, arena, name, source)
	if result.Runtime == nil {
		old := result.Result
		result.Result.Text = pureText(mem.System, old.Text)
		result.Result.Code = pureText(mem.System, old.Code)
		result.Result.Message = pureText(mem.System, old.Message)
		arena.Reset()
		mem.Free(mem.System, arena)
	} else {
		result.Runtime.OwnArena = true
	}
	return result
}

// NewRuntimeWithHeap borrows a host-owned allocator descriptor. The descriptor
// stays outside the logical heap so an ABI allocation-failure boundary can
// discard a partially constructed runtime without traversing its objects.
func NewRuntimeWithHeap(arena *Heap, name string, source string) RuntimeStart {
	arena.Reset()
	return newRuntime(arena, arena, name, source)
}

func newRuntime(a mem.Allocator, arena *Heap, name string, source string) RuntimeStart {
	if name == "" {
		name = "<wasm-source>"
	}
	return startRuntime(a, arena, script.ParseKameFile(a, name, source))
}

func startRuntime(a mem.Allocator, arena *Heap, parsed *script.Script) RuntimeStart {
	if len(parsed.Diagnostics) != 0 {
		return RuntimeStart{Result: parseFailure(a, parsed)}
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
		return RuntimeStart{Result: out}
	}
	evalProgram := compiled.Program
	compiled.Free(a)
	evalProgram.SetGrants([]eval.Grant{{Capability: eval.Read}, {Capability: eval.Write}, {Capability: eval.Run}, {Capability: eval.Env}})
	evalProgram.DirectHostRequests = true
	runtime := mem.Alloc[Runtime](a)
	runtime.Alloc, runtime.Arena, runtime.Engine, runtime.Eval, runtime.Parsed, runtime.Registry = a, arena, engine, evalProgram, parsed, registry
	evalProgram.SetDefinitionEffectSink(sessionEffect, runtime)
	runtime.Host = NewMemoryHost(a)
	runtime.Directory = pureText(a, ".")
	runtime.Environment = nil
	return RuntimeStart{Runtime: runtime}
}

// RequestExpression schedules one expression in a one-shot runtime. Expression
// and build modes are mutually exclusive, including after completion.
func (r *Runtime) RequestExpression(text string) PureResult {
	if r == nil || r.Node != nil || r.Program != nil {
		a := runtimeAllocator(r)
		return PureResult{Code: pureText(a, "PHASE_INVALID"), Message: pureText(a, "runtime already has an active expression")}
	}
	parsed := rule.ParseExpression(r.Alloc, "<wasm-expr>", text)
	if len(parsed.Diagnostics) != 0 || parsed.Expr == nil {
		parsed.Free()
		return PureResult{Code: pureText(r.Alloc, "PARSE_ERR"), Message: pureText(r.Alloc, "expected one valid expression")}
	}
	if len(r.BuildSources) != 0 {
		compiled := r.compileBuild(program.Options{
			Directory: r.Directory, Environment: r.Environment,
			Grants: r.grants(), ForwardRequests: r.Forwarding,
		})
		defer compiled.Free(r.Alloc)
		if compiled.RegistrationPending {
			parsed.Free()
			return PureResult{HostNeeded: true}
		}
		r.freeDeclarationReads()
		if compiled.Program == nil {
			parsed.Free()
			return r.buildCompileFailure(&compiled)
		}
		r.Eval.Free()
		r.Engine.Free()
		r.expressionProgram = compiled.Program
		r.Eval, r.Engine = compiled.Program.Eval, compiled.Program.Engine
		r.Eval.DirectHostRequests = true
		r.Eval.DefinitionDependencyContextObserver = nil
		r.Eval.SetDefinitionEffectSink(sessionEffect, r)
		origin := 0
		if r.BuildSources[0].SourceDirectory != "" {
			origin = 1
		}
		eval.SetExpressionSourceOrigin(parsed.Expr, origin, parsed.Source)
	}
	r.Expr, r.ExprParsed = parsed.Expr, parsed
	r.Eval.SetDefinitionCwd(r.Directory)
	r.Eval.SetDefinitionDependencyObserver(observeExpressionTool, r)
	state := mem.Alloc[runtimeState](r.Alloc)
	state.Runtime = r
	key := core.NewResourceKey(r.Alloc, core.ResourceTarget, "<wasm-expr>")
	r.Node = r.Engine.AddOwned(key, runExpression, state, freeRuntimeState)
	key.Free(r.Alloc)
	if r.Node == nil {
		return PureResult{Code: pureText(r.Alloc, "PHASE_INVALID"), Message: pureText(r.Alloc, "cannot schedule expression")}
	}
	if r.expressionProgram != nil {
		r.Eval.AttachImports(r.Node)
	}
	r.Engine.Request(r.Node)
	return PureResult{}
}

// Prepare compiles the instance source into a build runtime without starting a
// root, for planning and inspection. It is mutually exclusive with the
// expression and target roots.
func (r *Runtime) Prepare() PureResult {
	if r == nil || r.Program != nil || r.Node != nil {
		a := runtimeAllocator(r)
		return PureResult{Code: pureText(a, "PHASE_INVALID"), Message: pureText(a, "runtime already has an active root")}
	}
	if r.Host == nil {
		r.Host = NewMemoryHost(r.Alloc)
	}
	grants := []eval.Grant{{Capability: eval.Read}, {Capability: eval.Write}, {Capability: eval.Run}, {Capability: eval.Env}}
	options := program.Options{Host: r.Host, Directory: r.Directory, Jobs: 1, Environment: r.Environment, Grants: grants, ForwardRequests: r.Forwarding}
	if r.InspectionPolicy {
		options.Grants = r.InspectionGrants
	}
	compiled := r.compileBuild(options)
	if compiled.RegistrationPending {
		r.Host = nil // The suspended compile released its private program and host.
		compiled.Free(r.Alloc)
		return PureResult{HostNeeded: true}
	}
	r.freeDeclarationReads()
	if compiled.Program == nil {
		r.Host = nil
		out := r.buildCompileFailure(&compiled)
		compiled.Free(r.Alloc)
		return out
	}
	r.Host = nil
	r.Program = compiled.Program
	r.Program.Eval.SetDefinitionEffectSink(program.DefinitionEventEffect, r.Program)
	compiled.Free(r.Alloc)
	r.applyToolPaths()
	return PureResult{}
}

// InspectionGrant configures the same capability policy used by the native
// driver. An empty capability clears defaults; names are optional scope roots.
func (r *Runtime) InspectionGrant(capability string, name string) bool {
	if r == nil || r.Program != nil {
		return false
	}
	if capability == "" {
		for i := range r.InspectionGrants {
			for j := range r.InspectionGrants[i].Names {
				mem.FreeString(r.Alloc, r.InspectionGrants[i].Names[j])
			}
			mem.FreeSlice(nil, r.InspectionGrants[i].Names)
		}
		mem.FreeSlice(nil, r.InspectionGrants)
		r.InspectionGrants = nil
		r.InspectionPolicy = true
		if r.Eval != nil {
			r.Eval.SetGrants(nil)
		}
		return true
	}
	grant := eval.Grant{}
	switch capability {
	case "read":
		grant.Capability = eval.Read
	case "write":
		grant.Capability = eval.Write
	case "run":
		grant.Capability = eval.Run
	case "env":
		grant.Capability = eval.Env
	default:
		return false
	}
	if name != "" {
		grant.Names = append(grant.Names, pureText(r.Alloc, name))
	}
	r.InspectionGrants = append(r.InspectionGrants, grant)
	r.InspectionPolicy = true
	if r.Eval != nil {
		r.Eval.SetGrants(r.InspectionGrants)
	}
	return true
}

// SetToolPath supplies host-resolved paths without treating unused missing tools
// as compilation failures. Paths may be supplied before target compilation.
func (r *Runtime) SetToolPath(name string, path string) bool {
	if r == nil || name == "" {
		return false
	}
	if r.Program != nil {
		return r.Program.SetToolPath(name, path)
	}
	for i := range r.ToolPaths {
		if r.ToolPaths[i].Name == name {
			mem.FreeString(r.Alloc, r.ToolPaths[i].Path)
			r.ToolPaths[i].Path = pureText(r.Alloc, path)
			return true
		}
	}
	r.ToolPaths = append(r.ToolPaths, program.Tool{Name: pureText(r.Alloc, name), Path: pureText(r.Alloc, path)})
	return true
}

func (r *Runtime) applyToolPaths() {
	r.applyToolPathsTo(r.Program)
}

func (r *Runtime) applyToolPathsTo(p *program.Program) {
	for i := range r.ToolPaths {
		p.SetToolPath(r.ToolPaths[i].Name, r.ToolPaths[i].Path)
	}
}

// ToolsCheckJSON returns schema-1 diagnostic events, or empty text on success.
// The dependency traversal is shared with the native CLI and never runs recipes.
func (r *Runtime) ToolsCheckJSON(target string) PureResult {
	return r.toolsCheckJSON(target, false)
}

// ToolsCheckReportJSON adds the CLI result without changing the legacy query.
func (r *Runtime) ToolsCheckReportJSON(target string) PureResult {
	return r.toolsCheckJSON(target, true)
}

func (r *Runtime) toolsCheckJSON(target string, report bool) PureResult {
	if r == nil || r.Program == nil {
		a := runtimeAllocator(r)
		return PureResult{Code: pureText(a, "PHASE_INVALID"), Message: pureText(a, "no compiled build source")}
	}
	result := r.Program.RequiredTools(target)
	if result.Waiting {
		result.Free(r.Alloc)
		return PureResult{HostNeeded: true}
	}
	var buffer bytes.Buffer
	if result.Diagnostic.Code != "" {
		program.WriteJSONDiagnostic(&buffer, result.Diagnostic)
	} else {
		for i := range result.Uses {
			use := result.Uses[i]
			if r.Program.ResolveTool(use.Name) != "" {
				continue
			}
			d := diagnostic.Diagnostic{Code: "TOOL_MISSING", Severity: diagnostic.Error, Message: "required tool not found or not executable: " + use.Name, Source: use.Source, Span: use.Span, Target: use.Target, TargetStack: use.TargetStack, Tips: []string{"install the tool or add its executable directory to PATH"}}
			program.WriteJSONDiagnostic(&buffer, d)
		}
	}
	if report {
		cli.WriteToolsCheckResult(&buffer, r.Program, target, result.Uses)
	}
	text := pureText(r.Alloc, buffer.String())
	buffer.Reset()
	result.Free(r.Alloc)
	return PureResult{Text: text}
}

// PlanJSON returns the recursive schema-2 plan. expand is retained in the ABI;
// read-only input discovery is now automatic.
func (r *Runtime) PlanJSON(target string, expand bool) PureResult {
	_ = expand
	if r == nil || r.Program == nil {
		a := runtimeAllocator(r)
		return PureResult{Code: pureText(a, "PHASE_INVALID"), Message: pureText(a, "no compiled build source")}
	}
	var buffer bytes.Buffer
	targets := []string{target}
	d := r.Program.WriteInspection(&buffer, targets, -1, "plan")
	if r.Program.InspectionWaiting {
		buffer.Reset()
		return PureResult{HostNeeded: true}
	}
	if d.Code != "" {
		program.WriteJSONDiagnostic(&buffer, d)
		d.Free(r.Alloc)
	}
	text := pureText(r.Alloc, buffer.String())
	buffer.Reset()
	return PureResult{Text: text}
}

// ListJSON returns declared rule outputs without selecting or building a root.
func (r *Runtime) ListJSON(query string) PureResult {
	if r == nil || r.Program == nil {
		a := runtimeAllocator(r)
		return PureResult{Code: pureText(a, "PHASE_INVALID"), Message: pureText(a, "no compiled build source")}
	}
	var buffer = bytes.Buffer{}
	r.Program.WriteTargetList(&buffer, query)
	text := pureText(r.Alloc, buffer.String())
	buffer.Reset()
	return PureResult{Text: text}
}

// ListReportJSON adds kind and read-only freshness for human catalogue output.
func (r *Runtime) ListReportJSON(query string) PureResult {
	if r == nil || r.Program == nil {
		a := runtimeAllocator(r)
		return PureResult{Code: pureText(a, "PHASE_INVALID"), Message: pureText(a, "no compiled build source")}
	}
	var buffer = bytes.Buffer{}
	r.Program.WriteTargetReport(&buffer, query)
	if r.Program.InspectionWaiting {
		buffer.Reset()
		return PureResult{HostNeeded: true}
	}
	text := pureText(r.Alloc, buffer.String())
	buffer.Reset()
	return PureResult{Text: text}
}

// GraphJSON returns a schema-2 input or output inventory.
func (r *Runtime) GraphJSON(target string, depth int, kind string) PureResult {
	if r == nil || r.Program == nil {
		a := runtimeAllocator(r)
		return PureResult{Code: pureText(a, "PHASE_INVALID"), Message: pureText(a, "no compiled build source")}
	}
	var buffer bytes.Buffer
	d := r.Program.WriteGraph(&buffer, target, depth, kind)
	if r.Program.InspectionWaiting {
		buffer.Reset()
		return PureResult{HostNeeded: true}
	}
	if d.Code != "" {
		program.WriteJSONDiagnostic(&buffer, d)
		out := PureResult{Text: pureText(r.Alloc, buffer.String())}
		d.Free(r.Alloc)
		buffer.Reset()
		return out
	}
	text := pureText(r.Alloc, buffer.String())
	buffer.Reset()
	return PureResult{Text: text}
}

// PlanRootsJSON accepts a JSON root array so multiple CLI roots share one plan query.
func (r *Runtime) PlanRootsJSON(encoded string, depth int) PureResult {
	return r.PlanQueryJSON(encoded, depth, false)
}

// PlanQueryJSON shares one upstream or affected plan across a JSON root array.
func (r *Runtime) PlanQueryJSON(encoded string, depth int, affected bool) PureResult {
	if r == nil || r.Program == nil {
		a := runtimeAllocator(r)
		return PureResult{Code: pureText(a, "PHASE_INVALID"), Message: pureText(a, "no compiled build source")}
	}
	var value core.Value
	if !core.ParseJSON(r.Alloc, []byte(encoded), &value) {
		r.Program.CancelInspection()
		return PureResult{Code: pureText(r.Alloc, "OPT_VALUE_INVALID"), Message: pureText(r.Alloc, "invalid inspection roots")}
	}
	defer value.Free(r.Alloc)
	if value.Kind != core.List || len(value.List) == 0 {
		r.Program.CancelInspection()
		return PureResult{Code: pureText(r.Alloc, "OPT_VALUE_INVALID"), Message: pureText(r.Alloc, "inspection roots must be a nonempty string array")}
	}
	targets := make([]string, len(value.List))
	defer mem.FreeSlice(nil, targets)
	for i := range value.List {
		if value.List[i].Kind != core.String || value.List[i].Text == "" {
			r.Program.CancelInspection()
			return PureResult{Code: pureText(r.Alloc, "OPT_VALUE_INVALID"), Message: pureText(r.Alloc, "inspection roots must be nonempty strings")}
		}
		targets[i] = value.List[i].Text
	}
	var buffer = bytes.Buffer{}
	kind := "plan"
	if affected {
		kind = "affected"
	}
	d := r.Program.WriteInspection(&buffer, targets, depth, kind)
	if r.Program.InspectionWaiting {
		buffer.Reset()
		return PureResult{HostNeeded: true}
	}
	if d.Code != "" {
		program.WriteJSONDiagnostic(&buffer, d)
		d.Free(r.Alloc)
	}
	out := PureResult{Text: pureText(r.Alloc, buffer.String())}
	buffer.Reset()
	return out
}

// SpanJSON walks one target's static (and optionally expanded) edges and
// returns the span JSON document.
func (r *Runtime) SpanJSON(target string, depth int, expand bool) PureResult {
	if r == nil || r.Program == nil {
		a := runtimeAllocator(r)
		return PureResult{Code: pureText(a, "PHASE_INVALID"), Message: pureText(a, "no compiled build source")}
	}
	var buffer bytes.Buffer
	d := r.Program.WriteSpan(&buffer, target, depth, expand)
	if r.Program.InspectionWaiting {
		buffer.Reset()
		return PureResult{HostNeeded: true}
	}
	if d.Code != "" {
		out := PureResult{Code: pureText(r.Alloc, d.Code), Message: pureText(r.Alloc, d.Message)}
		d.Free(r.Alloc)
		buffer.Reset()
		return out
	}
	text := pureText(r.Alloc, buffer.String())
	buffer.Reset()
	return PureResult{Text: text}
}

// ToolNames returns the declared build tool names as a JSON array. Path
// resolution belongs to the embedding host, which knows its own PATH.
func (r *Runtime) ToolNames() PureResult {
	if r == nil || r.Program == nil {
		a := runtimeAllocator(r)
		return PureResult{Code: pureText(a, "PHASE_INVALID"), Message: pureText(a, "no compiled build source")}
	}
	var buffer bytes.Buffer
	e := json.NewEncoder(&buffer)
	e.BeginArray()
	for i := range r.Program.Tools {
		e.Str(r.Program.Tools[i].Name)
	}
	e.EndArray()
	e.Flush()
	text := pureText(r.Alloc, buffer.String())
	buffer.Reset()
	return PureResult{Text: text}
}

// SetFile supplies one in-memory file for target materialization. It must be
// called before RequestTarget.
func (r *Runtime) SetFile(path string, data []byte) bool {
	if r == nil || r.Program != nil {
		return false
	}
	if r.Host == nil {
		r.Host = NewMemoryHost(r.Alloc)
	}
	r.Host.SetFile(path, data)
	return true
}

// SetDirectory sets the working directory the build runtime canonicalizes
// against. It must be called before Prepare, RequestTarget, or a plan request.
func (r *Runtime) SetDirectory(directory string) bool {
	if r == nil || r.Program != nil {
		return false
	}
	previous := r.Directory
	r.Directory = pureText(r.Alloc, directory)
	mem.FreeString(r.Alloc, previous)
	return true
}

// SetForwarding routes target host requests to the embedding host instead of
// the in-memory filesystem. It must be set before RequestTarget.
func (r *Runtime) SetForwarding(enabled bool) bool {
	if r == nil || r.Program != nil {
		return false
	}
	r.Forwarding = enabled
	return true
}

// SetEnvironment adds one NAME=value pair for target evaluation and fingerprinting.
func (r *Runtime) SetEnvironment(name string, value string) bool {
	if r == nil || r.Program != nil {
		return false
	}
	r.Environment = append(r.Environment, pureText(r.Alloc, name+"="+value))
	return true
}

// RequestTarget schedules one target through the portable build runtime and its
// in-memory host. Only one root, expression or target, is active at a time.
func (r *Runtime) RequestTarget(target string) PureResult {
	if r == nil || r.Node != nil || r.Program != nil {
		a := runtimeAllocator(r)
		return PureResult{Code: pureText(a, "PHASE_INVALID"), Message: pureText(a, "runtime already has an active root")}
	}
	if r.Host == nil {
		r.Host = NewMemoryHost(r.Alloc)
	}
	grants := []eval.Grant{{Capability: eval.Read}, {Capability: eval.Write}, {Capability: eval.Run}, {Capability: eval.Env}}
	options := program.Options{Host: r.Host, Directory: r.Directory, Jobs: 1, Environment: r.Environment, Grants: grants, ForwardRequests: r.Forwarding, ServiceRetainer: r.services, ServiceGeneration: r.serviceGeneration}
	if r.InspectionPolicy {
		options.Grants = r.InspectionGrants
	}
	compiled := r.compileBuild(options)
	if compiled.RegistrationPending {
		r.Host = nil
		compiled.Free(r.Alloc)
		return PureResult{HostNeeded: true}
	}
	r.freeDeclarationReads()
	if compiled.Program == nil {
		// Compile released the host on failure, so drop the borrowed pointer too.
		r.Host = nil
		out := r.buildCompileFailure(&compiled)
		compiled.Free(r.Alloc)
		return out
	}
	// The Program now owns the host and releases it during Program.Free.
	r.Host = nil
	r.Program = compiled.Program
	compiled.Free(r.Alloc)
	r.applyToolPaths()
	started := r.Program.Start(target)
	if started.Diagnostic.Code != "" {
		out := PureResult{Code: pureText(r.Alloc, started.Diagnostic.Code), Message: pureText(r.Alloc, started.Diagnostic.Message)}
		started.Diagnostic.Free(r.Alloc)
		return out
	}
	r.Handle = started.Handle
	return PureResult{}
}

// TargetResultKind reports the completed target's shape: 0 for none, 1 for a
// definition value, and 2 for a file artifact path. Callers use it to decide
// whether to print the value or read the artifact.
func (r *Runtime) TargetResultKind() uint32 {
	if r == nil || r.Program == nil || r.Handle == nil {
		return 0
	}
	if r.Handle.Definition && r.Handle.Node != nil && r.Handle.Node.Current {
		return 1
	}
	poll := r.Handle.Poll()
	if !poll.Done {
		return 0
	}
	result := poll.Result
	kind := uint32(0)
	if result.Diagnostic.Code == "" {
		if result.Path != "" {
			kind = 2
		} else if result.Value.Kind != core.Nil {
			kind = 1
		}
	}
	result.Free(r.Alloc)
	return kind
}

// NextEventJSON pops one queued target event and pins its schema-1 JSON line
// until the host copies or clears it, so a length query and the copy observe
// the same event. It reports false when no event is queued.
func (r *Runtime) NextEventJSON() bool {
	if r == nil || r.Program == nil {
		return false
	}
	r.EventJSONClear()
	next := r.Program.NextEvent()
	if !next.OK {
		return false
	}
	var buffer bytes.Buffer
	program.WriteJSONEventWithAllocator(r.Alloc, &buffer, next.Event)
	next.Event.Free(r.Alloc)
	r.EventJSON = slices.Clone([]byte(buffer.String()))
	buffer.Reset()
	return true
}

func (r *Runtime) EventJSONLength() int {
	if r == nil {
		return 0
	}
	return len(r.EventJSON)
}

func (r *Runtime) EventJSONCopy(dst []byte) bool {
	if r == nil || len(dst) < len(r.EventJSON) {
		return false
	}
	for i := range r.EventJSON {
		dst[i] = r.EventJSON[i]
	}
	r.EventJSONClear()
	return true
}

func (r *Runtime) EventJSONClear() {
	if r == nil || len(r.EventJSON) == 0 {
		return
	}
	mem.FreeSlice(nil, r.EventJSON)
	r.EventJSON = nil
}

// ProcessStarted, ProcessStream, and ProcessTerminal let the embedding host
// report a forwarded process's progress and completion.
func (r *Runtime) ProcessStarted(request host.Request) {
	if r != nil && r.Program != nil {
		r.Program.ProcessStarted(request)
	}
}

func (r *Runtime) ProcessExited(request host.Request) {
	if r != nil && r.Program != nil {
		r.Program.ProcessExited(request)
	}
}

func (r *Runtime) StreamItem(request host.Request, node int, raw []byte) int {
	if r.Program != nil {
		return r.Program.Eval.StreamItem(request.ID, node, raw)
	}
	if r.Eval != nil {
		return r.Eval.StreamItem(request.ID, node, raw)
	}
	return -eval.StreamPredicateFailure
}

func (r *Runtime) ProcessGraphSnapshot(request host.Request, value core.Value) bool {
	return r != nil && (r.Program == nil || r.Program.ProcessGraphSnapshot(request, value))
}

func (r *Runtime) ProcessStream(request host.Request, stderr bool, data []byte) {
	if r != nil && r.Program != nil {
		r.Program.ProcessStream(request, stderr, data)
	} else if r != nil && r.Eval != nil && !stderr {
		if _, overflow := r.Eval.CaptureCommandOutput(request.ID, data); overflow {
			payload := host.ServiceCancelPayload(r.Alloc, request.ID, 100)
			r.Eval.Requests.Submit(request.NodeID, request.Generation, request.Attempt, host.RequestProcessCancel, payload)
			payload.Free(r.Alloc)
		}
	}
}

func (r *Runtime) ProcessRetainLimit(request host.Request) int {
	if r != nil && r.Program != nil {
		return r.Program.ProcessRetainLimit(request)
	}
	return 64 * 1024
}

func (r *Runtime) ProcessTerminal(request host.Request, stdout []byte, stderr []byte, status int, signal int, outcome int, code string, message string) {
	if r != nil {
		r.retireFinalizationRequest(request.ID)
	}
	if r != nil && r.Program != nil {
		r.Program.ProcessTerminal(request, stdout, stderr, status, signal, outcome, code, message)
	}
}

func freeRuntimeState(a mem.Allocator, value any) { mem.Free(a, value.(*runtimeState)) }

func observeExpressionTool(state any, key core.ResourceKey) {
	r := state.(*Runtime)
	if key.Kind == core.ResourceTool {
		r.Engine.Add(key, resolveExpressionTool, r)
	}
}

// Standalone expressions resolve tools through the host using the same request
// as builds. Their dependencies live only for the duration of the expression.
func resolveExpressionTool(c *core.EngineContext, nodeID int64) core.ProducerResult {
	r := c.Context().(*Runtime)
	a := c.Allocator()
	completion := c.Completion()
	if completion.RequestID == 0 {
		payload := host.FilePayload(a, "resolve-tool", r.Engine.LookupID(nodeID).Key.Name)
		id := r.Eval.Requests.Submit(nodeID, c.Generation(), c.Attempt(), host.RequestReadFile, payload)
		payload.Free(a)
		c.Submit(id)
		return core.ProducerSubmitted
	}
	if completion.Diagnostic.Code != "" {
		completion.Value.Free(a)
		if completion.Diagnostic.Code != "TOOL_MISSING" {
			c.Fail(completion.Diagnostic)
			return core.ProducerFailed
		}
		completion.Diagnostic.Free(a)
		c.Publish(core.Value{})
		return core.ProducerCompleted
	}
	c.Publish(completion.Value)
	return core.ProducerCompleted
}

func runExpression(c *core.EngineContext, nodeID int64) core.ProducerResult {
	_ = nodeID
	state := c.Context().(*runtimeState)
	r := state.Runtime
	context := &eval.Context{
		Program: r.Eval, Engine: c, Scope: r.Eval.Scope, Run: c.Allocator(), Cwd: r.Directory,
		Grants: r.grants(), DirectHostRequests: true, DependencyObserver: observeExpressionTool, ResolverState: r,
	}
	result := r.Eval.EvaluateWith(r.Expr, context)
	if result.Waiting {
		eval.FreeEffects(c.Allocator(), context.Effects)
		result.Free(c.Allocator())
		if c.Submitted() {
			return core.ProducerSubmitted
		}
		return core.ProducerWaiting
	}
	if result.Diagnostic.Code != "" {
		eval.FreeEffects(c.Allocator(), context.Effects)
		c.Fail(result.Diagnostic)
		result.Diagnostic = diagnostic.Diagnostic{}
		result.Free(c.Allocator())
		return core.ProducerFailed
	}
	for i := range context.Effects {
		r.Effects = append(r.Effects, context.Effects[i])
	}
	mem.FreeSlice(nil, context.Effects)
	context.Effects = nil
	c.Publish(result.Value)
	result.Value = core.Value{}
	result.Free(c.Allocator())
	return core.ProducerCompleted
}

func (r *Runtime) grants() []eval.Grant {
	if r.InspectionPolicy {
		return r.InspectionGrants
	}
	return []eval.Grant{{Capability: eval.Read}, {Capability: eval.Write}, {Capability: eval.Run}, {Capability: eval.Env}}
}

// ExpressionEffectKind returns the next standalone expression effect: 1 out,
// 2 err, or 0 when the completed expression has none left.
func (r *Runtime) ExpressionEffectKind() uint32 {
	if r != nil {
		for r.EffectIndex < len(r.Effects) && r.Effects[r.EffectIndex].Kind == eval.EffectProcessWrite {
			r.Effects[r.EffectIndex].Free(r.Alloc)
			r.EffectIndex++
		}
	}
	if r == nil || r.EffectIndex >= len(r.Effects) {
		return 0
	}
	kind := r.Effects[r.EffectIndex].Kind
	if kind == eval.EffectOut {
		return 1
	}
	if kind == eval.EffectErr {
		return 2
	}
	return 0
}

func (r *Runtime) ExpressionEffectLength() int {
	if r == nil || r.EffectIndex >= len(r.Effects) {
		return 0
	}
	return len(r.Effects[r.EffectIndex].Data)
}

// CopyExpressionEffect copies and releases the next expression effect.
func (r *Runtime) CopyExpressionEffect(dst []byte) bool {
	if r == nil || r.EffectIndex >= len(r.Effects) || len(dst) < len(r.Effects[r.EffectIndex].Data) {
		return false
	}
	effect := &r.Effects[r.EffectIndex]
	copy(dst, effect.Data)
	effect.Free(r.Alloc)
	r.EffectIndex++
	return true
}

// PrepareWorkJSON is an opt-in CLI dispatch boundary, separate from public
// lifecycle events and from read-only presentation queries.
func (r *Runtime) PrepareWorkJSON() PureResult {
	if r == nil || r.Program == nil || r.Program.InspectionWaiting {
		return PureResult{}
	}
	w := r.Program.PrepareWork()
	if w.Target == "" {
		return PureResult{}
	}
	var buffer = bytes.Buffer{}
	e := json.NewEncoder(&buffer)
	e.BeginObject()
	e.Str("type")
	e.Str("work-started")
	e.Str("node")
	e.Int(w.Node)
	e.Str("generation")
	e.Int(w.Generation)
	e.Str("attempt")
	e.Int(w.Attempt)
	e.Str("target")
	e.Str(w.Target)
	e.EndObject()
	e.Flush()
	result := PureResult{Text: pureText(r.Alloc, buffer.String())}
	buffer.Reset()
	return result
}

// Step advances at most one engine action and transfers one host request to
// its caller. A nil request means that no host work is currently required.
func (r *Runtime) Step() host.NextResult {
	if r == nil {
		return host.NextResult{}
	}
	if r.Program != nil {
		if r.declarationRequests.id != 0 {
			next := r.Eval.Requests.Next()
			r.trackFinalizationRequest(next)
			return next
		}
		r.configureFinalization()
		if r.Finalizing {
			r.Program.Eval.AdvanceFinalization()
		}
		if r.Handle != nil || r.Finalizing {
			r.Program.Tick(0)
		}
		if r.Watching {
			for i := 0; i <= len(r.WatchHandles); i++ {
				r.Program.ObserveDefinition(r.watchHandle(i))
			}
		}
		if outbound := r.Program.NextOutbound(); outbound.OK {
			r.trackFinalizationRequest(outbound)
			return outbound
		}
		return host.NextResult{}
	}
	if r.Engine == nil {
		return host.NextResult{}
	}
	r.configureFinalization()
	r.Eval.PollFinalizers()
	if r.Finalizing {
		r.Eval.AdvanceFinalization()
	}
	r.Engine.Step()
	for r.FinalizationEnabled {
		cancel := r.Engine.NextCancellation()
		if cancel.RequestID == 0 {
			break
		}
		payload := host.ServiceCancelPayload(r.Alloc, cancel.RequestID, 0)
		r.Eval.Requests.Submit(cancel.NodeID, cancel.Generation, cancel.Attempt, host.RequestProcessCancel, payload)
		payload.Free(r.Alloc)
	}
	next := r.Eval.Requests.Next()
	r.trackFinalizationRequest(next)
	return next
}

// Complete transfers host completion data to the engine. Stale generations and
// attempts are accepted and discarded by Engine.Step according to core rules.
func (r *Runtime) Complete(request host.Request, value core.Value, diagnostic diagnostic.Diagnostic) {
	if r == nil {
		value.Free(mem.System)
		diagnostic.Free(mem.System)
		return
	}
	if r.completeDeclarationRead(request, value, diagnostic) {
		return
	}
	r.retireFinalizationRequest(request.ID)
	if r.Program != nil {
		r.Program.Complete(request, value, diagnostic)
		return
	}
	if r.Eval != nil {
		r.Eval.ReleaseCommandOutput(request.ID)
	}
	if r.Engine == nil {
		value.Free(r.Alloc)
		diagnostic.Free(r.Alloc)
		return
	}
	r.Engine.Complete(core.Completion{NodeID: request.NodeID, Generation: request.Generation, Attempt: request.Attempt, RequestID: request.ID, Value: value, HasValue: diagnostic.Code == "", Diagnostic: diagnostic})
}

// Cancel releases the expression root's request interest. The engine records
// any outstanding host request as cancelled and ignores a later completion.
func (r *Runtime) Cancel() bool {
	if r != nil && r.Program != nil && r.Handle != nil {
		for i := range r.WatchHandles {
			r.Program.Engine.Cancel(r.WatchHandles[i].Node)
			r.WatchHandles[i].Cancel()
		}
		r.Program.Engine.Cancel(r.Handle.Node)
		r.Handle.Cancel()
		r.Program.Eval.CancelProcesses()
		return true
	}
	if r == nil || r.Engine == nil || r.Node == nil {
		return false
	}
	r.Engine.Cancel(r.Node)
	if r.Eval != nil {
		r.Eval.CancelProcesses()
	}
	return true
}

func (r *Runtime) Result() RuntimeResult {
	if r != nil && r.Finalizing {
		p := r.finalizationProgram()
		if p != nil && !p.AdvanceFinalization() {
			return RuntimeResult{}
		}
		result := r.result()
		if p != nil {
			d := p.FinalizationDiagnostic(r.Alloc)
			if result.Diagnostic.Code == "" {
				result.Diagnostic = d
			} else if d.Code != "" {
				result.Diagnostic.Notes = append(result.Diagnostic.Notes, pureText(r.Alloc, "deferred cleanup failed: "+d.Code+": "+d.Message))
				d.Free(r.Alloc)
			}
		}
		return result
	}
	return r.result()
}

func (r *Runtime) result() RuntimeResult {
	if r == nil {
		return RuntimeResult{}
	}
	if r.Watching {
		return RuntimeResult{}
	}
	if r.Program != nil {
		if r.Handle == nil {
			return RuntimeResult{}
		}
		// Definition targets publish a current value without reaching a terminal
		// node state; this mirrors the native CLI's expression loop.
		if r.Session != nil {
			r.Session.Observe(r.Handle)
		}
		if r.Handle.Definition && r.Handle.Node != nil && r.Handle.Node.Current {
			if r.Session == nil {
				r.Program.ObserveDefinition(r.Handle)
			}
			return RuntimeResult{Value: r.Handle.Node.Latest.Clone(r.Alloc), Done: true}
		}
		poll := r.Handle.Poll()
		if !poll.Done {
			return RuntimeResult{}
		}
		result := poll.Result
		if result.Exit.Requested {
			out := RuntimeResult{Exit: result.Exit, Diagnostic: result.Diagnostic.Clone(r.Alloc), Done: true}
			result.Free(r.Alloc)
			return out
		}
		if result.Diagnostic.Code != "" {
			d := result.Diagnostic.Clone(r.Alloc)
			result.Free(r.Alloc)
			return RuntimeResult{Diagnostic: d, Done: true}
		}
		if result.Path != "" {
			value := core.NewString(r.Alloc, result.Path)
			result.Free(r.Alloc)
			return RuntimeResult{Value: value, Done: true}
		}
		value := result.Value.Clone(r.Alloc)
		result.Free(r.Alloc)
		return RuntimeResult{Value: value, Done: true}
	}
	if r.Node == nil {
		return RuntimeResult{}
	}
	if r.Node.State == core.NodeComplete {
		return RuntimeResult{Value: r.Node.Latest.Clone(r.Alloc), Done: true}
	}
	if r.Node.State == core.NodeFailed || r.Node.State == core.NodeCancelled {
		return RuntimeResult{Diagnostic: r.Node.Diagnostic.Clone(r.Alloc), Done: true}
	}
	return RuntimeResult{}
}

func (r *Runtime) Free() {
	if r == nil {
		return
	}
	r.freeDeclarationReads()
	r.saveDeclarationSnapshots(nil)
	mem.FreeSlice(nil, r.FinalizationRequests)
	r.freeWatchHandles()
	if r.Handle != nil {
		r.Handle.Free()
		r.Handle = nil
	}
	if r.Session != nil {
		r.Session.Free()
		r.Session, r.Program = nil, nil
	} else if r.Program != nil {
		r.Program.Free()
		r.Program = nil
	}
	if r.Host != nil {
		r.Host.Free()
		r.Host = nil
	}
	if len(r.EventJSON) != 0 {
		mem.FreeSlice(nil, r.EventJSON)
		r.EventJSON = nil
	}
	eval.FreeEffects(r.Alloc, r.Effects)
	for i := range r.Environment {
		mem.FreeString(r.Alloc, r.Environment[i])
	}
	mem.FreeSlice(nil, r.Environment)
	r.InspectionGrant("", "")
	for i := range r.ToolPaths {
		mem.FreeString(r.Alloc, r.ToolPaths[i].Name)
		mem.FreeString(r.Alloc, r.ToolPaths[i].Path)
	}
	mem.FreeSlice(nil, r.ToolPaths)
	if r.ExprParsed != nil {
		r.ExprParsed.Free()
	}
	if r.expressionProgram != nil {
		r.expressionProgram.Free()
	} else {
		r.Eval.Free()
		r.Engine.Free()
	}
	if r.services != nil {
		r.services.Free()
		r.services = nil
	}
	r.Registry.Free()
	r.Parsed.Free()
	r.freeBuildSources()
	mem.FreeString(r.Alloc, r.Directory)
	if r.Arena != nil {
		arena, owned := r.Arena, r.OwnArena
		arena.Reset()
		if owned {
			mem.Free(mem.System, arena)
		}
		return
	}
	a := r.Alloc
	*r = Runtime{}
	mem.Free(a, r)
}
