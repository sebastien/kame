package core

import (
	"bytes"
	"kame/internal/mem"
	"testing"
)

func TestPackedJSONMatchesOrdinaryList(t *testing.T) {
	a := mem.System
	packed := PackedStrings([]string{"", "a\nb", `"`, "é"})
	ordinary := packed.CloneOwned(a)
	defer ordinary.Free(a)
	defer packed.Free(a)
	var got, want []byte
	if !ValueJSON(a, packed, &got) || !ValueJSON(a, ordinary, &want) || !bytes.Equal(got, want) {
		t.Fatalf("packed JSON %q, want %q", got, want)
	}
	if !bytes.Equal(PluginValueJSON(a, packed), PluginValueJSON(a, ordinary)) {
		t.Fatal("packed plugin JSON differs from ordinary list")
	}
}

func TestPackedStringsOwnershipAndIdentity(t *testing.T) {
	a := mem.System
	v := PackedStrings([]string{"a", "", "c"})
	v.Share(a)
	alias := v.Clone(a)
	owned := v.CloneOwned(a)
	if !ValueSignature(v).Equal(ValueSignature(owned)) || len(owned.List) != 3 {
		t.Fatal("packed and ordinary lists have different contents")
	}
	alias.Unshare(a)
	alias.List[0].Text = "changed"
	if v.ListAt(0).Text != "a" || owned.List[0].Text != "a" || v.Shared.References != 1 {
		t.Fatal("expanding an alias changed the original")
	}
	alias.Free(a)
	v.Free(a)
	owned.Free(a)
}

func TestPackedScalarTransitions(t *testing.T) {
	items := []Value{
		{Kind: Int, Int: 1<<63 - 1}, {Kind: Float, Float: -0.25},
		{Kind: Bool, Bool: true}, {Kind: Nil}, {Kind: String, Text: "x"},
	}
	tool := NewString(mem.System, "bin").WithToolName("tool")
	defer tool.Free(mem.System)
	for start := range items {
		var list PackedList
		for i := range items {
			if !list.Append(items[(start+i)%len(items)], 0) {
				t.Fatal("rejected scalar")
			}
		}
		if list.Append(tool, 0) || list.Len() != len(items) {
			t.Fatal("packing would discard tool metadata")
		}
		for i := range items {
			want := items[(start+i)%len(items)]
			if !ValueSignature(want).Equal(ValueSignature(list.At(i))) {
				t.Fatalf("start=%d item=%d changed after widening", start, i)
			}
		}
	}
}

func TestMixedValuePayloadsSurviveClone(t *testing.T) {
	a := mem.System
	releases := 0
	module := &ModuleRef{Handle: "module"}
	values := Value{Kind: List, List: []Value{
		NewString(a, "/bin/tool").WithToolName("tool"),
		NewPathWithGlob(a, "a*", `a\*`),
		NewResource(a, ResourceFile, "file"),
		{Kind: Module, Handle: module},
		NewStream("cursor", func() { releases++ }),
	}}
	clone := values.CloneOwned(a)
	values.Free(a)
	items := clone.List
	if releases != 0 || items[4].Stream().State != "cursor" || items[3].Module() != module ||
		items[2].Resource() != (ResourceKey{Kind: ResourceFile, Name: "file"}) ||
		items[1].GlobPattern() != `a\*` || items[0].ToolName() != "tool" {
		t.Fatal("clone lost metadata or prematurely released a stream")
	}
	clone.Free(a)
	if releases != 1 {
		t.Fatalf("stream released %d times", releases)
	}
}
