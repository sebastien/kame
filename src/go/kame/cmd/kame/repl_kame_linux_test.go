package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestKameNamedExecutableRequiresRegistration(t *testing.T) {
	ctx := completionFixture(t)
	script := filepath.Join(ctx.Path, "kame")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nprintf 'target\\tfrom kame\\n'\nprintf ':4\\n'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	ctx.Specs = specStore(t.TempDir())
	specWrite(t, ctx.Specs.specPath("kame"), `cmd "static"`)
	if got := liveTexts(ctx, script+" t"); slices.Contains(got, "target") {
		t.Fatalf("unregistered kame candidate: %q", got)
	}
	ctx.Specs.live[script] = "cobra"
	_, candidates := completionsAt("kame t", len("kame t"), ctx)
	if len(candidates) != 1 || candidates[0].Text != "target" || candidates[0].Description != "from kame" {
		t.Fatalf("live kame completion: %+v", candidates)
	}
}

func TestNativeKameLiveCompletion(t *testing.T) {
	binary := nativeCLIBinary(t)
	directory := t.TempDir()
	if err := os.Symlink(binary, filepath.Join(directory, "kame")); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(directory, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	nativeCLIWrite(t, filepath.Join(directory, "source-wrong.km"), "")
	nativeCLIWrite(t, filepath.Join(sub, "source-right.km"), "task target\n\ttrue\n")
	s := startTerminalSession(t, binary, directory, nil, "do", "run", "-i")
	s.waitReading()
	before := s.size()
	s.send("./kame -C sub -f source-\t")
	s.await(before, func(frame string) bool {
		return strings.Contains(stripControls(frame), "source-right.km")
	})
	before = s.size()
	s.send(" --entry=t\t")
	s.await(before, func(frame string) bool {
		return strings.Contains(stripControls(frame), "--entry=target")
	})
}

func TestNativeKameLiveCompletionFallsBack(t *testing.T) {
	binary := nativeCLIBinary(t)
	directory := t.TempDir()
	if err := os.Symlink(binary, filepath.Join(directory, "kame")); err != nil {
		t.Fatal(err)
	}
	nativeCLIWrite(t, filepath.Join(directory, "Kamefile"), "task [\n")
	cache := specStore(filepath.Join(directory, ".kash-cache", "kash", "completions"))
	specWrite(t, cache.specPath("kame"), "cmd \"do\" {\n    cmd \"list\" {\n        cmd \"cached-target\"\n    }\n}\n")
	s := startTerminalSession(t, binary, directory, nil, "do", "run", "-i")
	s.waitReading()
	before := s.size()
	s.send("./kame do list cache\t")
	s.await(before, func(frame string) bool {
		return strings.Contains(stripControls(frame), "cached-target")
	})
}
