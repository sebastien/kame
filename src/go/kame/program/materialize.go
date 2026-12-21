package program

import (
	"kame/core"
	"kame/diagnostic"
	"kame/host"
	"kame/internal/mem"
	"kame/lang/rule"
	"kame/lang/template"
	"slices"
	"strconv"
	"strings"
)

type Result struct {
	Exit       diagnostic.Termination
	Path       string
	Value      core.Value
	Fresh      bool
	Diagnostic diagnostic.Diagnostic
}

func (r *Result) Free(a mem.Allocator) {
	mem.FreeString(a, r.Path)
	r.Value.Free(a)
	r.Diagnostic.Free(a)
	*r = Result{}
}

type instanceState struct {
	Program  *Program
	Index    int
	Artifact string
}
type instanceResult struct {
	Node       *core.Node
	Plan       Plan
	Diagnostic diagnostic.Diagnostic
}
type externalFileState struct {
	Program *Program
	Name    string
	Tool    bool
}
type externalValueState struct {
	Program *Program
	Name    string
	Kind    core.ResourceKind
}

func freeInstanceState(a mem.Allocator, value any) {
	state := value.(*instanceState)
	mem.FreeString(a, state.Artifact)
	mem.Free(a, state)
}
func freeExternalFileState(a mem.Allocator, value any) {
	state := value.(*externalFileState)
	mem.FreeString(a, state.Name)
	mem.Free(a, state)
}
func freeExternalValueState(a mem.Allocator, value any) {
	state := value.(*externalValueState)
	mem.FreeString(a, state.Name)
	mem.Free(a, state)
}

func produceExternalFile(c *core.EngineContext, nodeID int64) core.ProducerResult {
	_ = nodeID
	state := c.Context().(*externalFileState)
	if state.Program.Forwarding {
		completion := c.Completion()
		if completion.RequestID == 0 {
			op := host.OpFileContent
			if state.Tool {
				op = host.OpToolContent
			}
			payload := host.FilePayload(c.Allocator(), op, state.Name)
			id := state.Program.Eval.Requests.Submit(c.NodeID(), c.Generation(), c.Attempt(), host.RequestReadFile, payload)
			payload.Free(c.Allocator())
			c.Submit(id)
			return core.ProducerSubmitted
		}
		if completion.Diagnostic.Code != "" {
			completion.Value.Free(c.Allocator())
			c.Fail(completion.Diagnostic)
			return core.ProducerFailed
		}
		return publishExternalContent(c, state, completion)
	}
	completion := state.Program.fileCompletion(host.Request{}, host.OpFileContent, state.Name)
	if completion.Diagnostic.Code != "" {
		completion.Value.Free(c.Allocator())
		c.Fail(completion.Diagnostic)
		return core.ProducerFailed
	}
	return publishExternalContent(c, state, completion)
}

func publishExternalContent(c *core.EngineContext, state *externalFileState, completion core.Completion) core.ProducerResult {
	if !completion.HasValue || (completion.Value.Kind != core.Nil && completion.Value.Kind != core.Bytes && completion.Value.Kind != core.Bool && contentObservation(completion.Value).Mode != core.SignatureContent) {
		completion.Value.Free(c.Allocator())
		c.Fail(failure(c.Allocator(), "HOST_FAIL", "invalid file content observation"))
		return core.ProducerFailed
	}
	signature := core.Signature{}
	value := core.Value{Kind: core.Nil}
	if completion.Value.Kind == core.Nil {
		signature.Mode = core.SignatureMissing
	} else {
		value = core.NewString(c.Allocator(), state.Name)
		signature = contentObservation(completion.Value)
	}
	completion.Value.Free(c.Allocator())
	c.PublishSigned(value, signature)
	return core.ProducerCompleted
}
func produceExternalValue(c *core.EngineContext, nodeID int64) core.ProducerResult {
	_ = nodeID
	state := c.Context().(*externalValueState)
	if state.Kind == core.ResourceEnvironment {
		value, ok := state.Program.configuredEnvironment(state.Name)
		if ok {
			c.Publish(core.NewString(c.Allocator(), value))
		} else {
			c.Publish(core.Value{Kind: core.Nil})
		}
	} else if state.Kind == core.ResourceGlob {
		if state.Program.Forwarding {
			completion := c.Completion()
			if completion.RequestID == 0 {
				payload := host.FilePayload(c.Allocator(), host.OpWildcard, state.Name)
				id := state.Program.Eval.Requests.Submit(c.NodeID(), c.Generation(), c.Attempt(), host.RequestReadFile, payload)
				payload.Free(c.Allocator())
				c.Submit(id)
				return core.ProducerSubmitted
			}
			if completion.Diagnostic.Code != "" {
				completion.Value.Free(c.Allocator())
				c.Fail(completion.Diagnostic)
				return core.ProducerFailed
			}
			valid := completion.HasValue && completion.Value.Kind == core.List
			for i := range completion.Value.List {
				if completion.Value.List[i].Kind != core.String {
					valid = false
				}
			}
			if !valid {
				completion.Value.Free(c.Allocator())
				c.Fail(failure(c.Allocator(), "HOST_FAIL", "invalid wildcard observation"))
				return core.ProducerFailed
			}
			value, d := host.FilterDiscovery(c.Allocator(), state.Name, completion.Value)
			if d.Code != "" {
				c.Fail(d)
				return core.ProducerFailed
			}
			c.Publish(value)
			return core.ProducerCompleted
		}
		result := state.Program.wildcard(state.Name)
		if result.Diagnostic.Code != "" {
			c.Fail(result.Diagnostic)
			return core.ProducerFailed
		}
		c.Publish(result.Value)
	} else {
		c.Fail(failure(state.Program.Alloc, "HOST_FAIL", "invalid external resource"))
		return core.ProducerFailed
	}
	return core.ProducerCompleted
}

func (p *Program) Materialize(target string) Result {
	started := p.Start(target)
	handle, d := started.Handle, started.Diagnostic
	if d.Code != "" {
		if d.Code == "TGT_NO_RULE" && isPathTarget(target) {
			name := p.canonicalTarget(target, true)
			result := p.Host.Stat(name)
			mem.FreeString(p.Alloc, name)
			if result.Exists {
				d.Free(p.Alloc)
				return Result{Path: cloneText(p.Alloc, target), Fresh: true}
			}
		}
		return Result{Diagnostic: d}
	}
	defer handle.Free()
	for {
		p.Tick(10)
		result := handle.Poll()
		if result.Done {
			return result.Result
		}
	}
}

func (p *Program) Start(target string) HandleStart {
	return p.startEntry(target, false)
}

func (p *Program) startEntry(target string, sharedEpoch bool) HandleStart {
	if !sharedEpoch {
		p.clearChangedProductionInputs()
	}
	resolved := p.producerFor(target)
	node, plan, d := resolved.Node, resolved.Plan, resolved.Diagnostic
	if d.Code != "" {
		p.commandTargetTip(&d, target)
		return HandleStart{Diagnostic: d}
	}
	definition := node == nil
	if definition {
		node = p.Eval.Definition(target)
		if node == nil {
			plan.Free(p.Alloc)
			d = failure(p.Alloc, "TGT_NO_RULE", "no rule for target: "+target)
			p.commandTargetTip(&d, target)
			return HandleStart{Diagnostic: d}
		}
		if node.State == core.NodeCancelled || node.State == core.NodeFailed {
			p.Engine.Invalidate(node)
		}
	}
	plan.Free(p.Alloc)
	index := p.instanceIndex(node)
	if index >= 0 && node.Interest == 0 && !sharedEpoch {
		// A new root validates resources through their producers on both hosts.
		// Retained watch roots are invalidated by their resource notifications.
		nodes := p.Engine.TrackedNodes()
		for i := range nodes {
			resource := nodes[i]
			if resource.Interest == 0 && resource.Current && (resource.Key.Kind == core.ResourceFile || resource.Key.Kind == core.ResourceGlob || resource.Key.Kind == core.ResourceTool) {
				p.Engine.Invalidate(resource)
			}
		}
		mem.FreeSlice(nil, nodes)
	}
	if index >= 0 {
		if !p.claimEnvironment(index, p.Options.Environment) {
			return HandleStart{Diagnostic: p.environmentFailure(index, "active target has a different recipe environment")}
		}
		if !sharedEpoch {
			p.epoch++
		}
		p.Instances[index].runEpoch = p.epoch
		p.invalidateStaleBareTasks(index, p.epoch)
	}
	if index >= 0 && taskTerminal(node.State) && (!sharedEpoch || p.Instances[index].satisfiedEpoch != p.epoch) {
		entry := &p.Instances[index]
		if entry.Rule.Kind == rule.FileRule && node.State == core.NodeComplete {
			p.Engine.Invalidate(node)
		} else if entry.Rule.Kind == rule.TaskRule || entry.Rule.Kind == rule.CachedTaskRule {
			p.Engine.Invalidate(node)
		}
	}
	handle := mem.Alloc[Handle](p.Alloc)
	handle.Program, handle.Root, handle.Node, handle.Target, handle.Definition = p, p.Engine.RequestRoot(node), node, cloneText(p.Alloc, target), definition
	return HandleStart{Handle: handle}
}

// invalidateStaleBareTasks reruns stale terminal bare tasks once for this root epoch.
// It walks instance indexes and stored plan inputs only. Calling instanceFor here
// would allocate and transfer Plans during the walk.
func (p *Program) invalidateStaleBareTasks(root int, epoch int64) {
	closure := p.taskClosure(root)
	for i := len(closure) - 1; i >= 0; i-- {
		p.claimStaleTask(p.Instances[closure[i]].Node, epoch)
	}
	mem.FreeSlice(nil, closure)
}

func taskTerminal(state core.NodeState) bool {
	return state == core.NodeComplete || state == core.NodeFailed || state == core.NodeCancelled
}

// claimStaleTask invalidates a terminal task or always file rule whose last claim
// is older than epoch.
// The stamp is set before Invalidate so a later parent in this epoch, or a resumed
// producer, does not invalidate the same generation again.
func (p *Program) claimStaleTask(node *core.Node, epoch int64) {
	if node == nil || epoch == 0 {
		return
	}
	index := p.instanceIndex(node)
	if index < 0 || p.Instances[index].Rule == nil {
		return
	}
	kind := p.Instances[index].Rule.Kind
	state := p.Instances[index].Node.State
	if !taskTerminal(state) || p.Instances[index].Node.Interest > 0 || p.Instances[index].satisfiedEpoch >= epoch {
		return
	}
	if kind == rule.CachedTaskRule {
		if state == core.NodeComplete && !p.cacheBlockedByBareTask(&p.Instances[index]) {
			return
		}
	} else if kind != rule.TaskRule && !(kind == rule.FileRule && (p.Instances[index].Rule.Always || !p.fileHasMaterialInputs(&p.Instances[index]))) {
		return
	}
	p.Instances[index].satisfiedEpoch = epoch
	p.Instances[index].runEpoch = epoch
	p.Engine.Invalidate(p.Instances[index].Node)
}

func (p *Program) taskClosure(root int) []int {
	var seen []int
	seen = append(seen, root)
	i := 0
	for i < len(seen) {
		p.appendTaskClosure(seen[i], &seen)
		i++
	}
	return seen
}

func (p *Program) appendTaskClosure(index int, seen *[]int) {
	if index < 0 || index >= len(p.Instances) {
		return
	}
	inputs := p.Instances[index].Plan.Inputs
	if p.Instances[index].Plan.Resolved {
		inputs = p.Instances[index].Plan.ResolvedInputs
	}
	for n := range inputs {
		dep := p.instanceByTarget(inputs[n])
		if dep >= 0 && !slices.Contains(*seen, dep) {
			*seen = append(*seen, dep)
		}
	}
	node := p.Instances[index].Node
	if node == nil {
		return
	}
	for n := range node.Dynamic {
		dep := p.instanceIndex(node.Dynamic[n])
		if dep >= 0 && !slices.Contains(*seen, dep) {
			*seen = append(*seen, dep)
		}
	}
	for n := range node.Static {
		dep := p.instanceIndex(node.Static[n])
		if dep >= 0 && !slices.Contains(*seen, dep) {
			*seen = append(*seen, dep)
		}
	}
}

func (p *Program) instanceByTarget(name string) int {
	for i := range p.Instances {
		if !p.Instances[i].Inspection && p.Instances[i].Plan.Target == name {
			return i
		}
	}
	return -1
}

func (p *Program) Tick(wait int) {
	// Read-only authority survives embedding-host yields, including work resumed
	// by a generic step call rather than by the inspection query itself.
	for i := range p.Instances {
		if p.Instances[i].Inspection && p.Instances[i].inspectionRoot != nil {
			p.tickInspection(wait)
			return
		}
	}
	p.tick(wait)
}

func (p *Program) readyForTick(wait int) []*core.Node {
	p.closeAbandonedRecordReaders()
	p.serviceRecordRequests()
	p.Eval.PollFinalizers()
	p.tickServiceReadiness()
	p.releaseJobSlots()
	// Pending host requests are local work too: synchronous reads must be
	// serviced before sleeping for events from asynchronous processes.
	if p.Engine.HasWork() || p.Eval.Requests.HasRequests() {
		wait = 0
	}
	if len(p.RecordRequests) != 0 && (wait < 0 || wait > 1) {
		wait = 1
	}
	p.pump(wait)
	p.tickServiceReadiness()
	p.tickServiceRestartTimers()
	p.drainRequests()
	p.serviceRecordRequests()
	p.Engine.DrainCompletions()
	p.releaseJobSlots()
	jobs := p.Options.Jobs
	if jobs <= 0 {
		jobs = 1
	}
	return p.Engine.Ready(jobs)
}

type WorkObservation struct {
	Node       int64
	Generation int64
	Attempt    int64
	Target     string
}

// PrepareWork establishes the next dispatch boundary without running that
// evaluator. Repeated calls before Tick return the same borrowed observation.
// Hosts that do not request this boundary retain the ordinary batched tick.
func (p *Program) PrepareWork() WorkObservation {
	if !p.workPrepared {
		p.workReady = p.readyForTick(0)
		p.workIndex = 0
		p.workPrepared = true
	}
	if p.workIndex >= len(p.workReady) {
		return WorkObservation{}
	}
	node := p.workReady[p.workIndex]
	if !p.Engine.CanDispatch(node) {
		return WorkObservation{}
	}
	index := p.instanceIndex(node)
	if index < 0 || p.Instances[index].Inspection {
		return WorkObservation{}
	}
	return WorkObservation{Node: node.ID, Generation: node.Generation, Attempt: node.Attempt, Target: p.Instances[index].Plan.Target}
}

func (p *Program) tick(wait int) {
	defer p.CollectProcesses()
	if p.workPrepared && !p.workDispatching {
		if p.workIndex < len(p.workReady) {
			node := p.workReady[p.workIndex]
			p.workIndex++
			p.workDispatching = true
			p.dispatchWork(node)
			p.workDispatching = false
		}
		if p.workIndex >= len(p.workReady) {
			mem.FreeSlice(nil, p.workReady)
			p.workReady = nil
			p.workPrepared = false
			p.workIndex = 0
		}
		p.observeInstances()
		p.advanceProductionValidation()
		return
	}
	ready := p.readyForTick(wait)
	for i := range ready {
		p.dispatchWork(ready[i])
	}
	mem.FreeSlice(nil, ready)
	p.observeInstances()
	p.advanceProductionValidation()
}

func (p *Program) dispatchWork(node *core.Node) {
	if !p.Engine.CanDispatch(node) {
		p.Engine.Dispatch(node) // Release the stale claim without observing work.
		return
	}
	target := ""
	if p.ObserveWork != nil {
		index := p.instanceIndex(node)
		if index >= 0 && !p.Instances[index].Inspection {
			target = p.Instances[index].Plan.Target
			p.ObserveWork(node, target, true)
		}
	}
	p.takeJobSlot(node)
	p.Engine.Dispatch(node)
	p.releaseJobSlots()
	if p.ObserveWork != nil && target != "" {
		p.ObserveWork(node, target, false)
	}
}

func (h *Handle) Cancel() {
	if h == nil || h.Program == nil || h.Root == nil {
		return
	}
	h.Program.Engine.Release(h.Root)
	h.Root = nil
	h.Program.drainCancellations()
}

func (h *Handle) Poll() HandleResult { return h.poll(true) }

// PollReady returns when a service root has published readiness while keeping
// the root retained. The caller owns the handle until Free or Cancel releases
// the service. For non-service targets it behaves like PollRetained.
func (h *Handle) PollReady() HandleResult {
	if h != nil && h.Program != nil && h.Node != nil {
		index := h.Program.instanceIndex(h.Node)
		if index >= 0 && h.Program.Instances[index].Rule.Kind == rule.ServiceRule && h.Program.Instances[index].ServiceReady {
			if h.Node.State != core.NodeFailed && h.Node.State != core.NodeCancelled {
				return HandleResult{Done: true, Result: Result{Value: h.Node.Latest.Clone(h.Program.Alloc)}}
			}
		}
	}
	return h.poll(false)
}

// PollRetained observes completion without dropping root interest. Watchers and
// reactive hosts retain the root across subsequent invalidations.
func (h *Handle) PollRetained() HandleResult { return h.poll(false) }

func (h *Handle) poll(release bool) HandleResult {
	if h == nil || h.Program == nil || h.Node == nil {
		return HandleResult{Done: true, Result: Result{Diagnostic: failure(mem.System, "TGT_NO_RULE", "invalid handle")}}
	}
	if h.Node.ValidationPending {
		return HandleResult{}
	}
	if h.Definition && h.Node.Current && h.Node.State != core.NodeFailed && h.Node.State != core.NodeCancelled {
		value := h.Node.Latest.Clone(h.Program.Alloc)
		if release && h.Root != nil {
			h.retainSessionStatement()
			h.Program.Engine.Release(h.Root)
			h.Root = nil
			h.Program.drainCancellations()
		}
		return HandleResult{Done: true, Result: Result{Value: value}}
	}
	if h.Node.State != core.NodeComplete && h.Node.State != core.NodeFailed && h.Node.State != core.NodeCancelled {
		return HandleResult{}
	}
	if !h.Definition && h.Node.State == core.NodeComplete && h.Program.productionDirty {
		return HandleResult{}
	}
	if release && h.Root != nil {
		h.retainSessionStatement()
		h.Program.Engine.Release(h.Root)
		h.Root = nil
		h.Program.drainCancellations()
	}
	if h.Node.State != core.NodeComplete {
		if h.Node.Diagnostic.Exit.Requested {
			d := h.Node.Diagnostic.Clone(h.Program.Alloc)
			exit := d.Exit
			if d.ExitOnly() {
				d.Free(h.Program.Alloc)
				return HandleResult{Done: true, Result: Result{Exit: exit}}
			}
			return HandleResult{Done: true, Result: Result{Exit: exit, Diagnostic: d}}
		}
		return HandleResult{Done: true, Result: Result{Diagnostic: h.Node.Diagnostic.Clone(h.Program.Alloc)}}
	}
	if h.Definition {
		return HandleResult{Done: true, Result: Result{Value: h.Node.Latest.Clone(h.Program.Alloc)}}
	}
	result := Result{Fresh: h.Program.Instances[h.Program.instanceIndex(h.Node)].Plan.Freshness == Fresh}
	if h.Program.Instances[h.Program.instanceIndex(h.Node)].Rule.Kind == rule.FileRule {
		result.Path = cloneText(h.Program.Alloc, h.Target)
	}
	return HandleResult{Done: true, Result: result}
}

// instanceKey identifies a rule instance: its rule, captures and arguments.
type instanceKey struct {
	rule     *rule.Rule
	bindings string
}

func newInstanceKey(r *rule.Rule, captures []template.CaptureValue, arguments []ArgumentValue) instanceKey {
	var b strings.Builder
	field := func(text string) {
		b.WriteString(strconv.Itoa(len(text)))
		b.WriteByte(':')
		b.WriteString(text)
	}
	for i := range captures {
		field(captures[i].Name)
		field(captures[i].Text)
	}
	b.WriteByte('|')
	for i := range arguments {
		field(arguments[i].Name)
		field(arguments[i].Value)
	}
	return instanceKey{rule: r, bindings: b.String()}
}

// indexInstances extends the instance indexes to instances appended since
// the last call. Instances are append-only and their rule, captures,
// arguments and node never change; scanning them for every lookup made a
// rule with N computed inputs quadratic.
func (p *Program) indexInstances() {
	if p.instanceNodes == nil {
		p.instanceNodes, p.instanceKeys, p.nodeInstances = map[*core.Node]int{}, map[instanceKey]int{}, map[*core.Node][]int{}
	}
	for ; p.indexedInstances < len(p.Instances); p.indexedInstances++ {
		i := p.indexedInstances
		entry := &p.Instances[i]
		p.indexInstanceNode(entry.Node, i)
		p.nodeInstances[entry.Node] = append(p.nodeInstances[entry.Node], i)
		if entry.Rule != nil && entry.Rule.Kind == rule.ServiceRule {
			p.serviceInstances = append(p.serviceInstances, i)
		}
		for _, artifact := range entry.Artifacts {
			p.indexInstanceNode(artifact, i)
		}
		if !entry.Inspection {
			key := newInstanceKey(entry.Rule, entry.Captures, entry.Plan.Arguments)
			if _, ok := p.instanceKeys[key]; !ok {
				p.instanceKeys[key] = i
			}
		}
	}
}

// indexInstanceNode keeps the first instance of a node, as a scan would find.
func (p *Program) indexInstanceNode(node *core.Node, index int) {
	if existing, ok := p.instanceNodes[node]; !ok || index < existing {
		p.instanceNodes[node] = index
	}
}

func (p *Program) instanceIndex(node *core.Node) int {
	p.indexInstances()
	if index, ok := p.instanceNodes[node]; ok {
		return index
	}
	return -1
}
func isPathTarget(target string) bool { return isPath(target) || hasSlash(target) }

func (p *Program) instanceFor(target string) instanceResult {
	resolved := p.producerFor(target)
	index := p.instanceIndex(resolved.Node)
	if index < 0 || len(p.Instances[index].Plan.Outputs) < 2 {
		return resolved
	}
	name := p.canonicalTarget(target, true)
	key := core.ResourceKey{Kind: core.ResourceFile, Name: name}
	node := p.Engine.Lookup(key)
	if node == nil {
		state := mem.Alloc[instanceState](p.Alloc)
		state.Program, state.Index = p, index
		state.Artifact = cloneText(p.Alloc, name)
		node = p.Engine.AddOwned(key, produceArtifact, state, freeInstanceState)
		p.Instances[index].Artifacts = append(p.Instances[index].Artifacts, node)
		if index < p.indexedInstances {
			p.indexInstanceNode(node, index)
		}
	}
	mem.FreeString(p.Alloc, name)
	resolved.Node = node
	return resolved
}

// A group executes and validates once, but every declared artifact publishes its
// own content identity. Both explicit prerequisites and discovered reads use it.
func produceArtifact(c *core.EngineContext, nodeID int64) core.ProducerResult {
	_ = nodeID
	state := c.Context().(*instanceState)
	p := state.Program
	producer := p.Instances[state.Index].Node
	if !c.Dependency(producer.Key) {
		return core.ProducerWaiting
	}
	entry := &p.Instances[state.Index]
	for i := range entry.AcceptedRecord.Outputs {
		output := entry.AcceptedRecord.Outputs[i]
		if output.Key.Name == state.Artifact {
			c.PublishSigned(core.NewString(c.Allocator(), output.Key.Name), output.Signature)
			return core.ProducerCompleted
		}
	}
	// Planning/dry-run can complete without materialized output observations.
	c.Publish(core.Value{Kind: core.Nil})
	return core.ProducerCompleted
}

func (p *Program) producerFor(target string) instanceResult {
	planned := p.Plan(target)
	plan, d := planned.Plan, planned.Diagnostic
	if d.Code != "" {
		return instanceResult{Diagnostic: d}
	}
	if plan.Rule == nil {
		return instanceResult{Plan: plan}
	}
	p.indexInstances()
	if i, ok := p.instanceKeys[newInstanceKey(plan.Rule, plan.Captures, plan.Arguments)]; ok {
		return instanceResult{Node: p.Instances[i].Node, Plan: plan}
	}
	state := mem.Alloc[instanceState](p.Alloc)
	state.Program, state.Index = p, len(p.Instances)
	key := plan.Key
	if len(plan.Outputs) > 1 {
		name := p.canonicalTarget(plan.Outputs[0], true)
		key = core.NewResourceKey(p.Alloc, core.ResourceTarget, "\x00file-group:"+name)
		mem.FreeString(p.Alloc, name)
	}
	node := p.Engine.AddOwned(key, produce, state, freeInstanceState)
	if len(plan.Outputs) > 1 {
		key.Free(p.Alloc)
	}
	if node == nil {
		plan.Free(p.Alloc)
		return instanceResult{Diagnostic: failure(p.Alloc, "TGT_AMBIG", "duplicate rule instance")}
	}
	// A module-authored constructor is already linked in its own lexical
	// scope. Entry-file imports do not participate in its recipe.
	if p.declarationSourceName(plan.Rule.SourceOrigin) == "" {
		p.Eval.AttachImports(node)
	}
	p.Instances = append(p.Instances, instance{Rule: plan.Rule, Captures: cloneCaptures(p.Alloc, plan.Captures), Node: node, Plan: plan})
	node.DisableReuse = plan.Rule.Always || plan.Rule.Kind == rule.TaskRule || p.Options.Force
	return instanceResult{Node: node}
}

func sameCaptures(left, right []template.CaptureValue) bool {
	if len(left) != len(right) {
		return false
	}
	for i := range left {
		if left[i].Name != right[i].Name || left[i].Text != right[i].Text {
			return false
		}
	}
	return true
}

func sameArguments(left, right []ArgumentValue) bool {
	if len(left) != len(right) {
		return false
	}
	for i := range left {
		if left[i].Name != right[i].Name || left[i].Value != right[i].Value {
			return false
		}
	}
	return true
}
