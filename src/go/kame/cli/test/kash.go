package clicheck

import (
	"kame/cli"
	"kame/internal/mem"
	"kame/internal/testing"
)

type kashInterpreterCase struct {
	Name string
	Args []string
	Want []string
}

func TestShellMatchesStandaloneKash(t *testing.T) {
	bad := cli.Presentation([]string{"do", "shell", "--color=invalid", "script.kash", "--json"})
	if bad.OK || bad.JSON {
		t.Error("script argument selected JSON diagnostics")
	}
	bad.Free()
	bad = cli.Presentation([]string{"--color=invalid", "do", "shell", "-l", "--json", "-c", "echo"})
	if bad.OK || !bad.JSON {
		t.Error("global JSON diagnostics lost after invalid option")
	}
	bad.Free()
	for _, args := range [][]string{{"-lc", "--help", "--json"}, {"script.kash", "--version", "--json"}, {"--command=echo", "--help", "--json"}} {
		p := cli.Presentation(append([]string{"do", "shell"}, args...))
		if !p.OK || p.EarlyAction != "" || p.JSON || len(p.Args) != len(args)+2 {
			t.Error("presentation intercepted shell source or arguments")
		}
		p.Free()
	}
	terminal := cli.KashSessionArgs([]string{"script.kash", "-"}, true)
	if len(terminal) != 4 || terminal[3] != "-" {
		t.Error("terminal replaced literal dash argument")
	}
	mem.FreeSlice(nil, terminal)
	inv := cli.Parse("shell", []string{})
	if !inv.OK || len(inv.Inputs) != 1 || inv.Inputs[0].Kind != "stdin" || inv.Inputs[0].Lang != "kash" {
		t.Error("sourceless shell did not select Kash stdin source")
	}
	inv.Free()
	inv = cli.Parse("shell", []string{"-c", "echo hello", "--json"})
	if !inv.OK || inv.JSON || len(inv.Inputs) != 1 || inv.Inputs[0].Kind != "command" || inv.Inputs[0].Lang != "kash" || len(inv.Args) != 1 || inv.Args[0] != "--json" {
		t.Error("shell command or literal argument frame lost")
	}
	inv.Free()
	inv = cli.Parse("shell", []string{"-l"})
	if !inv.OK || !inv.Login || len(inv.Inputs) != 1 || inv.Inputs[0].Kind != "stdin" {
		t.Error("shell did not read -l as login")
	}
	inv.Free()
	inv = cli.Parse("shell", []string{"-i", "lib.kash"})
	if !inv.OK || !inv.Interactive || len(inv.Inputs) != 2 || inv.Inputs[0].Kind != "file" || inv.Inputs[1].Kind != "interactive" {
		t.Error("shell interactive preload lost")
	}
	inv.Free()
}

func TestKashInterpreterArgs(t *testing.T) {
	cases := []kashInterpreterCase{
		{"default stdin", []string{}, []string{"--lang=kash", "-"}},
		{"file and literal tail", []string{"script.kash", "--help", "a=b"}, []string{"--lang=kash", "script.kash", "--", "--help", "a=b"}},
		{"explicit stdin", []string{"-", "arg"}, []string{"--lang=kash", "-", "--", "arg"}},
		{"short file", []string{"-f", "script.kash", "-n"}, []string{"--lang=kash", "-f", "script.kash", "--", "-n"}},
		{"long file", []string{"--file", "script.kash"}, []string{"--lang=kash", "--file", "script.kash", "--"}},
		{"short command", []string{"-c", "echo hello", "arg"}, []string{"--lang=kash", "-c", "echo hello", "--", "arg"}},
		{"long command", []string{"--command", ""}, []string{"--lang=kash", "--command", "", "--"}},
		{"attached file", []string{"--file=script.kash", "arg"}, []string{"--lang=kash", "--file=script.kash", "--", "arg"}},
		{"attached command", []string{"--command=echo hello", "arg"}, []string{"--lang=kash", "--command=echo hello", "--", "arg"}},
		{"language overrides", []string{"--lang", "expr", "--lang=kmk", "script.kash"}, []string{"--lang=kash", "script.kash", "--"}},
		{"login", []string{"-l"}, []string{"--login", "--lang=kash", "-"}},
		{"login command", []string{"-lc", "echo hello"}, []string{"--login", "--lang=kash", "-c", "echo hello", "--"}},
		{"interactive login", []string{"-il"}, []string{"--login", "--interactive", "--lang=kash"}},
		{"options and defines", []string{"-n", "-C", "work", "NAME=value", "script.kash"}, []string{"-n", "-C", "work", "NAME=value", "--lang=kash", "script.kash", "--"}},
		{"missing language", []string{"--lang"}, []string{"--lang"}},
		{"missing source", []string{"-f"}, []string{"--lang=kash", "-f"}},
		{"missing option value", []string{"-C"}, []string{"-C"}},
		{"interactive", []string{"-i"}, []string{"-i", "--lang=kash"}},
		{"interactive after preload", []string{"--interactive", "lib.kash", "arg"}, []string{"--interactive", "--lang=kash", "lib.kash", "--", "arg"}},
	}
	for i := range cases {
		got := cli.KashInterpreterArgs(cases[i].Args)
		if len(got) != len(cases[i].Want) {
			t.Error(cases[i].Name + ": argument count differs")
		} else {
			for j := range got {
				if got[j] != cases[i].Want[j] {
					t.Error(cases[i].Name + ": argument differs")
				}
			}
		}
		mem.FreeSlice(nil, got)
	}
}
