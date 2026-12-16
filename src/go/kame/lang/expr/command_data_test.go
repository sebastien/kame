package expr

import (
	"kame/internal/mem"
	"kame/lang/source"
	"testing"
)

func TestCloneCommandData(t *testing.T) {
	a := mem.System
	s := source.New(a, "command", `echo "a b" && echo $(echo ok)`)
	parsed := ParseCommandPrefix(a, s, 0)
	if len(parsed.Diagnostics) != 0 || parsed.Expr.Kind != CommandList {
		t.Fatalf("parse: %v", parsed.Diagnostics)
	}
	SetCommandChannels(a, parsed.Expr, []string{"output"})
	want := Format(a, parsed.Expr)
	clone := Clone(a, parsed.Expr)
	defer Free(a, clone)
	parsed.Expr.CommandOps[0].Text = "||"
	parsed.Expr.Items[0].Channels[0] = "changed"
	Free(a, parsed.Expr)
	s.Free(a)
	if Format(a, clone) != want || clone.Items[0].Channels[0] != "output" {
		t.Fatal("clone lost command syntax or shared mutable metadata")
	}
}
