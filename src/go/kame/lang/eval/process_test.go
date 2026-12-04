package eval

import (
	"kame/core"
	"kame/internal/mem"
	"testing"
)

func TestAppendArgumentRetainsToolNameOnlyForCommandHead(t *testing.T) {
	a := mem.System
	tool := core.NewString(a, "/bin/example").WithToolName("example")
	clone := tool.Clone(a)
	tool.Free(a)

	state := captureState{Alloc: a}
	if !appendArgument(&state, clone) || !appendArgument(&state, clone) {
		t.Fatal("could not capture resolved tool as an argument")
	}
	clone.Free(a)
	if got := state.Argv[0].ToolName(); got != "example" {
		t.Errorf("command head tool name = %q, want example", got)
	}
	if got := state.Argv[1].ToolName(); got != "" {
		t.Errorf("non-head argument retained tool name %q", got)
	}
}
