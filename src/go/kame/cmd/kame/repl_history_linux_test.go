//go:build linux

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNativeInteractiveHistoryScopesAndPrivacy(t *testing.T) {
	binary := nativeCLIBinary(t)
	h, root := historyFixture(t)
	h.now = time.Now
	a, b := filepath.Join(root, "a"), filepath.Join(root, "b")
	for _, dir := range []string{a, b} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	h.refresh(a)
	h.record("echo scope-local")
	h.refresh(b)
	h.record("echo scope-other")
	s := startTerminalSession(t, binary, a, []string{"KASH_HISTORY=" + h.path}, "do", "run", "-i")
	s.waitReading()
	s.send("\x1b[A")
	if frame := s.redraw(); !strings.Contains(frame, "scope-local") || strings.Contains(frame, "scope-other") {
		t.Fatal("terminal local recall crossed scopes")
	}
	s.send("\x18h")
	if frame := s.redraw(); !strings.Contains(frame, "scope-local") {
		t.Fatal("toggle erased the input buffer")
	}
	s.send("\x01\x0b\x1b[A")
	if frame := s.redraw(); !strings.Contains(frame, "scope-other") {
		t.Fatal("terminal global recall did not include the other scope")
	}
	s.send("\x03")
	s.waitFor("^C")
	s.send("TOKEN=terminal-secret\r")
	s.waitFor("TOKEN=terminal-secret")
	s.waitReading()
	s.send(" echo private-leading-space\r")
	s.waitFor("private-leading-space")
	s.waitReading()
	s.send("printf '%s%s\\n' history- barrier\r")
	s.waitFor("history-barrier")
	s.waitReading()
	data, err := os.ReadFile(h.path)
	if err != nil || strings.Contains(string(data), "terminal-secret") || strings.Contains(string(data), "private-leading-space") {
		t.Fatal("terminal submission persisted a rejected entry")
	}
	s.send("history clear global\r")
	s.waitFor("history clear global")
	s.waitReading()
	s.send("\x1b[A")
	frame := s.redraw()
	if strings.Contains(frame, "scope-local") || strings.Contains(frame, "scope-other") || strings.Contains(frame, "terminal-secret") {
		t.Fatal("deleted or rejected entry returned from terminal history")
	}
	s.finish()
	data, err = os.ReadFile(h.path)
	if err != nil || string(data) != historyHeader {
		t.Fatal("clear did not leave an empty versioned history store")
	}
}

func TestNativeInteractiveHistoryRecordsOnlySubmittedEntries(t *testing.T) {
	h, root := historyFixture(t)
	init := filepath.Join(root, "init.kash")
	nativeCLIWrite(t, init, "echo startup-marker\ndef kash-prompt info = \"prompt-marker> \"\n")
	s := startTerminalSession(t, nativeCLIBinary(t), root, []string{"KASH_INIT=" + init, "KASH_HISTORY=" + h.path}, "do", "run", "-i")
	s.waitFor("startup-marker")
	s.waitFor("prompt-marker> ")
	s.waitReading()
	s.send("echo interrupted-marker")
	if frame := s.redraw(); !strings.Contains(frame, "interrupted-marker") {
		t.Fatalf("interrupted input was missing before Ctrl-C: %q", frame)
	}
	s.send("\x03")
	s.waitFor("^C")
	s.waitReading()
	before := len(s.raw())
	s.send("history -g\r")
	s.waitReadingAfterSubmission(before)
	s.send("printf '%s%s\\n' kept- entry\r")
	s.waitFor("kept-entry")
	if status := s.finish(); status != 0 {
		t.Fatalf("interactive session exited %d: %q", status, s.text())
	}
	h.now = time.Now
	h.refresh(root)
	if len(h.entries) != 1 || h.entries[0].Text != "printf '%s%s\\n' kept- entry" {
		t.Fatalf("history contained entries besides the submitted command: %+v", h.entries)
	}
}

func TestNativeInteractiveHistoryPauseAndRedact(t *testing.T) {
	h, root := historyFixture(t)
	h.record("echo kept-before-pause")
	id := h.entries[0].ID
	s := startTerminalSession(t, nativeCLIBinary(t), root, []string{"KASH_HISTORY=" + h.path}, "do", "run", "-i")
	s.waitReading()
	submit := func(command string) {
		before := len(s.raw())
		s.send(command + "\r")
		s.waitReadingAfterSubmission(before)
	}
	submit("history off")
	s.waitFor("history: recording off")
	submit("echo unrecognized-private-value")
	submit("history")
	s.waitFor(id + `  "echo kept-before-pause"`)
	s.send("\x1b[A")
	if frame := s.redraw(); !strings.Contains(frame, "kept-before-pause") || strings.Contains(frame, "unrecognized-private-value") {
		t.Fatalf("paused history recall: %q", frame)
	}
	s.send("\x01\x0b")
	submit("history redact local " + id)
	s.send("\x1b[A")
	if frame := s.redraw(); strings.Contains(frame, "kept-before-pause") || strings.Contains(frame, "unrecognized-private-value") {
		t.Fatalf("redacted history recall: %q", frame)
	}
	submit("history on")
	s.waitFor("history: recording on")
	submit("echo kept-after-pause")
	s.finish()

	h.refresh(root)
	if len(h.entries) != 1 || h.entries[0].Text != "echo kept-after-pause" {
		t.Fatalf("unexpected entries after pause and redaction: %+v", h.entries)
	}
}

func TestNativeInteractiveHistoryPipeline(t *testing.T) {
	h, root := historyFixture(t)
	h.record("echo little-local")
	h.refresh(t.TempDir())
	h.record("echo little-global")
	s := startTerminalSession(t, nativeCLIBinary(t), root, []string{"KASH_HISTORY=" + h.path}, "do", "run", "-i")
	s.waitReading()
	check := func(command, marker string) string {
		before := len(s.raw())
		s.send(command + "\r")
		s.waitFor(marker)
		s.waitReadingAfterSubmission(before)
		output := string(s.raw()[before:])
		if !strings.Contains(output, marker) {
			t.Fatalf("%q did not emit %q: %q", command, marker, output)
		}
		return output
	}
	local := check("history | grep little", `"echo little-local"`)
	if strings.Contains(local, "little-global") || strings.Contains(local, "history: recording") {
		t.Fatalf("unexpected local pipeline output: %q", local)
	}
	check("history -g | grep little", `"echo little-global"`)
	local = check("history | grep little", `"echo little-local"`)
	if strings.Contains(local, "little-global") {
		t.Fatalf("global pipeline changed local recall: %q", local)
	}
	check("history off | grep little", "history stages only support listing")
	check("history", "history: recording on")
	s.send("def history ()\r  printf '%s-%s\\n' lexical history\r\r")
	s.waitReading()
	check("history | grep lexical", "lexical-history")
	s.finish()
}

func TestNativeInteractiveHistorySearchScope(t *testing.T) {
	t.Run("default", func(t *testing.T) { checkHistorySearchScope(t, "", "\x1bg") })
	t.Run("rebound", func(t *testing.T) {
		checkHistorySearchScope(t, "set keymap isearch\n\"\\ej\": kash-history-search-toggle\n", "\x1bj")
	})
}

func checkHistorySearchScope(t *testing.T, config, toggle string) {
	t.Helper()
	h, root := historyFixture(t)
	local, other := filepath.Join(root, "local"), filepath.Join(root, "other")
	for _, dir := range []string{local, other} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	h.refresh(other)
	h.record("echo needle-other")
	stamp := h.entries[0].Time.UTC().Format("2006-01-02 15:04:05 MST")
	h.refresh(local)
	h.record("echo needle-local")
	inputrc := filepath.Join(root, "inputrc")
	nativeCLIWrite(t, inputrc, config)
	s := startTerminalSession(t, nativeCLIBinary(t), local, []string{
		"KASH_HISTORY=" + h.path, "KASH_HISTORY_SCOPE=local", "INPUTRC=" + inputrc, "TZ=UTC",
	}, "do", "run", "-i")
	s.waitReading()
	check := func(keys, scope string, global bool) {
		t.Helper()
		before := s.size()
		s.send(keys)
		s.await(before, func(output string) bool {
			i := strings.LastIndex(output, "\x1b[?25l")
			if i < 0 || !strings.HasSuffix(output, "\x1b[?25h") {
				return false
			}
			frame := stripControls(output[i:])
			label := "history: " + scope + " (inc-search)"
			if !global {
				label += " (no matches)"
			}
			return strings.Contains(frame, label+": needle-other") &&
				strings.Contains(frame, stamp) == global &&
				strings.Contains(frame, "echo needle-other") == global &&
				strings.Contains(frame, "echo draft") != global
		})
	}
	check("echo draft\x12needle-other", "local+global", true)
	check(toggle, "global", true)
	check(toggle, "local+global", true)
	check(toggle, "global", true)
	before := s.size()
	s.send("\r")
	s.await(before, func(output string) bool {
		return strings.Contains(stripControls(output), "\nneedle-other\r\n")
	})
	if status := s.finish(); status != 0 {
		t.Fatalf("interactive session exited %d", status)
	}
}
