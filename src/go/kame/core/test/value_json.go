package corecheck

import (
	"encoding/json"
	"kame/core"
	"kame/internal/mem"
	"kame/internal/testing"
	"math"
)

func TestValueJSONStrictKindsOrderingAndEscapes(t *testing.T) {
	a := t.Allocator()
	var value core.Value
	core.ParseJSON(a, []byte(`{"z":null,"a":[true,"\u0001\n\"\\"]}`), &value)
	var data []byte
	if !core.ValueJSON(a, value, &data) || string(data) != `{"a":[true,"\u0001\n\"\\"],"z":null}` {
		t.Error("JSON key order or control escaping failed")
	}
	mem.FreeSlice(nil, data)
	value.Free(a)
	invalidUTF8 := []byte{0xff}
	values := []core.Value{{Kind: core.Bytes, Bytes: []byte("text")}, {Kind: core.Float, Float: math.Inf(1)}, {Kind: core.Float, Float: math.Inf(-1)}, {Kind: core.Float, Float: math.NaN()}, {Kind: core.String, Text: string(invalidUTF8)}}
	for i := range values {
		data = nil
		if core.ValueJSON(a, values[i], &data) {
			t.Error("non-JSON value accepted")
			mem.FreeSlice(nil, data)
		}
		nested := core.NewList(a, []core.Value{values[i]})
		data = nil
		if core.ValueJSON(a, nested, &data) {
			t.Error("nested non-JSON value accepted")
			mem.FreeSlice(nil, data)
		}
		nested.Free(a)
	}
}

func TestPresentationValueJSONPolicy(t *testing.T) {
	a := t.Allocator()
	invalid := []byte{0xff}
	values := []core.Value{
		{Kind: core.String, Text: string(invalid)},
		{Kind: core.Record, Record: []core.RecordField{{Key: string(invalid), Value: core.Value{Kind: core.Int, Int: 1}}}},
		{Kind: core.Bytes, Bytes: []byte("text")},
	}
	want := []string{`"�"`, `{"�":1}`, `"text"`}
	for i := range values {
		var data []byte
		if core.ValueJSON(a, values[i], &data) {
			t.Error("strict JSON accepted presentation-only data")
		}
		mem.FreeSlice(nil, data)
		data = nil
		if !core.PresentationValueJSON(a, values[i], &data) || !json.Valid(data) || string(data) != want[i] {
			t.Errorf("presentation JSON = %q, want %s", data, want[i])
		}
		mem.FreeSlice(nil, data)
	}
}

func TestPresentationValueJSONEncodesNativeValues(t *testing.T) {
	a := t.Allocator()
	cases := make([]string, 22)
	cases[0], cases[1] = `null`, `null`
	cases[2], cases[3] = `true`, `true`
	cases[4], cases[5] = `false`, `false`
	cases[6], cases[7] = `-42`, `-42`
	cases[8], cases[9] = `1.5`, `1.5`
	cases[10], cases[11] = `"hello"`, `"hello"`
	cases[12], cases[13] = `["alpha","beta","gamma"]`, `["alpha","beta","gamma"]`
	cases[14], cases[15] = `{"name":"value","count":2}`, `{"name":"value","count":2}`
	cases[16], cases[17] = `{"status":0,"stdout":"hi","stderr":"","signal":0}`, `{"status":0,"stdout":"hi","stderr":"","signal":0}`
	cases[18], cases[19] = `[]`, `[]`
	cases[20], cases[21] = `{}`, `{}`
	for i := 0; i < len(cases); i += 2 {
		var value core.Value
		if !core.ParseJSON(a, []byte(cases[i]), &value) {
			t.Error("valid JSON rejected: " + cases[i])
			continue
		}
		var data []byte
		ok := core.PresentationValueJSON(a, value, &data)
		value.Free(a)
		if !ok {
			t.Error("JSON-native value rejected: " + cases[i])
			continue
		}
		if string(data) != cases[i+1] {
			t.Error("cat JSON differs for " + cases[i] + ": got " + string(data))
		}
		mem.FreeSlice(a, data)
	}
	mem.FreeSlice(nil, cases)
}

func TestPresentationValueJSONRejectsNonNativeValues(t *testing.T) {
	a := t.Allocator()
	pattern := core.NewPattern(a, "{name:*}")
	var data []byte
	if core.PresentationValueJSON(a, pattern, &data) {
		t.Error("pattern value accepted as JSON")
		mem.FreeSlice(a, data)
	}
	pattern.Free(a)
	resource := core.NewResource(a, core.ResourceFile, "./input")
	if core.PresentationValueJSON(a, resource, &data) {
		t.Error("resource value accepted as JSON")
		mem.FreeSlice(a, data)
	}
	resource.Free(a)
	if core.PresentationValueJSON(a, core.Value{Kind: core.Callable}, &data) {
		t.Error("callable value accepted as JSON")
		mem.FreeSlice(a, data)
	}
	if core.PresentationValueJSON(a, core.Value{Kind: core.Process}, &data) {
		t.Error("process value accepted as JSON")
		mem.FreeSlice(a, data)
	}
	binary := core.NewBytes(a, []byte{0xff, 0xfe})
	if core.PresentationValueJSON(a, binary, &data) {
		t.Error("binary bytes accepted as JSON")
		mem.FreeSlice(a, data)
	}
	binary.Free(a)
	items := make([]core.Value, 1)
	items[0] = core.NewPattern(a, "{name:*}")
	nested := core.NewList(a, items)
	items[0].Free(a)
	mem.FreeSlice(nil, items)
	if core.PresentationValueJSON(a, nested, &data) {
		t.Error("nested pattern accepted as JSON")
		mem.FreeSlice(a, data)
	}
	nested.Free(a)
}
