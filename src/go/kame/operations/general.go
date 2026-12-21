package operations

import (
	"kame/core"
	json "kame/internal/jsonstream"
	"kame/internal/mem"
	"kame/lang/eval"

	"strconv"
	"strings"
	"unicode/utf8"
)

func opNot(c *eval.Context, s any, v []core.Value) eval.Result {
	_, _ = c, s
	value := !truth(v[0])
	discardArgCallables(c, v)
	return eval.Result{Value: core.Value{Kind: core.Bool, Bool: value}}
}
func opBool(c *eval.Context, s any, v []core.Value) eval.Result {
	_, _ = c, s
	value := truth(v[0])
	discardArgCallables(c, v)
	return eval.Result{Value: core.Value{Kind: core.Bool, Bool: value}}
}

func opStr(c *eval.Context, s any, v []core.Value) eval.Result {
	_ = s
	b := strings.Builder{}
	defer b.Reset()
	for i := range v {
		kind := v[i].Kind
		if kind != core.Nil && kind != core.Bool && kind != core.Int && kind != core.Float && kind != core.Symbol && !v[i].IsPathText() {
			return invalidArgument(c, v, i, "textual scalar (nil, bool, int, float, string, symbol, or path); use json for collections")
		}
		if v[i].IsPathText() || kind == core.Symbol {
			b.WriteString(v[i].Text)
			continue
		}
		value, ok := stringValue(c.Run, v[i], false)
		if !ok {
			return invalidArgument(c, v, i, "textual scalar")
		}
		b.WriteString(value)
		mem.FreeString(c.Run, value)
	}
	return eval.Result{Value: core.Value{Kind: core.String, Text: b.String()}}
}

func containsPath(value core.Value) bool {
	switch value.Kind {
	case core.Path:
		return true
	case core.List:
		for i := 0; i < value.ListLen(); i++ {
			if containsPath(value.ListAt(i)) {
				return true
			}
		}
	case core.Record:
		for i := range value.Record {
			if containsPath(value.Record[i].Value) {
				return true
			}
		}
	}
	return false
}

func opJSON(c *eval.Context, s any, v []core.Value) eval.Result {
	_ = s
	var b strings.Builder
	e := json.NewEncoder(&b)
	ok := core.EncodeValueJSON(c.Run, &e, v[0])
	e.Flush()
	if !ok || e.Err() != nil {
		if v[0].Kind == core.Path {
			return invalidArgument(c, v, 0, eval.ExpectJSON)
		}
		if v[0].Kind == core.List {
			for i := 0; i < v[0].ListLen(); i++ {
				if v[0].ListAt(i).Kind == core.Path {
					discardArgCallables(c, v)
					return c.InvalidElement(0, i, eval.ExpectJSON, core.Path)
				}
			}
		}
		nestedPath := containsPath(v[0])
		result := invalidArgument(c, v, 0, eval.ExpectJSON+" without paths, bytes, nonfinite numbers, patterns, resources, or callables")
		if nestedPath {
			c.AddTip(&result, "Convert nested paths to text with str before encoding.")
		}
		return result
	}
	return eval.Result{Value: core.Value{Kind: core.String, Text: b.String()}}
}

func stringValue(a mem.Allocator, v core.Value, quoted bool) (string, bool) {
	b := strings.Builder{}
	defer b.Reset()
	if v.Kind == core.Nil {
		b.WriteString("nil")
	} else if v.Kind == core.Bool {
		if v.Bool {
			b.WriteString("true")
		} else {
			b.WriteString("false")
		}
	} else if v.Kind == core.Int {

		b.WriteString(strconv.FormatInt(v.Int, 10))
	} else if v.Kind == core.Float {

		b.WriteString(strconv.FormatFloat(v.Float, 'g', -1, 64))
	} else if v.Kind == core.Symbol {
		if quoted {
			b.WriteByte(':')
		}
		b.WriteString(v.Text)
	} else if v.IsPathText() {
		if quoted {
			quote(&b, v.Text)
		} else {
			b.WriteString(v.Text)
		}
	} else if v.Kind == core.Pattern {
		if quoted {
			quote(&b, v.Text)
		} else {
			b.WriteString(v.Text)
		}
	} else if v.Kind == core.List {
		b.WriteByte('[')
		for i := range v.List {
			if i != 0 {
				b.WriteByte(',')
			}
			item, ok := stringValue(a, v.List[i], true)
			if !ok {
				return "", false
			}
			b.WriteString(item)
			mem.FreeString(a, item)
		}
		b.WriteByte(']')
	} else if v.Kind == core.Record {
		b.WriteByte('{')
		for i := 0; i < len(v.Record); i++ {
			selected := -1
			for j := range v.Record {
				rank := 0
				for k := range v.Record {
					order := strings.Compare(v.Record[k].Key, v.Record[j].Key)
					if order < 0 || (order == 0 && k < j) {
						rank++
					}
				}
				if rank == i {
					selected = j
					break
				}
			}
			if i != 0 {
				b.WriteByte(',')
			}
			quote(&b, v.Record[selected].Key)
			b.WriteByte(':')
			item, ok := stringValue(a, v.Record[selected].Value, true)
			if !ok {
				return "", false
			}
			b.WriteString(item)
			mem.FreeString(a, item)
		}
		b.WriteByte('}')
	} else {
		return "", false
	}
	return strings.Clone(b.String()), true
}

func quote(b *strings.Builder, value string) {
	b.WriteByte('"')
	for i := 0; i < len(value); i++ {
		if value[i] == '"' || value[i] == '\\' {
			b.WriteByte('\\')
		}
		if value[i] == '\n' {
			b.WriteString("\\n")
		} else if value[i] == '\r' {
			b.WriteString("\\r")
		} else if value[i] == '\t' {
			b.WriteString("\\t")
		} else {
			b.WriteByte(value[i])
		}
	}
	b.WriteByte('"')
}

func opCount(c *eval.Context, s any, v []core.Value) eval.Result {
	_, _ = c, s
	n := 0
	if v[0].Kind == core.String {
		n = utf8.RuneCountInString(v[0].Text)
	} else if v[0].Kind == core.Bytes {
		n = len(v[0].Bytes)
	} else if v[0].Kind == core.List {
		n = v[0].ListLen()
	} else if v[0].Kind == core.Record {
		n = len(v[0].Record)
	} else {
		return invalidArgument(c, v, 0, "string, bytes, list, or record")
	}
	discardArgCallables(c, v)
	return eval.Result{Value: core.Value{Kind: core.Int, Int: int64(n)}}
}

// opGet selects a record value by a computed string key. The selected value
// transfers callable ownership; discarded fields/defaults release theirs.
func opGet(c *eval.Context, s any, v []core.Value) eval.Result {
	_ = s
	record := len(v) - 1
	if v[record].Kind == core.Module {
		if v[0].Kind != core.String {
			return invalidArgument(c, v, 0, eval.ExpectString)
		}
		selected := c.ModuleField(v[record], v[0].Text, c.Span)
		if selected.Found {
			if !selected.Result.Waiting && len(v) == 3 {
				c.FreeCallable(&v[1])
			}
			return selected.Result
		}
		if len(v) == 3 {
			return eval.Result{Value: v[1].Clone(c.Run)}
		}
		return eval.Result{Value: core.Value{Kind: core.Nil}}
	}
	if v[record].Kind != core.Record {
		return invalidArgument(c, v, record, "record")
	}
	if v[0].Kind != core.String {
		return invalidArgument(c, v, 0, eval.ExpectString)
	}
	selected := -1
	for i := range v[record].Record {
		if v[record].Record[i].Key == v[0].Text {
			selected = i
			break
		}
	}
	result := core.Value{Kind: core.Nil}
	for i := range v[record].Record {
		if i == selected {
			result = v[record].Record[i].Value.Clone(c.Run)
		} else {
			c.FreeCallable(&v[record].Record[i].Value)
		}
	}
	if len(v) == 3 {
		if selected < 0 {
			result = v[1].Clone(c.Run)
		} else {
			c.FreeCallable(&v[1])
		}
	}
	return eval.Result{Value: result}
}

func opFirst(c *eval.Context, s any, v []core.Value) eval.Result {
	if v[0].Kind != core.List && v[0].Kind != core.String {
		return invalidArgument(c, v, 0, "list or string")
	}
	return opNth(c, s, []core.Value{{Kind: core.Int}, v[0]})
}
func opNth(c *eval.Context, s any, v []core.Value) eval.Result {
	_ = s
	if v[0].Kind != core.Int {
		return invalidArgument(c, v, 0, "int")
	}
	// Validate in the value's int64 width before narrowing on 32-bit targets.
	length := 0
	if v[1].Kind == core.List {
		length = v[1].ListLen()
	} else if v[1].Kind == core.String {
		length = utf8.RuneCountInString(v[1].Text)
	} else {
		return invalidArgument(c, v, 1, "list or string")
	}
	wideIndex := v[0].Int
	if wideIndex < -int64(length) || wideIndex >= int64(length) {
		c.FreeCallable(&v[1])
		return eval.Result{Value: core.Value{Kind: core.Nil}}
	}
	index := int(wideIndex)
	if index < 0 {
		index += length
	}
	if v[1].Kind == core.List {
		item := v[1].ListAt(index)
		result := item.Clone(c.Run)
		for i := range v[1].List {
			if i != index {
				c.FreeCallable(&v[1].List[i])
			}
		}
		return eval.Result{Value: result}
	}
	start, end := runeOffset(v[1].Text, index), runeOffset(v[1].Text, index+1)
	if start < 0 || end < 0 {
		return eval.Result{Value: core.Value{Kind: core.Nil}}
	}
	return eval.Result{Value: core.NewString(c.Run, v[1].Text[start:end])}
}
func runeOffset(text string, index int) int {
	if index < 0 {
		return -1
	}
	offset := 0
	for i := 0; i < index; i++ {
		if offset == len(text) {
			return -1
		}
		_, width := utf8.DecodeRuneInString(text[offset:])
		offset += width
	}
	return offset
}
func opApply(c *eval.Context, s any, v []core.Value) eval.Result {
	_ = s
	if v[0].Kind == core.Callable && v[1].Kind == core.List {
		result := c.Call(v[0], v[1].List)
		discardArgCallables(c, v)
		return result
	}
	if v[0].Kind == core.Callable {
		return invalidArgument(c, v, 1, "list")
	}
	return invalidArgument(c, v, 0, "callable")
}

func opList(c *eval.Context, s any, v []core.Value) eval.Result {
	_ = s
	return eval.Result{Value: core.NewList(c.Run, v)}
}
func opNop(c *eval.Context, s any, v []core.Value) eval.Result {
	_ = s
	if len(v) == 0 {
		return eval.Result{Value: core.Value{Kind: core.Nil}}
	}
	for i := 0; i < len(v)-1; i++ {
		c.FreeCallable(&v[i])
	}
	return eval.Result{Value: v[len(v)-1].Clone(c.Run)}
}
