package core

import (
	json "kame/internal/jsonstream"
	"kame/internal/mem"

	"strings"
	"unicode/utf8"
)

type valueJSONMode uint8

const (
	jsonNative valueJSONMode = iota
	jsonPresentation
	jsonLiteral
	jsonPathText
)

// PresentationValueJSON encodes values for human-facing output. Unlike ValueJSON,
// it preserves record order, accepts UTF-8 bytes as strings, and replaces invalid
// UTF-8 in strings and field names. Failure leaves out unchanged.
func PresentationValueJSON(a mem.Allocator, value Value, out *[]byte) bool {
	return valueJSON(a, value, out, jsonPresentation)
}

// ValueJSON encodes JSON-native values only, with lexical record key order.
func ValueJSON(a mem.Allocator, value Value, out *[]byte) bool {
	return valueJSON(a, value, out, jsonNative)
}

// EncodeValueJSON writes a JSON-native value into an existing encoder.
func EncodeValueJSON(a mem.Allocator, e *json.Encoder, value Value) bool {
	return encodeValueJSON(a, e, value, 0, jsonNative)
}

// EncodePathTextJSON is EncodeValueJSON with paths written as their text.
func EncodePathTextJSON(a mem.Allocator, e *json.Encoder, value Value) bool {
	return encodeValueJSON(a, e, value, 0, jsonPathText)
}

// EncodeLiteralJSON writes configuration literals, tagging kinds that have no
// native JSON representation.
func EncodeLiteralJSON(a mem.Allocator, e *json.Encoder, value Value) bool {
	return encodeValueJSON(a, e, value, 0, jsonLiteral)
}

func valueJSON(a mem.Allocator, value Value, out *[]byte, mode valueJSONMode) bool {
	var builder strings.Builder
	e := json.NewEncoder(&builder)
	if !encodeValueJSON(a, &e, value, 0, mode) {
		return false
	}
	e.Flush()
	if e.Err() != nil {
		return false
	}
	text := builder.String()
	data := mem.AllocSlice[byte](a, len(text), len(text))
	copy(data, text)
	*out = data
	return true
}

func encodeValueJSON(a mem.Allocator, e *json.Encoder, value Value, depth int, mode valueJSONMode) bool {
	var order []int
	defer mem.FreeSlice(nil, order)
	if depth >= 256 {
		return false
	}
	switch value.Kind {
	case Nil:
		e.Null()
	case Bool:
		e.Bool(value.Bool)
	case Int:
		e.Int(value.Int)
	case Float:
		if value.Float != value.Float {
			return false
		}
		if value.Float != 0 && value.Float/2 == value.Float {
			return false
		}
		if value.Float == 0 {
			e.Float(0)
		} else {
			e.Float(value.Float)
		}
	case String:
		text := value.Text
		if mode == jsonPresentation {
			text = strings.ToValidUTF8(text, "\uFFFD")
		} else if !utf8.ValidString(text) {
			return false
		}
		e.Str(text)
	case Symbol, Path:
		if value.Kind == Path && mode == jsonPathText && utf8.ValidString(value.Text) {
			e.Str(value.Text)
			return true
		}
		if mode != jsonLiteral || !utf8.ValidString(value.Text) {
			return false
		}
		e.BeginObject()
		e.Str("kind")
		e.Str(KindName(value.Kind))
		e.Str("data")
		e.Str(value.Text)
		e.EndObject()
	case Bytes:
		if mode != jsonPresentation || !utf8.Valid(value.Bytes) {
			return false
		}
		e.Str(string(value.Bytes))
	case List:
		e.BeginArray()
		for i, n := 0, value.ListLen(); i < n; i++ {
			if !encodeValueJSON(a, e, value.ListAt(i), depth+1, mode) {
				return false
			}
		}
		e.EndArray()
	case Record:
		order = make([]int, len(value.Record))
		for i := range order {
			order[i] = i
			if mode != jsonPresentation {
				for j := i; j > 0 && value.Record[order[j]].Key < value.Record[order[j-1]].Key; j-- {
					order[j], order[j-1] = order[j-1], order[j]
				}
			}
		}
		e.BeginObject()
		for _, i := range order {
			key := value.Record[i].Key
			if mode == jsonPresentation {
				key = strings.ToValidUTF8(key, "\uFFFD")
			} else if !utf8.ValidString(key) {
				return false
			}
			e.Str(key)
			if !encodeValueJSON(a, e, value.Record[i].Value, depth+1, mode) {
				return false
			}
		}
		e.EndObject()
	default:
		return false
	}
	return true
}
