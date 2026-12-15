package main

import (
	"fmt"
	"io"
	"kame/cli"
	"kame/lang/definition"
	"kame/program"
	"slices"
	"strings"
)

// Shell completion answers the live protocol used by kash: the last argument
// is the word being completed, earlier arguments are the words before it, and
// the reply is one "text<TAB>help" line per candidate followed by a Cobra
// directive. Without a directive kash would fall back to files.
const (
	completionDefault = 0
	completionError   = 1
	completionNoFile  = 4
	completionDirs    = 16
)

type completionItem struct {
	text string
	help string
}

type completionFlag struct {
	names []string
	help  string
}

// runComplete handles the hidden "__complete" command. It never renders
// recipes: listing targets only compiles the selected Kame program.
func runComplete(args []string, out io.Writer) int {
	prefix := ""
	var words []string
	if len(args) != 0 {
		prefix, words = args[len(args)-1], args[:len(args)-1]
	}
	previousOut, previousJSON := cliDiagnosticOut, cliDiagnosticJSON
	previousFormat, previousColor := diagnosticFormat, diagnosticColor
	previousStdout, previousWidth := stdoutColor, diagnosticWidth
	cliDiagnosticOut, cliDiagnosticJSON = io.Discard, false
	items, directive := completeWords(words, prefix)
	cliDiagnosticOut, cliDiagnosticJSON = previousOut, previousJSON
	diagnosticFormat, diagnosticColor = previousFormat, previousColor
	stdoutColor, diagnosticWidth = previousStdout, previousWidth
	slices.SortStableFunc(items, func(a, b completionItem) int { return strings.Compare(a.text, b.text) })
	items = slices.CompactFunc(items, func(a, b completionItem) bool { return a.text == b.text })
	for _, item := range items {
		if item.text == "" {
			continue
		}
		if item.help == "" {
			fmt.Fprintln(out, item.text)
		} else {
			fmt.Fprintf(out, "%s\t%s\n", item.text, item.help)
		}
	}
	fmt.Fprintf(out, ":%d\n", directive)
	return 0
}

func completeWords(words []string, prefix string) ([]completionItem, int) {
	presentation := cli.Presentation(words)
	defer presentation.Free()
	// Dispatch recognizes "do" only at the start of presentation-stripped
	// argv, not after build options or an end-of-options marker.
	args := presentation.Args
	shell := presentation.IsShell()
	scan := scanCompletionWords(words, shell)
	if shell && scan.after {
		return nil, completionDefault
	}
	if scan.pending != "" {
		if scan.pending == "--entry" && presentation.OK {
			return entryItems(args[:len(args)-1], scan.sourceOptions, prefix)
		}
		return flagValueItems(scan.pending, "", prefix, args)
	}
	if !presentation.OK {
		return nil, completionError
	}
	if !scan.after {
		if option, value, attached := splitOption(prefix); attached {
			if option == "--entry" {
				items, directive := entryItems(args, scan.sourceOptions, value)
				for i := range items {
					items[i].text = option + "=" + items[i].text
				}
				return items, directive
			}
			return flagValueItems(option, option+"=", value, args)
		}
		if strings.HasPrefix(prefix, "-") && prefix != "--" {
			return flagItems(args, prefix), completionNoFile
		}
	}
	return operandItems(args, scan, prefix)
}

func entryItems(args, sourceOptions []string, prefix string) ([]completionItem, int) {
	command := ""
	if len(args) != 0 && args[0] == "do" {
		if len(args) < 2 || (args[1] != "run" && args[1] != "kash") {
			return nil, completionNoFile
		}
		command, args = args[1], args[2:]
	}
	return runTargetItems(command, args, sourceOptions, prefix, completionNoFile)
}

type completionWords struct {
	operands      []string
	pending       string
	after         bool
	directory     string
	sourceInputs  []string
	sourceOptions []string
}

// scanCompletionWords separates operands from option values and retains only
// the arguments needed to select and configure a target catalogue.
func scanCompletionWords(words []string, shell bool) (scan completionWords) {
	for i := 0; i < len(words); i++ {
		word := words[i]
		if scan.after {
			scan.operands = append(scan.operands, word)
			continue
		}
		if word == "--" {
			scan.after = true
			continue
		}
		if shell && len(scan.operands) >= 2 {
			if word == "-l" {
				continue
			}
			if width := cli.KashSourceWidth(word); width != 0 {
				if i+width > len(words) {
					scan.pending = word
				} else {
					scan.after = true
				}
				return scan
			}
		}
		if word == "-" || !strings.HasPrefix(word, "-") {
			scan.operands = append(scan.operands, word)
			if sourceAssignment(word) {
				scan.sourceOptions = append(scan.sourceOptions, word)
			}
			continue
		}
		start := i
		name, value, attached := splitOption(word)
		if !attached && cli.OptionTakesValue(name) {
			if i+1 == len(words) {
				scan.pending = name
				break
			}
			i++
			value = words[i]
		}
		switch name {
		case "-f", "--file", "-c", "--command":
			scan.sourceInputs = append(scan.sourceInputs, words[start:i+1]...)
		case "-C", "--directory":
			scan.directory = value
			fallthrough
		case "--define", "--set", "--tool", "--env",
			"--allow-read", "--allow-write", "--allow-run", "--allow-env", "--no-default-grants":
			scan.sourceOptions = append(scan.sourceOptions, words[start:i+1]...)
		}
	}
	return scan
}

func flagValueItems(option, prefix, typed string, args []string) ([]completionItem, int) {
	choices := flagChoices(option, args)
	if len(choices) == 0 {
		return nil, flagFiles(option)
	}
	var items []completionItem
	for _, choice := range choices {
		if strings.HasPrefix(choice, typed) {
			items = append(items, completionItem{text: prefix + choice})
		}
	}
	return items, completionNoFile
}

func flagItems(operands []string, prefix string) []completionItem {
	seen := map[string]bool{}
	var items []completionItem
	for _, flag := range flagsFor(operands) {
		for _, name := range flag.names {
			if seen[name] || !flagPrefixMatch(name, prefix) {
				continue
			}
			seen[name] = true
			items = append(items, completionItem{text: name, help: flag.help})
		}
	}
	return items
}

func flagPrefixMatch(name, prefix string) bool {
	if strings.HasPrefix(prefix, "--") {
		return strings.HasPrefix(name, "--") && strings.HasPrefix(name, prefix)
	}
	return strings.HasPrefix(name, prefix)
}

func operandItems(words []string, scan completionWords, prefix string) ([]completionItem, int) {
	if len(words) == 0 || words[0] != "do" {
		if cli.SelectsRun(words) {
			if scan.after {
				return nil, completionNoFile
			}
			return runTargetItems("", words, scan.sourceOptions, prefix, completionDefault)
		}
		var commands []completionItem
		if len(words) == 0 && strings.HasPrefix("do", prefix) {
			commands = []completionItem{{text: "do", help: "run an explicit command"}}
		}
		items, directive := targetItems(scan, prefix, completionDefault)
		if len(commands) != 0 {
			return append(commands, items...), completionNoFile
		}
		return items, directive
	}
	if len(words) == 1 {
		return commandItems(prefix), completionNoFile
	}
	command := words[1]
	if strings.HasPrefix(command, "-") || len(scan.operands) < 2 {
		return nil, completionNoFile
	}
	rest := positionalOperands(scan.operands[2:])
	switch command {
	case "run":
		if scan.after {
			return nil, completionNoFile
		}
		return runTargetItems("run", words[2:], scan.sourceOptions, prefix, completionDefault)
	case "kash":
		if scan.after {
			return nil, completionNoFile
		}
		return nil, completionDefault
	case "shell", "parse", "fmt", "render", "clean":
		return nil, completionDefault
	case "list":
		if len(rest) != 0 {
			return nil, completionNoFile
		}
		return targetItems(scan, prefix, completionNoFile)
	case "pick":
		return nil, completionNoFile
	case "plan":
		return targetItems(scan, prefix, completionNoFile)
	case "cat", "inputs", "outputs", "span":
		if len(rest) != 0 {
			return nil, completionNoFile
		}
		return targetItems(scan, prefix, completionDefault)
	case "tools":
		if len(rest) == 0 {
			if strings.HasPrefix("check", prefix) {
				return []completionItem{{text: "check", help: "check tools required by targets"}}, completionNoFile
			}
			return nil, completionNoFile
		}
		if rest[0] == "check" {
			return targetItems(scan, prefix, completionNoFile)
		}
		return nil, completionNoFile
	case "cache":
		if len(rest) == 0 {
			return filterTexts([]string{"list", "clean"}, prefix), completionNoFile
		}
		return nil, completionNoFile
	case "help":
		if len(rest) != 0 {
			return nil, completionNoFile
		}
		return commandItems(prefix), completionNoFile
	}
	return nil, completionNoFile
}

func commandItems(prefix string) []completionItem {
	var items []completionItem
	for i := range cli.Commands {
		if strings.HasPrefix(cli.Commands[i].Name, prefix) {
			items = append(items, completionItem{text: cli.Commands[i].Name, help: cli.Commands[i].Summary})
		}
	}
	return items
}

func filterTexts(texts []string, prefix string) []completionItem {
	var items []completionItem
	for _, text := range texts {
		if strings.HasPrefix(text, prefix) {
			items = append(items, completionItem{text: text})
		}
	}
	return items
}

// targetItems lists the declared target catalogue of the selected source. The
// compiler evaluates declarations, never recipes or effects.
func targetItems(scan completionWords, prefix string, noMatches int) ([]completionItem, int) {
	return targetItemsFromArgs(slices.Concat(scan.sourceOptions, scan.sourceInputs), prefix, noMatches)
}

func targetItemsFromArgs(args []string, prefix string, noMatches int) ([]completionItem, int) {
	names, ok := completionTargetNames(args)
	if !ok {
		return nil, completionError
	}
	var items []completionItem
	for _, name := range names {
		text := name
		if !strings.HasPrefix(prefix, "./") && strings.HasPrefix(name, "./") {
			text = name[2:]
		}
		if !strings.HasPrefix(text, prefix) || strings.ContainsAny(text, "{}*?") {
			continue
		}
		items = append(items, completionItem{text: text})
	}
	if len(items) == 0 {
		return nil, noMatches
	}
	return items, completionNoFile
}

// runTargetItems completes the entries of a Kame program selected through the
// unified runner. Only a trailing km source accepts entries; a Kash or expr
// source completes files instead.
func runTargetItems(command string, words, sourceOptions []string, prefix string, noMatches int) ([]completionItem, int) {
	inv := cli.Parse(command, words)
	defer inv.Free()
	if !inv.OK || len(inv.Inputs) == 0 {
		return nil, noMatches
	}
	last := inv.Inputs[len(inv.Inputs)-1]
	if last.Lang != "km" || (last.Kind != "file" && last.Kind != "command") {
		return nil, noMatches
	}
	option := "-f"
	if last.Kind == "command" {
		option = "-c"
	}
	return targetItemsFromArgs(append(sourceOptions, option, last.Value), prefix, noMatches)
}

func completionTargetNames(args []string) ([]string, bool) {
	inv := cli.Parse("build", args)
	defer inv.Free()
	if !inv.OK {
		return nil, false
	}
	// Target listing never watches, and cancellation is meaningful only then.
	inv.Watch, inv.CancelOnChange = false, false
	session := openBuildSession(inv, io.Discard, false)
	defer session.Free()
	if session.Status != 0 || session.Program == nil {
		return nil, false
	}
	listed := session.Program.ListTargets("")
	defer program.FreeStrings(session.Program.Alloc, listed)
	names := make([]string, len(listed))
	for i := range listed {
		names[i] = strings.Clone(listed[i])
	}
	return names, true
}

func splitOption(word string) (name, value string, attached bool) {
	if !strings.HasPrefix(word, "--") {
		return word, "", false
	}
	if equal := strings.IndexByte(word, '='); equal >= 0 {
		return word[:equal], word[equal+1:], true
	}
	return word, "", false
}

func positionalOperands(operands []string) []string {
	var positionals []string
	for _, operand := range operands {
		if !sourceAssignment(operand) {
			positionals = append(positionals, operand)
		}
	}
	return positionals
}

func sourceAssignment(word string) bool {
	if strings.HasPrefix(word, "env/") {
		equal := strings.IndexByte(word, '=')
		return equal > 4 && definition.ValidName(word[4:equal])
	}
	equal := strings.IndexByte(word, '=')
	return equal > 0 && definition.ValidName(word[:equal])
}

func flagsFor(operands []string) []completionFlag {
	doMode := len(operands) != 0 && operands[0] == "do"
	if !doMode {
		return slices.Concat(presentationFlags, sourceFlags, buildFlags, runFlags, grantFlags)
	}
	if len(operands) == 1 {
		return presentationFlags
	}
	switch operands[1] {
	case "run", "kash":
		return slices.Concat(presentationFlags, sourceFlags, executionFlags, dryRunFlags, runFlags, grantFlags)
	case "shell":
		return slices.Concat(presentationFlags, sourceFlags, executionFlags, dryRunFlags, shellFlags, grantFlags)
	case "list", "tools":
		return slices.Concat(presentationFlags, sourceFlags, grantFlags)
	case "cat":
		return slices.Concat(presentationFlags, sourceFlags, executionFlags, grantFlags)
	case "pick":
		return slices.Concat(presentationFlags, sourceFlags, buildFlags, grantFlags, pickFlags)
	case "plan":
		return slices.Concat(presentationFlags, sourceFlags, planFlags, grantFlags)
	case "span":
		return slices.Concat(presentationFlags, sourceFlags, spanFlags, grantFlags)
	case "inputs", "outputs":
		return slices.Concat(presentationFlags, sourceFlags, depthFlags, grantFlags)
	case "fmt":
		return slices.Concat(presentationFlags, sourceFileFlags, formatFlags)
	case "parse":
		return slices.Concat(presentationFlags, sourceFileFlags, parseFlags)
	case "render":
		return slices.Concat(presentationFlags, sourceFileFlags, []completionFlag{{names: []string{"--define"}, help: "override a template payload value"}}, renderFlags, grantFlags)
	case "clean":
		return slices.Concat(presentationFlags, cleanFlags)
	case "cache":
		return slices.Concat(presentationFlags, cacheFlags)
	}
	return presentationFlags
}

func flagChoices(option string, operands []string) []string {
	switch option {
	case "-o", "--output":
		return []string{"ansi", "text", "json"}
	case "--color":
		return []string{"auto", "always", "never"}
	case "--diagnostic-format":
		return []string{"human", "plain"}
	case "-l", "--lang":
		if len(operands) >= 2 && operands[0] == "do" && operands[1] == "shell" {
			return nil
		}
		if len(operands) >= 2 && operands[0] == "do" && (operands[1] == "fmt" || operands[1] == "parse") {
			return []string{"expr", "template", "km", "kash"}
		}
		return []string{"expr", "km", "kash"}
	case "--indent":
		return []string{"tabs", "spaces"}
	case "--comment":
		return []string{"auto", "plain", "none", "html", "c", "hash", "dash", "semi", "percent", "powershell", "batch"}
	}
	return nil
}

func flagFiles(option string) int {
	switch option {
	case "-f", "--file", "--shell", "--keep", "--release":
		return completionDefault
	case "-C", "--directory":
		return completionDirs
	}
	return completionNoFile
}

var presentationFlags = []completionFlag{
	{names: []string{"-h", "--help"}, help: "show help"},
	{names: []string{"-V", "--version"}, help: "show version"},
	{names: []string{"-o", "--output"}, help: "output mode"},
	{names: []string{"--json"}, help: "alias for --output json"},
	{names: []string{"--color"}, help: "color mode"},
	{names: []string{"--diagnostic-format"}, help: "diagnostic format"},
}

var sourceFileFlags = []completionFlag{
	{names: []string{"-f", "--file"}, help: "select or append a source file"},
	{names: []string{"-c", "--command"}, help: "append inline source"},
	{names: []string{"-C", "--directory"}, help: "set the working directory"},
}

var sourceFlags = slices.Concat(sourceFileFlags, []completionFlag{
	{names: []string{"--define"}, help: "override a declared value"},
	{names: []string{"--set"}, help: "override with typed Kame data"},
	{names: []string{"--tool"}, help: "select a declared executable"},
})

var executionFlags = []completionFlag{
	{names: []string{"-j", "--jobs"}, help: "maximum concurrent nodes"},
	{names: []string{"--force"}, help: "bypass freshness"},
	{names: []string{"--verbose"}, help: "detailed events"},
	{names: []string{"--shell"}, help: "recipe shell"},
	{names: []string{"--env"}, help: "replace an environment entry"},
	{names: []string{"--timeout"}, help: "timeout in milliseconds"},
	{names: []string{"--retry"}, help: "retry failed commands"},
	{names: []string{"--log-limit"}, help: "retained recipe bytes"},
	{names: []string{"--capture-limit"}, help: "captured stdout limit"},
}

var dryRunFlags = []completionFlag{
	{names: []string{"-n", "--dry-run"}, help: "plan without effects"},
}

var buildFlags = slices.Concat(executionFlags, dryRunFlags, []completionFlag{
	{names: []string{"--watch"}, help: "rebuild after changes"},
	{names: []string{"--cancel"}, help: "cancel active work on change"},
})

var shellFlags = []completionFlag{
	{names: []string{"-l", "--login"}, help: "load the Kash login profile"},
	{names: []string{"-i", "--interactive"}, help: "read Kash entries after the source"},
}

var runFlags = []completionFlag{
	{names: []string{"-l", "--lang"}, help: "source language"},
	{names: []string{"--entry"}, help: "select the preceding source entry"},
	{names: []string{"--print-result"}, help: "display the final value"},
	{names: []string{"-i", "--interactive"}, help: "read Kash entries after sources"},
	{names: []string{"--login"}, help: "load the Kash login profile"},
}

var grantFlags = []completionFlag{
	{names: []string{"--allow-read"}, help: "grant read access"},
	{names: []string{"--allow-write"}, help: "grant write access"},
	{names: []string{"--allow-run"}, help: "grant process execution"},
	{names: []string{"--allow-env"}, help: "grant environment reads"},
	{names: []string{"--no-default-grants"}, help: "require explicit grants"},
}

var planFlags = []completionFlag{
	{names: []string{"--depth"}, help: "dependency depth"},
	{names: []string{"--affected"}, help: "follow consumers downstream"},
	{names: []string{"--verbose"}, help: "show empty and unknown producers"},
}

var spanFlags = []completionFlag{
	{names: []string{"--depth"}, help: "dependency depth"},
	{names: []string{"--expand"}, help: "expand stages"},
}

var depthFlags = []completionFlag{
	{names: []string{"--depth"}, help: "dependency depth"},
}

var pickFlags = []completionFlag{
	{names: []string{"--picker"}, help: "picker executable"},
}

var formatFlags = []completionFlag{
	{names: []string{"-l", "--lang"}, help: "source language"},
	{names: []string{"-i", "--in-place"}, help: "replace files atomically"},
	{names: []string{"-n", "--check"}, help: "list differences without writing"},
	{names: []string{"--indent"}, help: "indentation style"},
	{names: []string{"--indent-width"}, help: "spaces per indent level"},
	{names: []string{"--comment"}, help: "comment style"},
}

var parseFlags = []completionFlag{
	{names: []string{"-l", "--lang"}, help: "source language"},
	{names: []string{"--check"}, help: "validate without emitting an AST"},
}

var renderFlags = []completionFlag{
	{names: []string{"--comment"}, help: "comment style"},
	{names: []string{"--check"}, help: "check template syntax"},
}

var cleanFlags = []completionFlag{
	{names: []string{"-C", "--directory"}, help: "set the working directory"},
	{names: []string{"-n", "--dry-run"}, help: "preview removal"},
	{names: []string{"--keep"}, help: "protect outputs"},
	{names: []string{"--release"}, help: "retire ownership without deletion"},
}

var cacheFlags = []completionFlag{
	{names: []string{"-C", "--directory"}, help: "set the working directory"},
	{names: []string{"-n", "--dry-run"}, help: "preview cache clean"},
}
