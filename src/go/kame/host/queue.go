package host

import (
	"kame/core"
	"kame/internal/mem"
)

type Queue struct {
	Alloc mem.Allocator
	next  int64
	items []Request
}

func NewQueue(a mem.Allocator) *Queue {
	q := mem.Alloc[Queue](a)
	q.Alloc = a
	return q
}

func (q *Queue) Submit(nodeID int64, generation int64, attempt int64, kind RequestKind, payload core.Value) int64 {
	if q == nil || nodeID == 0 {
		return 0
	}
	q.next++
	q.items = append(q.items, Request{ID: q.next, NodeID: nodeID, Generation: generation, Attempt: attempt, Kind: kind, Payload: payload.Clone(q.Alloc)})
	return q.next
}

type NextResult struct {
	Request Request
	OK      bool
}

// HasRequests reports local work that must be serviced before waiting on the host.
func (q *Queue) HasRequests() bool { return q != nil && len(q.items) != 0 }

// NextID and SetNext reserve request identities across replacement watch
// programs so retained process completions cannot collide with evaluator work.
func (q *Queue) NextID() int64 {
	if q == nil {
		return 0
	}
	return q.next
}

func (q *Queue) SetNext(id int64) {
	if q != nil && id > q.next {
		q.next = id
	}
}

// Next transfers the oldest request payload to its caller.
func (q *Queue) Next() NextResult {
	if q == nil || len(q.items) == 0 {
		return NextResult{}
	}
	request := q.items[0]
	copy(q.items, q.items[1:])
	q.items = q.items[:len(q.items)-1]
	return NextResult{Request: request, OK: true}
}

func (q *Queue) Free() {
	if q == nil {
		return
	}
	for i := range q.items {
		q.items[i].Free(q.Alloc)
	}
	mem.FreeSlice(nil, q.items)
	mem.Free(q.Alloc, q)
}
