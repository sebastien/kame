package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNativeHomePaths(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home [{literal}]")
	work := filepath.Join(root, "work")
	for _, dir := range []string{home, work} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", home)
	nativeCLIWrite(t, filepath.Join(home, "item.src"), "home data\n")
	nativeCLIWrite(t, filepath.Join(root, "item.source"), "parent source\n")
	nativeCLIWrite(t, filepath.Join(work, "Kamefile"), `task install {dest=~/.skills} {base=~}
	printf '<%s>\n' $dest $base

task discover : ~/*.src
	cat $...inputs

task cached home-path
	printf '<%s>\n' (str ~/item.src)

task install-link {dest=~/skills}
	mkdir -p $dest
	ln -sfr ~/item.src $dest

rule ~/{name}.out : ~/{name}.src
	cp $inputs.0 $outputs.0

rule ~/../{name}.parent : ~/../{name}.source = "parent"

artifact = ~/computed.txt
rule ${artifact} = "computed"
`)
	for _, test := range []struct {
		args []string
		want string
	}{
		{[]string{"install"}, "<" + home + "/.skills>\n<" + home + ">\n"},
		{[]string{"install", "dest=~/override", "base=~user"}, "<" + home + "/override>\n<~user>\n"},
		{[]string{"do", "run", "--lang", "expr", "--allow-read=~/", "-c", "text (read ~/item.src)"}, "home data"},
		{[]string{"do", "run", "--lang", "expr", "-c", "(capture ~/{stem:*}.src ~/item.src).stem"}, "item"},
		{[]string{"do", "run", "--lang", "expr", "-c", `relpath "~/one/.." "~/other"`}, `"other"`},
		{[]string{"do", "run", "--lang", "expr", "-c", `relpath "/tmp/one/.." "/tmp/other"`}, `"other"`},
		{[]string{"--allow-read=~/", "discover"}, "home data\n"},
		{[]string{"do", "run", "--lang", "kash", "--allow-read=~/", "-c", "cwd: ~/ cat < ~/item.src"}, "home data\n"},
		{[]string{"do", "plan", "~/item.out"}, home + "/item.out"},
		{[]string{"do", "plan", home + "/item.out"}, home + "/item.out"},
		{[]string{"do", "inputs", "~/item.out"}, home + "/item.src"},
		{[]string{"do", "plan", "~/computed.txt"}, home + "/computed.txt"},
		{[]string{"do", "outputs", filepath.Join(root, "item.source")}, filepath.Join(root, "item.parent")},
		{[]string{"--allow-read=~/", "--allow-write=~/", "~/item.out"}, ""},
		{[]string{"--allow-read=" + root, "--allow-write=" + root, filepath.Join(root, "item.parent")}, ""},
		{[]string{"install-link", "dest=~/.agents/skills"}, ""},
		{[]string{"home-path"}, "<" + home + "/item.src>\n"},
	} {
		var out, errOut bytes.Buffer
		status := runNativeCLIIn(t, work, test.args, nil, &out, &errOut)
		if status != 0 || !strings.Contains(out.String(), test.want) {
			t.Errorf("%v: status=%d stdout=%q stderr=%q, want %q", test.args, status, out.String(), errOut.String(), test.want)
		}
	}
	for name, want := range map[string]string{
		filepath.Join(home, "item.out"):                      "home data\n",
		filepath.Join(home, ".agents", "skills", "item.src"): "home data\n",
		filepath.Join(root, "item.parent"):                   "parent",
	} {
		if data, err := os.ReadFile(name); err != nil || string(data) != want {
			t.Errorf("%s: data=%q err=%v, want %q", name, data, err, want)
		}
	}
	if _, err := os.Stat(filepath.Join(work, "~")); !os.IsNotExist(err) {
		t.Fatalf("unexpected tilde directory in cwd: %v", err)
	}
	secondHome := filepath.Join(root, "other-home")
	t.Setenv("HOME", secondHome)
	var out, errOut bytes.Buffer
	status := runNativeCLIIn(t, work, []string{"home-path"}, nil, &out, &errOut)
	if status != 0 || !strings.Contains(out.String(), "<"+secondHome+"/item.src>\n") {
		t.Fatalf("changed HOME: status=%d stdout=%q stderr=%q", status, out.String(), errOut.String())
	}
	t.Setenv("HOME", "relative")
	out.Reset()
	errOut.Reset()
	status = runNativeCLIIn(t, work, []string{"-c", "task install {dest=~}\n\tprintf '%s' $dest", "install"}, nil, &out, &errOut)
	if status == 0 || !strings.Contains(out.String()+errOut.String(), "TGT_ARGUMENT") {
		t.Fatalf("invalid HOME: status=%d stdout=%q stderr=%q", status, out.String(), errOut.String())
	}
}

func TestNativeHomeMutationGrants(t *testing.T) {
	home, work := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	for _, test := range []struct {
		name, expression, output string
	}{
		{"write", `write! "~/written" "data"`, "written"},
		{"publish", `publish! "~/staged" "~/published"`, "published"},
	} {
		t.Run(test.name, func(t *testing.T) {
			nativeCLIWrite(t, filepath.Join(home, "staged"), "data")
			run := func(grant string) (int, string) {
				var out, errOut bytes.Buffer
				status := runNativeCLIIn(t, work, []string{"do", "run", "--lang", "expr", "--allow-read=~/", "--allow-write=" + grant, "-c", test.expression}, nil, &out, &errOut)
				return status, out.String() + errOut.String()
			}
			if status, output := run("./"); status == 0 || !strings.Contains(output, "CAP_DENIED") {
				t.Fatalf("workspace grant: status=%d output=%q", status, output)
			}
			output := filepath.Join(home, test.output)
			if _, err := os.Stat(output); !os.IsNotExist(err) {
				t.Fatalf("denied effect created a file: %v", err)
			}
			if status, output := run("~/"); status != 0 {
				t.Fatalf("home grant: status=%d output=%q", status, output)
			}
			if data, err := os.ReadFile(output); err != nil || string(data) != "data" {
				t.Fatalf("authorized effect: data=%q err=%v", data, err)
			}
		})
	}
}
