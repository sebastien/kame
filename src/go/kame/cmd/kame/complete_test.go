package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func completionProject(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("Kamefile", "task default\n\ttouch ran\n\ntask test\n\ttouch ran\n\nrule ./out.txt =\n\t\"out\\n\"\n")
	write("other.km", "task alpha\n\ttouch ran\ntask beta\n\ttouch ran\n")
	return dir
}

func completionReply(t *testing.T, args ...string) ([]string, int) {
	t.Helper()
	var out bytes.Buffer
	if status := runComplete(args, &out); status != 0 {
		t.Fatalf("complete %q returned %d: %s", args, status, out.String())
	}
	var items []string
	directive := completionNoFile
	for _, line := range strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n") {
		if strings.HasPrefix(line, ":") {
			value, err := strconv.Atoi(line[1:])
			if err != nil {
				t.Fatalf("bad directive %q", line)
			}
			directive = value
			continue
		}
		text, _, _ := strings.Cut(line, "\t")
		items = append(items, text)
	}
	return items, directive
}

func requireCompletions(t *testing.T, items []string, want ...string) {
	t.Helper()
	for _, text := range want {
		if !slices.Contains(items, text) {
			t.Errorf("missing %q in %q", text, items)
		}
	}
}

func TestCompleteShellInterpreter(t *testing.T) {
	items, _ := completionReply(t, "do", "shell", "-l", "-")
	requireCompletions(t, items, "-l", "--login", "--interactive")
	if slices.Contains(items, "--lang") || slices.Contains(items, "--entry") {
		t.Fatalf("runner options leaked into shell: %v", items)
	}
	for _, source := range [][]string{{"script.kash"}, {"-lc", "echo hi"}, {"--file=script.kash"}} {
		args := append([]string{"do", "shell"}, source...)
		items, directive := completionReply(t, append(args, "--help", "--j")...)
		if len(items) != 0 || directive != completionDefault {
			t.Fatalf("interpreted script arguments as flags: %v %d", items, directive)
		}
	}
}

func TestCompleteKameTargets(t *testing.T) {
	dir := completionProject(t)
	t.Chdir(dir)
	items, directive := completionReply(t, "")
	requireCompletions(t, items, "do", "default", "test", "out.txt")
	if directive != completionNoFile {
		t.Errorf("primary directive = %d", directive)
	}

	items, _ = completionReply(t, "do", "cat", "-C", dir, "")
	requireCompletions(t, items, "default", "test", "out.txt")
	if slices.Contains(items, "do") {
		t.Errorf("cat completed a command word: %q", items)
	}

	items, _ = completionReply(t, "do", "cat", "-C", dir, "-f", "other.km", "")
	requireCompletions(t, items, "alpha", "beta")
	if slices.Contains(items, "default") {
		t.Errorf("selected source leaked default targets: %q", items)
	}

	items, _ = completionReply(t, "-C", dir, "-f", "other.km", "")
	requireCompletions(t, items, "alpha", "beta")
	if slices.Contains(items, "default") {
		t.Errorf("run source leaked default targets: %q", items)
	}

	items, _ = completionReply(t, "-C", dir, "other.km", "")
	requireCompletions(t, items, "alpha", "beta")

	items, _ = completionReply(t, "do", "run", "-C", dir, "-f", "other.km", "")
	requireCompletions(t, items, "alpha", "beta")

	items, _ = completionReply(t, "do", "cat", "-C", dir, "env/PORT=80", "")
	requireCompletions(t, items, "default", "test")

	items, _ = completionReply(t, "do", "list", "-C", dir, "")
	requireCompletions(t, items, "default", "test")

	items, _ = completionReply(t, "-C", dir, "o")
	if !slices.Equal(items, []string{"out.txt"}) {
		t.Errorf("optional ./ prefix: %q", items)
	}
	items, _ = completionReply(t, "-C", dir, "./")
	if !slices.Equal(items, []string{"./out.txt"}) {
		t.Errorf("explicit ./ prefix: %q", items)
	}
	if _, err := os.Stat(filepath.Join(dir, "ran")); !os.IsNotExist(err) {
		t.Errorf("completion ran a recipe")
	}
}

func TestCompleteKameGrammar(t *testing.T) {
	dir := completionProject(t)
	items, _ := completionReply(t, "-C", dir, "--o")
	if !slices.Equal(items, []string{"--output"}) {
		t.Errorf("long option prefix: %q", items)
	}

	items, _ = completionReply(t, "-C", dir, "--output", "")
	if !slices.Equal(items, []string{"ansi", "json", "text"}) {
		t.Errorf("option values: %q", items)
	}

	items, _ = completionReply(t, "-C", dir, "--output=j")
	if !slices.Equal(items, []string{"--output=json"}) {
		t.Errorf("attached option value: %q", items)
	}

	items, _ = completionReply(t, "--color", "never", "do", "")
	requireCompletions(t, items, "run", "cat", "list", "help")
	for _, words := range [][]string{{"-C", dir, "do", ""}, {"-C", dir, "--", "do", ""}} {
		items, _ := completionReply(t, words...)
		requireCompletions(t, items, "default")
		if slices.Contains(items, "list") || slices.Contains(items, "do") {
			t.Errorf("%q offered do grammar: %q", words, items)
		}
	}

	items, _ = completionReply(t, "do", "fmt", "-C", dir, "--lang", "")
	requireCompletions(t, items, "expr", "km", "kash", "template")

	items, _ = completionReply(t, "-C", dir, "--lang", "")
	requireCompletions(t, items, "expr", "km", "kash")
	if slices.Contains(items, "template") {
		t.Errorf("run language offered template: %q", items)
	}

	if _, directive := completionReply(t, "-C", dir, "-C", ""); directive != completionDirs {
		t.Errorf("directory directive = %d", directive)
	}
	if _, directive := completionReply(t, "do", "fmt", "-C", dir, ""); directive != completionDefault {
		t.Errorf("file directive = %d", directive)
	}

	items, _ = completionReply(t, "do", "tools", "-C", dir, "")
	if !slices.Equal(items, []string{"check"}) {
		t.Errorf("tools action: %q", items)
	}
	items, _ = completionReply(t, "do", "tools", "check", "-C", dir, "")
	requireCompletions(t, items, "default", "test")
}

func TestCompleteKameWithoutSource(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	items, directive := completionReply(t, "")
	requireCompletions(t, items, "do")
	if directive != completionNoFile {
		t.Errorf("missing source directive = %d", directive)
	}
	if items, directive := completionReply(t, "do", "list", ""); len(items) != 0 || directive != completionError {
		t.Errorf("missing source: %q :%d", items, directive)
	}
	nativeCLIWrite(t, filepath.Join(dir, "Kamefile"), "task [\n")
	if items, directive := completionReply(t, "do", "list", ""); len(items) != 0 || directive != completionError {
		t.Errorf("invalid source: %q :%d", items, directive)
	}
	nativeCLIWrite(t, filepath.Join(dir, "Kamefile"), "task test\n\ttrue\n")
	if items, directive := completionReply(t, "do", "list", "xyz"); len(items) != 0 || directive != completionNoFile {
		t.Errorf("valid source without a match: %q :%d", items, directive)
	}
}

func TestCompleteKameEntry(t *testing.T) {
	dir := completionProject(t)
	for _, tc := range []struct {
		words []string
		want  []string
	}{
		{[]string{"-C", dir, "other.km", "--entry", "a"}, []string{"alpha"}},
		{[]string{"do", "run", "-C", dir, "-l", "km", "Kamefile", "other.km", "--entry=b"}, []string{"--entry=beta"}},
		{[]string{"do", "run", "-C", dir, "other.km", "--entry", "default"}, nil},
		{[]string{"do", "run", "-l", "expr", "-c", "42", "--entry", ""}, nil},
		{[]string{"do", "run", "--entry", ""}, nil},
	} {
		items, directive := completionReply(t, tc.words...)
		if !slices.Equal(items, tc.want) || directive != completionNoFile {
			t.Errorf("%q: got %q :%d, want %q :%d", tc.words, items, directive, tc.want, completionNoFile)
		}
	}
}

func TestNativeKameCompletionDoesNotShadowTarget(t *testing.T) {
	dir := t.TempDir()
	nativeCLIWrite(t, filepath.Join(dir, "Kamefile"), "task __complete\n\ttouch ran\n")
	t.Setenv(completionRequestEnv, "")
	if status := runNativeCLIIn(t, dir, []string{"__complete"}, nil, io.Discard, io.Discard); status != 0 {
		t.Fatalf("build exit %d", status)
	}
	ran := filepath.Join(dir, "ran")
	if err := os.Remove(ran); err != nil {
		t.Fatalf("completion target did not run: %v", err)
	}
	t.Setenv(completionRequestEnv, "1")
	var out bytes.Buffer
	if status := runNativeCLIIn(t, dir, []string{"__complete", "__c"}, nil, &out, io.Discard); status != 0 || out.String() != "__complete\n:4\n" {
		t.Fatalf("completion exit %d: %q", status, out.String())
	}
	if _, err := os.Stat(ran); !os.IsNotExist(err) {
		t.Fatalf("completion unexpectedly ran the target: %v", err)
	}
}
