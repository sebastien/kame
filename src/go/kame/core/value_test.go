package core

import (
	"kame/internal/mem"
	"testing"
)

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
