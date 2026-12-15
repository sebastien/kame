package core

import (
	"kame/internal/mem"
	"slices"
	"strings"
)

// Leave room for Bool in the same word in every list element.
type Kind int32

// KindName is the user-facing name of a value's kind, never its contents.
func KindName(kind Kind) string {
	switch kind {
	case Nil:
		return "nil"
	case Bool:
		return "bool"
	case Int:
		return "int"
	case Float:
		return "float"
	case String:
		return "string"
	case Symbol:
		return "symbol"
	case Stream:
		return "stream"
	case Bytes:
		return "bytes"
	case List:
		return "list"
	case Record:
		return "record"
	case Callable:
		return "callable"
	case Module:
		return "kash-module"
	case Resource:
		return "resource"
	case Pattern:
		return "pattern"
	case Process:
		return "process"
	case Rule:
		return "rule"
	case Path:
		return "path"
	case PathPattern:
		return "path-pattern"
	case PathTemplate:
		return "path-template"
	}
	return "unknown"
}

const (
	Nil Kind = iota
	Bool
	Int
	Float
	String
	Bytes
	List
	Record
	Callable
	Resource
	Pattern
	Process
	Module
	Rule
	Path
	PathPattern
	PathTemplate
	Symbol
	Stream
)

type RecordField struct {
	Key   string
	Value Value
}

// ModuleRef is owned by the invocation and shared by every value of that module.
type ModuleRef struct {
	Handle    any
	Signature Signature
}

// CallableMetadata is shared by values of the same immutable callable.
type CallableMetadata struct {
	// Owner outlives published values and engine snapshots.
	Owner any
	// Signature is unavailable for callables without a stable semantic identity.
	Signature Signature
}

// textMetadata holds immutable provenance shared by value clones.
type textMetadata struct {
	toolName    string
	globPattern string
}

// Value is immutable after publication. Its referenced storage is owned by the
// allocator passed to its constructor or Clone and must be released with Free.
// Immutable metadata can share Go-owned storage with other values.
type Value struct {
	Kind   Kind
	Bool   bool
	Int    int64
	Float  float64
	Text   string
	Bytes  []byte
	List   []Value
	Record []RecordField
	// Mutually exclusive payloads share a slot: evaluator handles for
	// callables, processes and rules; *ModuleRef, *OwnedStream, ResourceKey
	// optional *textMetadata, or a packed list for internal operands.
	Handle any
	// CallableMetadata is nil for ordinary lexical closures.
	CallableMetadata *CallableMetadata
	// Shared counts the owners of an immutable list or record backing. Clone
	// adds an owner in O(1); Free releases the elements with the last owner.
	// Shared values never contain callables, which need per-owner wrappers.
	Shared *SharedStorage
}

// SharedStorage is the owner count of one shared list or record backing.
type SharedStorage struct{ References int }

// HasStream reports whether publishing a value would publish a live cursor.
func (v Value) HasStream() bool {
	if v.Kind == Stream {
		return true
	}
	for _, item := range v.List {
		if item.HasStream() {
			return true
		}
	}
	for _, field := range v.Record {
		if field.Value.HasStream() {
			return true
		}
	}
	return false
}

func NewString(a mem.Allocator, text string) Value {
	if len(text) == 0 {
		return Value{Kind: String}
	}
	return Value{Kind: String, Text: strings.Clone(text)}
}

// NewSymbol takes the symbol name without its leading colon.
func NewSymbol(a mem.Allocator, text string) Value {
	return Value{Kind: Symbol, Text: strings.Clone(text)}
}

func NewPath(a mem.Allocator, text string) Value {
	value := NewString(a, text)
	value.Kind = Path
	return value
}

// NewPathWithGlob retains the escaped spelling of a path for wildcard matching.
func NewPathWithGlob(a mem.Allocator, text, pattern string) Value {
	value := NewPath(a, text)
	value.Handle = &textMetadata{globPattern: pattern}
	return value
}

// IsPathText reports whether a path operation can consume the value's text.
// Plain strings remain accepted by existing filesystem operation contracts.
func (v Value) IsPathText() bool { return v.Kind == Path || v.Kind == String }

// WithToolName attaches the executable lookup name to a resolved string.
func (v Value) WithToolName(name string) Value {
	if !v.IsPathText() {
		return v
	}
	v.Handle = &textMetadata{toolName: name}
	return v
}

// ToolName returns the executable lookup name, if retained.
func (v Value) ToolName() string {
	meta, _ := v.Handle.(*textMetadata)
	if meta == nil {
		return ""
	}
	return meta.toolName
}

// GlobPattern returns the escaped spelling of a path, if retained.
func (v Value) GlobPattern() string {
	meta, _ := v.Handle.(*textMetadata)
	if v.Kind != Path || meta == nil {
		return ""
	}
	return meta.globPattern
}

func NewBytes(a mem.Allocator, data []byte) Value {
	b := slices.Clone(data)
	return Value{Kind: Bytes, Bytes: b}
}

func NewList(a mem.Allocator, values []Value) Value {
	list := make([]Value, len(values))
	for i := range values {
		list[i] = values[i].Clone(a)
	}
	return Value{Kind: List, List: list}
}

// PackedStrings takes ownership of plain strings for packed-aware consumers.
func PackedStrings(items []string) Value {
	return Value{Kind: List, Handle: &PackedList{text: slices.Clip(items)}}
}

func (v Value) ListLen() int {
	if items, ok := v.Handle.(*PackedList); ok {
		return items.Len()
	}
	return len(v.List)
}

func (v Value) ListAt(i int) Value {
	if items, ok := v.Handle.(*PackedList); ok {
		return items.At(i)
	}
	return v.List[i]
}

// ExpandList replaces this owner's packed backing with ordinary values.
func (v *Value) ExpandList(a mem.Allocator) {
	items, ok := v.Handle.(*PackedList)
	if !ok {
		return
	}
	list := items.Values(0)
	v.Free(a)
	*v = Value{Kind: List, List: list}
}

func NewRecord(a mem.Allocator, fields []RecordField) Value {
	record := make([]RecordField, len(fields))
	for i := range fields {
		record[i].Key = NewString(a, fields[i].Key).Text
		record[i].Value = fields[i].Value.Clone(a)
	}
	return Value{Kind: Record, Record: record}
}

func NewResource(a mem.Allocator, kind ResourceKind, name string) Value {
	return Value{Kind: Resource, Handle: NewResourceKey(a, kind, name)}
}

func (v Value) Resource() ResourceKey {
	key, _ := v.Handle.(ResourceKey)
	return key
}

func (v Value) Module() *ModuleRef {
	module, _ := v.Handle.(*ModuleRef)
	return module
}

func (v Value) Stream() *OwnedStream {
	stream, _ := v.Handle.(*OwnedStream)
	return stream
}

// NewPattern returns a pattern value carrying its canonical text.
func NewPattern(_ mem.Allocator, text string) Value {
	return Value{Kind: Pattern, Text: strings.Clone(text)}
}

func (v *Value) Clone(a mem.Allocator) Value {
	if v.Shared != nil {
		v.Shared.References++
		return *v
	}
	copy := *v
	switch v.Kind {
	case Stream:
		if stream := v.Stream(); stream != nil {
			stream.references++
		}
	case String, Symbol, Path, PathPattern, PathTemplate:
		copy = NewString(a, v.Text)
		copy.Kind = v.Kind
		copy.Handle = v.Handle
	case Bytes:
		copy = NewBytes(a, v.Bytes)
	case List:
		if v.Handle == nil {
			copy = NewList(a, v.List)
		}
	case Record:
		copy = NewRecord(a, v.Record)
	case Pattern:
		copy = NewPattern(a, v.Text)
	}
	return copy
}

// Share makes an owned list or record backing shareable, so later clones are
// O(1). Values containing callables stay private. The backing is clipped so an
// append by any owner reallocates rather than writing past a shared length.
func (v *Value) Share(a mem.Allocator) {
	if v.Shared != nil || (v.Kind != List && v.Kind != Record) || v.HasCallable() {
		return
	}
	v.List, v.Record = slices.Clip(v.List), slices.Clip(v.Record)
	v.Shared = mem.Alloc[SharedStorage](a)
	v.Shared.References = 1
}

// CloneOwned returns a deep copy with no shared backing at any depth, for
// consumers outside the evaluator that own and may mutate what they receive.
func (v *Value) CloneOwned(a mem.Allocator) Value {
	switch v.Kind {
	case List:
		list := make([]Value, v.ListLen())
		for i := range list {
			item := v.ListAt(i)
			list[i] = item.CloneOwned(a)
		}
		return Value{Kind: List, List: list}
	case Record:
		record := make([]RecordField, len(v.Record))
		for i := range v.Record {
			record[i].Key = NewString(a, v.Record[i].Key).Text
			record[i].Value = v.Record[i].Value.CloneOwned(a)
		}
		return Value{Kind: Record, Record: record}
	}
	return v.Clone(a)
}

// Unshare gives v a private backing that its owner may mutate in place.
func (v *Value) Unshare(a mem.Allocator) {
	v.ExpandList(a)
	if v.Shared == nil {
		return
	}
	private := *v
	private.Shared = nil
	private = private.Clone(a)
	v.Free(a)
	*v = private
}

func (v *Value) HasCallable() bool {
	if v.Shared != nil {
		return false
	}
	if v.Kind == Callable {
		return true
	}
	if v.Kind == List {
		for i := range v.List {
			if v.List[i].HasCallable() {
				return true
			}
		}
	}
	if v.Kind == Record {
		for i := range v.Record {
			if v.Record[i].Value.HasCallable() {
				return true
			}
		}
	}
	return false
}

func (v *Value) HasTransientCallable() bool {
	if v.Shared != nil {
		return false
	}
	if v.Kind == Callable {
		return !v.IsOwnedCallable()
	}
	for i := range v.List {
		if v.List[i].HasTransientCallable() {
			return true
		}
	}
	for i := range v.Record {
		if v.Record[i].Value.HasTransientCallable() {
			return true
		}
	}
	return false
}

// IsOwnedCallable reports whether the callable can be published without a
// per-value wrapper.
func (v Value) IsOwnedCallable() bool {
	return v.Kind == Callable && v.CallableMetadata != nil && v.CallableMetadata.Owner != nil
}

func (v *Value) Free(a mem.Allocator) {
	if v.Shared != nil {
		v.Shared.References--
		if v.Shared.References > 0 {
			*v = Value{}
			return
		}
		mem.Free(a, v.Shared)
	}
	switch v.Kind {
	case Stream:
		if stream := v.Stream(); stream != nil {
			stream.references--
			if stream.references == 0 {
				stream.release()
			}
		}
	case String, Symbol, Path, PathPattern, PathTemplate:
		mem.FreeString(a, v.Text)
	case Bytes:
		mem.FreeSlice(nil, v.Bytes)
	case List:
		for i := range v.List {
			v.List[i].Free(a)
		}
		mem.FreeSlice(nil, v.List)
	case Record:
		for i := range v.Record {
			mem.FreeString(a, v.Record[i].Key)
			v.Record[i].Value.Free(a)
		}
		mem.FreeSlice(nil, v.Record)
	case Pattern:
		mem.FreeString(a, v.Text)
	}
	*v = Value{}
}
