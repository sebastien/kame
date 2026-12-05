package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestKameCompletionDetection(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(self, link); err != nil {
		t.Fatal(err)
	}
	if protocol, path := liveCompletionCommand(link, selfCompletionExecutable(link), nil); protocol != "cobra" || path != self {
		t.Errorf("self protocol = %q, executable = %q", protocol, path)
	}
}

func TestKameDoesNotQueueASpec(t *testing.T) {
	ctx := completionFixture(t)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(self, filepath.Join(ctx.Path, "kame")); err != nil {
		t.Fatal(err)
	}
	ctx.Specs = specStore(t.TempDir())
	if hint := optionHint("kame --", ctx); hint != "" {
		t.Errorf("kame option hint = %q", hint)
	}
	if _, queued := ctx.Specs.refreshed["kame"]; queued {
		t.Errorf("completion queued a static kame spec")
	}
}
