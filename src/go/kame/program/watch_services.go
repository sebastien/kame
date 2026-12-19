package program

import (
	"kame/core"
	"kame/host"
	"kame/lang/rule"
)

// ServiceRetainer owns service processes across program generations in a
// watch session. Records are deliberately independent of Program memory:
// retiring or replacing a Program must not invalidate them.
type ServiceRetainer struct {
	records []*RetainedService
}

// RetainedService describes one running service process retained by a watch
// session.
type RetainedService struct {
	Key            [32]byte
	Instance       [32]byte
	ProcessID      int64
	Generation     uint64
	Ready          bool
	State          string
	RestartCount   int64
	HealthFailures int64
	StopGrace      int64
	Alive          bool
}

// NewServiceRetainer creates an empty watch-session service registry.
func NewServiceRetainer() *ServiceRetainer {
	return &ServiceRetainer{}
}

// Free releases records owned by a finished watch session.
func (r *ServiceRetainer) Free() {
	if r == nil {
		return
	}
	for _, record := range r.records {
		record.Alive = false
	}
	r.records = nil
}

func (r *ServiceRetainer) add(record *RetainedService) *RetainedService {
	r.records = append(r.records, record)
	return record
}

func (r *ServiceRetainer) remove(record *RetainedService) {
	if r == nil || record == nil {
		return
	}
	record.Alive = false
	for i := range r.records {
		if r.records[i] == record {
			copy(r.records[i:], r.records[i+1:])
			r.records[len(r.records)-1] = nil
			r.records = r.records[:len(r.records)-1]
			break
		}
	}
}

func (r *ServiceRetainer) lookupKey(key [32]byte, generation uint64) *RetainedService {
	if r == nil {
		return nil
	}
	for _, record := range r.records {
		if record.Alive && record.Key == key && record.Generation != generation {
			return record
		}
	}
	return nil
}

func (r *ServiceRetainer) lookupInstance(instance [32]byte, generation uint64) *RetainedService {
	if r == nil {
		return nil
	}
	for _, record := range r.records {
		if record.Alive && record.Instance == instance && record.Generation != generation {
			return record
		}
	}
	return nil
}

func (r *ServiceRetainer) removeProcess(id int64) {
	if r == nil {
		return
	}
	for i := range r.records {
		if r.records[i].ProcessID == id {
			r.records[i].Alive = false
			copy(r.records[i:], r.records[i+1:])
			r.records[len(r.records)-1] = nil
			r.records = r.records[:len(r.records)-1]
			return
		}
	}
}

func (r *ServiceRetainer) snapshot() []*RetainedService {
	if r == nil || len(r.records) == 0 {
		return nil
	}
	return append([]*RetainedService(nil), r.records...)
}

type serviceRetireWait struct {
	nodeID     int64
	generation int64
	attempt    int64
	requestID  int64
	processID  int64
}

func (p *Program) pinService(node *core.Node) {
	if p == nil || p.services == nil || node == nil || p.servicesDetached {
		return
	}
	if p.servicePins == nil {
		p.servicePins = make(map[int64]*core.Root)
	}
	if _, ok := p.servicePins[node.ID]; ok {
		return
	}
	p.servicePins[node.ID] = p.Engine.RequestRoot(node)
}

// DetachServicesForReload drops this Program's ownership of retained service
// nodes before source reload frees the program. Session records keep the
// processes alive for adoption by the replacement Program.
func (p *Program) DetachServicesForReload() {
	if p == nil {
		return
	}
	p.servicesDetached = true
	p.servicesReloadDetached = true
	p.servicePins = nil
	p.serviceRetireProcess = nil
	p.serviceRetireRequest = nil
}

// NextRequestID returns the next unused host request identity. Replacement
// watch programs reserve every prior identity so retained process completions
// cannot collide with new work.
func (p *Program) NextRequestID() int64 {
	if p == nil {
		return 1 << 32
	}
	return p.nextRequest
}

// NextEvalRequestID returns the next evaluator queue identity, reserving
// identities of retained processes started by direct Kash recipes.
func (p *Program) NextEvalRequestID() int64 {
	if p == nil || p.Eval == nil || p.Eval.Requests == nil {
		return 0
	}
	return p.Eval.Requests.NextID()
}

// ServiceGeneration reports the current program's watch generation.
func (p *Program) ServiceGeneration() uint64 {
	if p == nil {
		return 0
	}
	return p.serviceGeneration
}

// ShutdownRetainedServices releases session service pins so normal interest
// cancellation stops every retained service through its graceful path.
func (p *Program) ShutdownRetainedServices() {
	if p == nil {
		return
	}
	if p.servicePins != nil {
		for id, root := range p.servicePins {
			p.Engine.Release(root)
			delete(p.servicePins, id)
		}
	}
	p.servicesDetached = true
	p.drainCancellations()
	p.stopUnattachedRetainedServices()
}

func (p *Program) stopUnattachedRetainedServices() {
	if p.services == nil {
		return
	}
	attached := make(map[int64]bool)
	for i := range p.Instances {
		entry := &p.Instances[i]
		if entry.retained != nil {
			attached[entry.ServiceProcessID] = true
		}
	}
	for _, record := range p.services.snapshot() {
		if !record.Alive || attached[record.ProcessID] {
			continue
		}
		p.stopRetainedRecord(record)
	}
}

func (p *Program) stopRetainedRecord(record *RetainedService) {
	if p == nil || record == nil {
		return
	}
	id, grace := record.ProcessID, record.StopGrace
	if p.services != nil {
		p.services.remove(record)
	}
	if p.Forwarding {
		p.nextRequest++
		reqID := p.nextRequest
		payload := host.ServiceCancelPayload(p.Alloc, id, grace)
		p.Outbound = append(p.Outbound, host.Request{ID: reqID, Kind: host.RequestProcessCancel, Payload: payload})
		return
	}
	if p.Host != nil {
		p.Host.Stop(id, grace)
	}
}

// ReconcileRetainedServices stops services from a previous program generation
// that the current graph did not adopt. Watch drivers call it after the current
// roots settle.
func (p *Program) ReconcileRetainedServices() {
	if p == nil || p.services == nil || p.ServiceGeneration() == 0 {
		return
	}
	generation := p.ServiceGeneration()
	for _, record := range p.services.snapshot() {
		if record.Alive && record.Generation != generation {
			p.stopRetainedRecord(record)
		}
	}
}

// BuildProcessesActive reports whether any non-service host recipe remains in
// flight. Retained service processes and probes are excluded from watch idle
// decisions.
func (p *Program) BuildProcessesActive() bool {
	if p == nil {
		return false
	}
	for i := range p.Pending {
		id := p.Pending[i].ID
		retained := false
		if p.services != nil {
			for _, record := range p.services.records {
				if record.Alive && record.ProcessID == id {
					retained = true
					break
				}
			}
		}
		if !retained {
			return true
		}
	}
	return false
}

func (p *Program) kashServiceRequest(entry *instance, commands string) host.ProcessRequest {
	request := host.ProcessRequest{Target: entry.Plan.Target, Executor: entry.Executor, ExecutorVersion: entry.ExecutorVersion, Shell: entry.Shell, Script: []byte(commands), Directory: p.Options.Directory, Environment: entry.Environment, Inputs: entry.ExecutionInputs, Outputs: entry.ExecutionOutputs, RetainBytes: int(entry.Service.LogBytes)}
	return request
}

func (p *Program) serviceKey(entry *instance, commands string, request *host.ProcessRequest) ([32]byte, [32]byte) {
	d := core.NewDigest()
	d.Text("kame-service-definition-v1")
	writeBoolDigest(&d, entry.Kash)
	d.Text(entry.Plan.Target)
	for i := range entry.Plan.Arguments {
		d.Text(entry.Plan.Arguments[i].Name)
		d.Text(entry.Plan.Arguments[i].Value)
	}
	for i := range entry.Plan.Captures {
		d.Text(entry.Plan.Captures[i].Name)
		d.Text(entry.Plan.Captures[i].Text)
	}
	d.Text(commands)
	for i := range request.Shell {
		d.Text(request.Shell[i])
	}
	for i := range request.Environment {
		d.Text(request.Environment[i])
	}
	d.Text(request.Directory)
	d.Text(request.Target)
	d.Text(request.Executor)
	d.Text(request.ExecutorVersion)
	for i := range request.Inputs {
		d.Text(request.Inputs[i].Name)
		d.Uint64(uint64(request.Inputs[i].Mode))
		d.Write(request.Inputs[i].Digest[:])
	}
	for i := range request.Outputs {
		d.Text(request.Outputs[i])
	}
	d.Uint64(uint64(request.TimeoutMS))
	d.Uint64(uint64(request.RetainBytes))
	writeServiceConfig(&d, &entry.Service)
	for i := range entry.EnvironmentUnset {
		d.Text(entry.EnvironmentUnset[i])
	}
	for i := range entry.EnvironmentRead {
		d.Text(entry.EnvironmentRead[i])
	}
	writeBoolDigest(&d, entry.Terminal.TTY)
	writeBoolDigest(&d, entry.Terminal.Foreground)
	if entry.readyInputs != nil {
		for i := range entry.readyInputs.inputs {
			d.Text(entry.readyInputs.inputs[i])
		}
		for i := range entry.readyInputs.resources {
			input := &entry.readyInputs.resources[i]
			d.Text("input")
			d.Uint64(uint64(input.Key.Kind))
			d.Text(input.Key.Name)
			if input.OrderOnly {
				d.Text("order-only")
			}
			if node := p.Engine.Lookup(input.Key); node != nil {
				d.Text("node")
				d.Uint64(uint64(node.Signature.Mode))
				d.Write(node.Signature.Digest[:])
				d.Uint64(uint64(node.State))
				if node.Current {
					d.Text("value")
					v := core.ValueSignature(node.Latest)
					d.Uint64(uint64(v.Mode))
					d.Write(v.Digest[:])
				}
			}
		}
	}
	var key [32]byte
	d.Sum(key[:])
	instance := serviceInstanceDigest(entry)
	return key, instance
}

func writeBoolDigest(d *core.Digest, value bool) {
	if value {
		d.Uint64(1)
		return
	}
	d.Uint64(0)
}

func writeServiceConfig(d *core.Digest, config *ServiceConfig) {
	for i := range config.ReadyArgv {
		d.Text(config.ReadyArgv[i])
	}
	d.Uint64(uint64(config.ReadyInterval))
	d.Uint64(uint64(config.ReadyTimeout))
	for i := range config.HealthArgv {
		d.Text(config.HealthArgv[i])
	}
	d.Uint64(uint64(config.HealthInterval))
	d.Uint64(uint64(config.HealthFailures))
	d.Uint64(uint64(config.RestartAttempts))
	d.Uint64(uint64(config.RestartBackoff))
	d.Uint64(uint64(config.StopGrace))
	d.Uint64(uint64(config.LogBytes))
}

func serviceInstanceDigest(entry *instance) [32]byte {
	d := core.NewDigest()
	d.Text("kame-service-instance-v1")
	d.Text(entry.Plan.Target)
	for i := range entry.Plan.Arguments {
		d.Text(entry.Plan.Arguments[i].Name)
		d.Text(entry.Plan.Arguments[i].Value)
	}
	for i := range entry.Plan.Captures {
		d.Text(entry.Plan.Captures[i].Name)
		d.Text(entry.Plan.Captures[i].Text)
	}
	var out [32]byte
	d.Sum(out[:])
	return out
}

func (p *Program) registerService(entry *instance, key, instance [32]byte, processID int64) *RetainedService {
	if p.services == nil {
		return nil
	}
	state := entry.ServiceState
	if state == "" {
		state = "starting"
	}
	record := p.services.add(&RetainedService{
		Key:            key,
		Instance:       instance,
		ProcessID:      processID,
		Generation:     p.serviceGeneration,
		State:          state,
		RestartCount:   entry.ServiceRestartCount,
		HealthFailures: entry.ServiceHealthFailures,
		StopGrace:      entry.Service.StopGrace,
		Alive:          true,
	})
	entry.retained = record
	p.pinService(entry.Node)
	return record
}

// adoptServiceRecord adopts a matching retained service into this Program.
// The service producer must still be completed by its caller with
// core.ProducerSubmitted.
func (p *Program) adoptServiceRecord(c *core.EngineContext, entry *instance, record *RetainedService) {
	entry.ServiceProcessID = record.ProcessID
	entry.ServiceReady = record.Ready
	entry.ServiceState = record.State
	entry.ServiceRestartCount = record.RestartCount
	entry.ServiceHealthFailures = record.HealthFailures
	entry.retained = record
	record.Generation = p.serviceGeneration
	c.Submit(record.ProcessID)
	p.pinService(entry.Node)
	if entry.ServiceReady {
		if entry.ServiceState == "" || entry.ServiceState == "starting" || entry.ServiceState == "checking-ready" || entry.ServiceState == "restarting" || entry.ServiceState == "provisioning" {
			entry.ServiceState = "ready"
		}
		p.Engine.Publish(entry.Node, core.Value{Kind: core.Nil})
		p.scheduleServiceHealth(entry)
		return
	}
	p.serviceSpawned(entry)
}

func (p *Program) beginServiceRetire(c *core.EngineContext, entry *instance, record *RetainedService) bool {
	oldID, grace := record.ProcessID, record.StopGrace
	p.services.remove(record)
	p.nextRequest++
	waitID := p.nextRequest
	wait := &serviceRetireWait{nodeID: c.NodeID(), generation: c.Generation(), attempt: c.Attempt(), requestID: waitID, processID: oldID}
	if p.Forwarding {
		c.Submit(waitID)
		if p.serviceRetireRequest == nil {
			p.serviceRetireRequest = make(map[int64]*serviceRetireWait)
		}
		p.serviceRetireRequest[waitID] = wait
		payload := host.ServiceCancelPayload(p.Alloc, oldID, grace)
		p.Outbound = append(p.Outbound, host.Request{ID: waitID, NodeID: c.NodeID(), Generation: c.Generation(), Attempt: c.Attempt(), Kind: host.RequestProcessCancel, Payload: payload})
		return true
	}
	if p.Host == nil || !p.Host.Stop(oldID, grace) {
		return false
	}
	c.Submit(waitID)
	if p.serviceRetireProcess == nil {
		p.serviceRetireProcess = make(map[int64]*serviceRetireWait)
	}
	p.serviceRetireProcess[oldID] = wait
	return true
}

func (p *Program) finishServiceRetireProcess(eventID int64) bool {
	if p.serviceRetireProcess == nil {
		return false
	}
	wait := p.serviceRetireProcess[eventID]
	if wait == nil {
		return false
	}
	delete(p.serviceRetireProcess, eventID)
	p.Engine.Complete(core.Completion{NodeID: wait.nodeID, Generation: wait.generation, Attempt: wait.attempt, RequestID: wait.requestID, Value: core.Value{Kind: core.Nil}, HasValue: true})
	return true
}

func (p *Program) finishServiceRetireRequest(requestID int64) bool {
	if p.serviceRetireRequest == nil {
		return false
	}
	wait := p.serviceRetireRequest[requestID]
	if wait == nil {
		return false
	}
	delete(p.serviceRetireRequest, requestID)
	p.Engine.Complete(core.Completion{NodeID: wait.nodeID, Generation: wait.generation, Attempt: wait.attempt, RequestID: wait.requestID, Value: core.Value{Kind: core.Nil}, HasValue: true})
	return true
}

func (p *Program) attachKashServiceProcess(entry *instance, processID int64) {
	if p == nil || p.services == nil || entry == nil || entry.Rule == nil || entry.Rule.Kind != rule.ServiceRule || entry.retained != nil || entry.ServiceProcessID == processID {
		return
	}
	entry.ServiceProcessID = processID
	synthetic := p.kashServiceRequest(entry, entry.Script)
	key, instance := p.serviceKey(entry, entry.Script, &synthetic)
	p.registerService(entry, key, instance, processID)
}

func (p *Program) instanceForNode(node *core.Node) *instance {
	if p == nil || node == nil {
		return nil
	}
	index := p.instanceIndex(node)
	if index < 0 || index >= len(p.Instances) {
		return nil
	}
	return &p.Instances[index]
}

func (p *Program) updateRetainedService(entry *instance) {
	record := entry.retained
	if record == nil {
		return
	}
	record.State = entry.ServiceState
	record.Ready = entry.ServiceReady
	record.RestartCount = entry.ServiceRestartCount
	record.HealthFailures = entry.ServiceHealthFailures
}

func (p *Program) retireServiceNodeForEntry(entry *instance) {
	if entry == nil || entry.retained == nil {
		return
	}
	p.services.remove(entry.retained)
	entry.retained = nil
}

func (p *Program) processRetainedServiceExit(entry *instance, id int64) {
	if entry == nil || entry.Rule == nil || entry.Rule.Kind != rule.ServiceRule || id != entry.ServiceProcessID {
		return
	}
	if entry.retained != nil {
		p.services.remove(entry.retained)
		entry.retained = nil
	}
}
