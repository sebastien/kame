package eval

import (
	"kame/core"
	"kame/internal/mem"
	"kame/lang/expr"
	"slices"
	"strings"
)

type Capability int

const (
	Read Capability = iota
	Write
	Run
	Env
)

type Grant struct {
	Capability Capability
	Names      []string
}

// OperationCall borrows the operand slice for the duration of the call.
type OperationCall func(*Context, any, []core.Value) Result
type ContextFree func(mem.Allocator, any)

type Operation struct {
	ScopedFinalizer         bool
	Name                    string
	Call                    OperationCall
	Context                 any
	FreeContext             ContextFree
	MinArity                int
	MaxArity                int // -1 accepts any remaining arguments.
	Capabilities            []Capability
	ConditionalCapabilities []Capability
	Category                OperationCategory
	Phases                  PhaseMask
	Behavior                OperationBehavior
	Version                 string
	// DeferredReplacement retains operand 2 only when operand 1 is a pattern.
	DeferredReplacement bool
	// PackedSubject accepts packed scalar lists in the final operand.
	PackedSubject bool
	// Preflight validates authored constraints without demanding operands.
	Preflight func(*Context, []*expr.Expr) Result
	// versionSignature memoizes the observed version digest; Version is
	// fixed once registered.
	versionSignature core.Signature
	versionSigned    bool
}

// VersionSignature is the signature recorded when an evaluation observes the
// operation.
func (o *Operation) VersionSignature() core.Signature {
	if !o.versionSigned {
		o.versionSignature = core.ValueSignature(core.Value{Kind: core.String, Text: o.Version})
		o.versionSigned = true
	}
	return o.versionSignature
}

type Registry struct {
	Alloc mem.Allocator
	Items []Operation
}

// TaskKeyResult identifies one operation implementation for a cached task.
// Callers own Key when OK is true.
type TaskKeyResult struct {
	Key core.ResourceKey
	OK  bool
}

// TaskKey includes the stable operation version so a new implementation cannot
// reuse a cached result produced by an older one.
func (r *Registry) TaskKey(a mem.Allocator, task string, operation string) TaskKeyResult {
	o := r.lookup(operation)
	if o == nil {
		return TaskKeyResult{}
	}
	b := strings.Builder{}
	defer b.Reset()
	b.WriteString(task)
	b.WriteByte('\x00')
	b.WriteString(o.Name)
	b.WriteByte('\x00')
	b.WriteString(o.Version)
	return TaskKeyResult{Key: core.NewResourceKey(a, core.ResourceTask, b.String()), OK: true}
}

func NewRegistry(a mem.Allocator) *Registry {
	r := mem.Alloc[Registry](a)
	r.Alloc = a
	return r
}

func (r *Registry) Add(operation Operation) bool {
	if operation.DeferredReplacement && ((operation.MinArity != 2 && operation.MinArity != 3) || operation.MaxArity != 3) {
		return false
	}
	if r == nil || operation.Name == "" || operation.Call == nil || IsSpecialForm(operation.Name) || r.lookup(operation.Name) != nil || !operation.ValidContract() {
		return false
	}
	operation.Name = owned(r.Alloc, operation.Name)
	operation.Version = owned(r.Alloc, operation.Version)
	operation.Capabilities = slices.Clone(operation.Capabilities)
	operation.ConditionalCapabilities = slices.Clone(operation.ConditionalCapabilities)
	r.Items = append(r.Items, operation)
	return true
}

func (r *Registry) lookup(name string) *Operation {
	if r == nil {
		return nil
	}
	for i := range r.Items {
		if r.Items[i].Name == name {
			return &r.Items[i]
		}
	}
	return nil
}

// HasOperation reports whether the registry already contains a named operation.
func (r *Registry) HasOperation(name string) bool { return r.lookup(name) != nil }

func (r *Registry) Free() {
	if r == nil {
		return
	}
	for i := range r.Items {
		o := &r.Items[i]
		if o.FreeContext != nil {
			o.FreeContext(r.Alloc, o.Context)
		}
		mem.FreeString(r.Alloc, o.Name)
		mem.FreeString(r.Alloc, o.Version)
		mem.FreeSlice(nil, o.Capabilities)
		mem.FreeSlice(nil, o.ConditionalCapabilities)
	}
	mem.FreeSlice(nil, r.Items)
	mem.Free(r.Alloc, r)
}
