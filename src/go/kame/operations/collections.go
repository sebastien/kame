package operations

import (
	"kame/core"
	"kame/internal/mem"
	"kame/lang/eval"
	"slices"
	"strings"
	"unicode/utf8"
)

func opMap(c *eval.Context, s any, v []core.Value) eval.Result     { return transform(c, s, v, false) }
func opFlatMap(c *eval.Context, s any, v []core.Value) eval.Result { return transform(c, s, v, true) }

// indexed transfers the list elements into zero-based [index, element] pairs.
func opIndexed(c *eval.Context, _ any, v []core.Value) eval.Result {
	if v[0].Kind != core.List {
		return invalidArgument(c, v, 0, "list")
	}
	pairs := make([]core.Value, len(v[0].List))
	for i, item := range v[0].List {
		index := core.Value{Kind: core.Int, Int: int64(i)}
		pairs[i] = core.NewList(c.Run, []core.Value{index, item})
	}
	return eval.Result{Value: core.Value{Kind: core.List, List: pairs}}
}

type callbackState struct {
	Alloc          mem.Allocator
	Index          int
	Values         []core.Value
	Packed         *core.PackedList
	Fields         []core.RecordField
	Accumulator    core.Value
	HasAccumulator bool
	Tracked        bool
	Effects        []eval.Effect
	WritePaths     []string
}

func freeCallbackState(a mem.Allocator, value any) {
	// The state remembers its own allocator: the direct (c.Run),
	// ClearOperationState, and generation-mismatch (Program.Alloc) paths
	// each hand in a different allocator, so none of them is reliable here.
	_ = a
	state := value.(*callbackState)
	a = state.Alloc
	for i := range state.Values {
		eval.ReleaseCallable(a, &state.Values[i])
		state.Values[i].Free(a)
	}
	mem.FreeSlice(nil, state.Values)
	for i := range state.Fields {
		field := &state.Fields[i]
		mem.FreeString(a, field.Key)
		eval.ReleaseCallable(a, &field.Value)
		field.Value.Free(a)
	}
	mem.FreeSlice(nil, state.Fields)
	eval.FreeEffects(a, state.Effects)
	for i := range state.WritePaths {
		mem.FreeString(a, state.WritePaths[i])
	}
	mem.FreeSlice(nil, state.WritePaths)
	if state.HasAccumulator {
		eval.ReleaseCallable(a, &state.Accumulator)
		state.Accumulator.Free(a)
	}
	mem.Free(a, state)
}
func callbackProgress(c *eval.Context) *callbackState {
	existing := c.OperationState()
	if existing != nil {
		state := existing.(*callbackState)
		for i := range state.Effects {
			effect := state.Effects[i]
			effect.Data = slices.Clone(effect.Data)
			c.Effects = append(c.Effects, effect)
		}
		for i := range state.WritePaths {
			c.WritePaths = append(c.WritePaths, cloneText(c.Run, state.WritePaths[i]))
		}
		return state
	}
	state := mem.Alloc[callbackState](c.Run)
	state.Alloc = c.Run
	if c.Engine != nil {
		state.Tracked = true
		c.SetOperationState(state, freeCallbackState)
	}
	return state
}

func rememberCallbackEffects(c *eval.Context, state *callbackState, effects int, paths int) {
	for i := effects; i < len(c.Effects); i++ {
		effect := c.Effects[i]
		effect.Data = slices.Clone(effect.Data)
		state.Effects = append(state.Effects, effect)
	}
	for i := paths; i < len(c.WritePaths); i++ {
		state.WritePaths = append(state.WritePaths, cloneText(c.Run, c.WritePaths[i]))
	}
}
func discardCallback(c *eval.Context, state *callbackState) {
	if state.Tracked {
		c.ClearOperationState()
	} else {
		freeCallbackState(c.Run, state)
	}
}
func suspendCallback(c *eval.Context, state *callbackState) {
	// Without an engine state slot, retries restart the collection operation.
	if !state.Tracked {
		freeCallbackState(c.Run, state)
	}
}
func finishCallback(c *eval.Context, state *callbackState) core.Value {
	// Move the owned values (including callable leaves) out of suspended state.
	result := core.Value{Kind: core.List, List: slices.Clip(state.Values)}
	if state.Packed != nil {
		result.Handle = state.Packed
	}
	state.Values = nil
	discardCallback(c, state)
	return result
}

// Keep completed scalars across suspension, widening without replaying callbacks.
func (state *callbackState) appendItem(c *eval.Context, item core.Value, capacity int) {
	if state.Values == nil && state.Packed == nil {
		if c.PackedListResult() {
			state.Packed = &core.PackedList{}
		} else {
			state.Values = make([]core.Value, 0, capacity)
		}
	}
	if state.Packed != nil {
		if state.Packed.Append(item, capacity) {
			return
		}
		state.Values = state.Packed.Values(max(capacity, state.Packed.Len()+1))
		state.Packed = nil
	}
	state.Values = append(state.Values, item)
}

func finishRecordCallback(c *eval.Context, state *callbackState) core.Value {
	fields := slices.Clip(state.Fields)
	state.Fields = nil
	discardCallback(c, state)
	return core.Value{Kind: core.Record, Record: fields}
}

// collectionItem returns the item at index of a list or record subject, and
// its key: the zero-based position, or the field name.
func collectionItem(subject core.Value, index int) (core.Value, core.Value) {
	if subject.Kind == core.Record {
		field := subject.Record[index]
		return field.Value, core.Value{Kind: core.String, Text: field.Key}
	}
	return subject.ListAt(index), core.Value{Kind: core.Int, Int: int64(index)}
}

func collectionLength(subject core.Value) int {
	if subject.Kind == core.Record {
		return len(subject.Record)
	}
	return subject.ListLen()
}

func transform(c *eval.Context, s any, v []core.Value, flatten bool) eval.Result {
	_ = s
	callback := &v[0]
	if v[0].Kind != core.Callable {
		return invalidArgument(c, v, 0, "callable")
	}
	record := !flatten && v[1].Kind == core.Record
	if record && !validRecord(v[1]) {
		return invalidArgument(c, v, 1, "record with unique keys")
	}
	if v[1].Kind != core.List && !record {
		if flatten {
			return invalidArgument(c, v, 1, "list")
		}
		return invalidArgument(c, v, 1, "list or record")
	}
	defer discardArgCallables(c, v)
	state := callbackProgress(c)
	length := collectionLength(v[1])
	if record && state.Fields == nil {
		state.Fields = make([]core.RecordField, 0, length)
	}
	for state.Index < length {
		item, key := collectionItem(v[1], state.Index)
		effects, paths := len(c.Effects), len(c.WritePaths)
		result := c.CallEachAt(*callback, []core.Value{item}, key, state.Index)
		if result.Waiting {
			suspendCallback(c, state)
			return result
		}
		if result.Diagnostic.Code != "" {
			discardCallback(c, state)
			return result
		}
		if flatten {
			if result.Value.Kind != core.List {
				d := c.InvalidOperation("callback must return list; got " + core.KindName(result.Value.Kind))
				// No callback-result ownership transfers on this rejection.
				c.DiscardCallables(&result.Value)
				result.Value.Free(c.Run)
				discardCallback(c, state)
				return d
			}
			for j := range result.Value.List {
				state.Values = append(state.Values, result.Value.List[j].Clone(c.Run))
			}
			result.Value.Free(c.Run)
		} else if record {
			state.Fields = append(state.Fields, core.RecordField{Key: strings.Clone(key.Text), Value: result.Value})
		} else {
			state.appendItem(c, result.Value, length)
		}
		rememberCallbackEffects(c, state, effects, paths)
		state.Index++
	}
	if record {
		return eval.Result{Value: finishRecordCallback(c, state)}
	}
	return eval.Result{Value: finishCallback(c, state)}
}
func opFilter(c *eval.Context, s any, v []core.Value) eval.Result    { return filter(c, s, v, false) }
func opFilterOut(c *eval.Context, s any, v []core.Value) eval.Result { return filter(c, s, v, true) }
func freeOptionalCallable(c *eval.Context, callback *core.Value) {
	if callback != nil {
		c.FreeCallable(callback)
	}
}
func filter(c *eval.Context, s any, v []core.Value, invert bool) eval.Result {
	_ = s
	defer discardArgCallables(c, v)
	var callback *core.Value
	var target *core.Value
	record := v[1].Kind == core.Record
	if record && !validRecord(v[1]) {
		return invalidArgument(c, v, 1, "record with unique keys")
	}
	if v[1].Kind != core.List && !record {
		return invalidArgument(c, v, 1, "list or record")
	}
	if v[0].Kind == core.Callable {
		callback = &v[0]
	} else {
		target = &v[0]
		if _, ok := compareEq(*target, *target); !ok {
			return invalidArgument(c, v, 0, "equality-comparable value")
		}
	}
	state := callbackProgress(c)
	length := collectionLength(v[1])
	for state.Index < length {
		item, key := collectionItem(v[1], state.Index)
		var keep bool
		if target != nil {
			var ok bool
			keep, ok = compareEq(item, *target)
			if !ok {
				result := equalityFailure(c, item, *target)
				discardCallback(c, state)
				discardArgCallables(c, v)
				return result
			}
		} else {
			effects, paths := len(c.Effects), len(c.WritePaths)
			result := c.CallEachAt(*callback, []core.Value{item}, key, state.Index)
			if result.Waiting {
				suspendCallback(c, state)
				freeOptionalCallable(c, callback)
				return result
			}
			if result.Diagnostic.Code != "" {
				discardCallback(c, state)
				freeOptionalCallable(c, callback)
				return result
			}
			keep = truth(result.Value)
			// The truth result is discarded, including nested callable leaves.
			c.FreeCallable(&result.Value)
			result.Value.Free(c.Run)
			rememberCallbackEffects(c, state, effects, paths)
		}
		if keep != invert {
			if record {
				state.Fields = append(state.Fields, core.RecordField{Key: strings.Clone(key.Text), Value: c.BorrowValue(item)})
			} else {
				state.appendItem(c, c.BorrowValue(item), 0)
			}
		}
		state.Index++
	}
	var value core.Value
	if record {
		value = finishRecordCallback(c, state)
	} else {
		value = finishCallback(c, state)
	}
	freeOptionalCallable(c, callback)
	return eval.Result{Value: value}
}
func opReduce(c *eval.Context, s any, v []core.Value) eval.Result {
	_ = s
	subject := len(v) - 1
	if v[0].Kind != core.Callable {
		return invalidArgument(c, v, 0, "callable")
	}
	if v[subject].Kind != core.List {
		return invalidArgument(c, v, subject, "list")
	}
	defer discardArgCallables(c, v)
	state := callbackProgress(c)
	if !state.HasAccumulator {
		state.HasAccumulator = true
		if len(v) == 3 {
			state.Accumulator = c.BorrowValue(v[1])
		} else if v[subject].ListLen() != 0 {
			state.Accumulator, state.Index = c.BorrowValue(v[subject].ListAt(0)), 1
		} else {
			state.Accumulator = core.Value{Kind: core.Nil}
		}
	}
	for state.Index < v[subject].ListLen() {
		args := []core.Value{state.Accumulator, v[subject].ListAt(state.Index)}
		effects, paths := len(c.Effects), len(c.WritePaths)
		result := c.CallEachAt(v[0], args, core.Value{Kind: core.Int, Int: int64(state.Index)}, state.Index)
		if result.Waiting {
			suspendCallback(c, state)
			return result
		}
		c.FreeCallable(&state.Accumulator)
		state.Accumulator.Free(c.Run)
		if result.Diagnostic.Code != "" {
			discardCallback(c, state)
			return result
		}
		state.Accumulator = result.Value
		rememberCallbackEffects(c, state, effects, paths)
		state.Index++
	}
	result := state.Accumulator.Clone(c.Run)
	state.Accumulator.Free(c.Run)
	state.HasAccumulator = false
	discardCallback(c, state)
	return eval.Result{Value: result}
}
func opConcat(c *eval.Context, s any, v []core.Value) eval.Result {
	_ = s
	length := 0
	for i := range v {
		if v[i].Kind == core.List {
			length += len(v[i].List)
		} else {
			length++
		}
	}
	out := make([]core.Value, 0, length)
	for i := range v {
		if v[i].Kind == core.List {
			for j := range v[i].List {
				out = append(out, v[i].List[j].Clone(c.Run))
			}
		} else {
			out = append(out, v[i].Clone(c.Run))
		}
	}
	return eval.Result{Value: core.Value{Kind: core.List, List: out}}
}
func opSlice(c *eval.Context, s any, v []core.Value) eval.Result {
	_ = s
	subject := len(v) - 1
	if v[0].Kind != core.Int {
		return invalidArgument(c, v, 0, "int")
	}
	if len(v) == 3 && v[1].Kind != core.Int {
		return invalidArgument(c, v, 1, "int")
	}
	length := 0
	if v[subject].Kind == core.List {
		length = len(v[subject].List)
	} else if v[subject].Kind == core.String {
		length = utf8.RuneCountInString(v[subject].Text)
	} else {
		return invalidArgument(c, v, subject, "list or string")
	}
	// Normalize and validate int64 values before pointer-width conversion.
	wideStart, wideEnd := v[0].Int, int64(length)
	if len(v) == 3 {
		wideEnd = v[1].Int
	}
	if wideStart < 0 {
		wideStart += int64(length)
	}
	if wideEnd < 0 {
		wideEnd += int64(length)
	}
	if wideStart < 0 || wideEnd < wideStart || wideEnd > int64(length) {
		discardArgCallables(c, v)
		return c.InvalidOperation("slice bounds must satisfy 0 <= start <= end <= length after resolving negative indices")
	}
	start, end := int(wideStart), int(wideEnd)
	if v[subject].Kind == core.List {
		for i := range v[subject].List {
			if i < start || i >= end {
				c.FreeCallable(&v[subject].List[i])
			}
		}
		return eval.Result{Value: core.NewList(c.Run, v[subject].List[start:end])}
	}
	return eval.Result{Value: core.NewString(c.Run, v[subject].Text[runeOffset(v[subject].Text, start):runeOffset(v[subject].Text, end)])}
}
func compare(left core.Value, right core.Value) int {
	if left.Kind != right.Kind {
		return 2
	}
	if left.Kind == core.Nil {
		return 0
	}
	if left.Kind == core.Bool {
		if left.Bool == right.Bool {
			return 0
		}
		if !left.Bool {
			return -1
		}
		return 1
	}
	if left.Kind == core.Int {
		if left.Int < right.Int {
			return -1
		}
		if left.Int > right.Int {
			return 1
		}
		return 0
	}
	if left.Kind == core.Float {
		if left.Float < right.Float {
			return -1
		}
		if left.Float > right.Float {
			return 1
		}
		return 0
	}
	if left.Kind == core.String {
		return strings.Compare(left.Text, right.Text)
	}
	return 2
}
func opSorted(c *eval.Context, s any, v []core.Value) eval.Result {
	_ = s
	if v[0].Kind != core.List {
		return invalidArgument(c, v, 0, "list")
	}
	out := core.NewList(c.Run, v[0].List)
	for i := 1; i < len(out.List); i++ {
		for j := i; j > 0; j-- {
			order := compare(out.List[j-1], out.List[j])
			if order == 2 {
				out.Free(c.Run)
				discardArgCallables(c, v)
				return c.InvalidOperation("argument 1 must contain comparable values of the same kind (nil, bool, int, float, or string)")
			}
			if order <= 0 {
				break
			}
			out.List[j-1], out.List[j] = out.List[j], out.List[j-1]
		}
	}
	return eval.Result{Value: out}
}
func opUnique(c *eval.Context, s any, v []core.Value) eval.Result {
	_ = s
	if v[0].Kind != core.List {
		return invalidArgument(c, v, 0, "list")
	}
	var out []core.Value
	for i := range v[0].List {
		found := false
		for j := range out {
			order := compare(out[j], v[0].List[i])
			if order == 2 {
				freeValues(c, out)
				discardArgCallables(c, v)
				return c.InvalidOperation("argument 1 must contain comparable values of the same kind (nil, bool, int, float, or string)")
			}
			if order == 0 {
				found = true
				break
			}
		}
		if !found {
			out = append(out, v[0].List[i].Clone(c.Run))
		}
	}
	result := core.NewList(c.Run, out)
	freeValues(c, out)
	return eval.Result{Value: result}
}
