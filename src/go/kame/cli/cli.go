// Package cli provides portable command grammar and presentation shared by the
// native CLI and freestanding JavaScript wrapper. Parsing normalizes argv into
// an Invocation; presentation writes help, reports, and command-result envelopes
// to explicit writers. Host adapters own terminal probing and process I/O.
package cli

import (
	"bytes"
	"kame/internal/mem"
	"kame/lang/definition"
	"kame/lang/eval"
	"kame/lang/expr"
	"kame/lang/template"
	"slices"
	"strconv"
	"strings"
)

// Diagnostic is a usage error: the stable code and human message the CLI prints.
type Diagnostic struct {
	Code    string
	Message string
}

// Invocation is the normalized result of parsing one command line. Fields are a
// superset of every command's needs; each command reads the ones it uses.
type Invocation struct {
	Name            string
	Command         string
	File            string
	Directory       string
	Jobs            int
	WatchDebounceMS int
	DryRun          bool
	Watch           bool
	CancelOnChange  bool
	Force           bool
	JSON            bool
	Output          string
	EarlyAction     string
	HelpTopic       string
	// HelpResult owns the rendered response of the internal @help query.
	// Command and ordinary option strings continue to borrow argv.
	HelpResult  string
	Verbose     bool
	PrintResult bool
	// Interactive reads Kash entries from stdin after preloaded sources run.
	Interactive        bool
	Login              bool
	Color              string
	DiagnosticFormat   string
	Grants             []eval.Grant
	NoDefaultGrants    bool
	ExplicitGrantsOnly bool // --no-default-grants, independent of source language
	RequireRuleWork    bool
	RequireProcessWork bool
	Shell              []string
	Environment        []string
	TimeoutMS          int64
	RetryCount         int
	RetainBytes        int
	CaptureLimit       int
	Lang               string
	Indent             string
	IndentWidth        int
	InPlace            bool
	Check              bool
	Comment            string
	Defines            []string
	Parameters         []string
	ToolOverrides      []string
	// Picker borrows the --picker executable name. It is not a shell command.
	Picker   string
	Depth    int
	Expand   bool
	Affected bool
	Targets  []string
	// positionalTargets counts the leading Targets written before `--`.
	positionalTargets int
	Files             []string
	Args              []string
	Inputs            []RunInput
	OK                bool
	Error             Diagnostic
}

// Free releases parser-owned arrays, normalized typed defines and HelpResult.
// Other option values borrow argv; consumers clone what they retain.
func (inv *Invocation) Free() {
	mem.FreeString(mem.System, inv.HelpResult)
	for i := range inv.Inputs {
		mem.FreeSlice(nil, inv.Inputs[i].Entries)
	}
	mem.FreeSlice(nil, inv.Inputs)
	for i := range inv.Grants {
		for j := range inv.Grants[i].Names {
			mem.FreeString(mem.System, inv.Grants[i].Names[j])
		}
		mem.FreeSlice(nil, inv.Grants[i].Names)
	}
	mem.FreeSlice(nil, inv.Grants)
	mem.FreeSlice(nil, inv.Shell)
	mem.FreeSlice(nil, inv.Environment)
	mem.FreeSlice(nil, inv.Targets)
	mem.FreeSlice(nil, inv.Files)
	mem.FreeSlice(nil, inv.Args)
	for i := range inv.Defines {
		if definition.ParseOverride(inv.Defines[i]).Typed {
			mem.FreeString(mem.System, inv.Defines[i])
		}
	}
	mem.FreeSlice(nil, inv.Defines)
	mem.FreeSlice(nil, inv.Parameters)
	mem.FreeSlice(nil, inv.ToolOverrides)
	mem.FreeString(mem.System, inv.Error.Message)
	*inv = Invocation{}
}

// fail records a usage error. The message is copied because callers build it
// by concatenation, whose storage does not outlive the returning call.
func (inv *Invocation) fail(code string, message string) {
	if code == "OPT_UNKNOWN" && (strings.HasSuffix(message, ": --define-value") || strings.Contains(message, ": --define-value=")) {
		message = "unknown option: --define-value. Use --set NAME=LITERAL for typed data"
	}
	inv.Error = Diagnostic{Code: code, Message: cloneText(message)}
	inv.OK = false
}

// Parse parses one command's arguments. command is "" for the primary
// invocation or the name after "do". Frontends handle EarlyAction from
// Presentation before choosing a command; command parsing does not execute it.
func Parse(command string, args []string) Invocation {
	if command == "shell" {
		args = KashInterpreterArgs(args)
		defer mem.FreeSlice(nil, args)
		command = "run"
	}
	options := Presentation(args)
	if !options.OK || command == "@presentation" {
		return options
	}
	if command == "@help" {
		topic := ""
		if len(options.Args) != 0 {
			topic = options.Args[0]
		}
		var buffer = bytes.Buffer{}
		WriteHelp(&buffer, topic, options.JSON, false)
		options.Name, options.HelpResult = "@help", cloneText(buffer.String())
		buffer.Reset()
		return options
	}
	inv := parseCommand(command, options.Args)
	inv.Output, inv.JSON = options.Output, options.JSON
	inv.Color, inv.DiagnosticFormat = options.Color, options.DiagnosticFormat
	options.Free()
	return inv
}

func parseCommand(command string, args []string) Invocation {
	if command == "run" {
		return parseRun(args, false)
	}
	if command == "kash" {
		prefixed := make([]string, len(args)+2)
		prefixed[0], prefixed[1] = "--lang", "kash"
		copy(prefixed[2:], args)
		invocation := parseRun(prefixed, false)
		mem.FreeSlice(nil, prefixed)
		return invocation
	}
	inv := Invocation{Name: command, Directory: ".", Jobs: 1, WatchDebounceMS: 100, Indent: "tabs", IndentWidth: 4, Depth: 1}
	if command == "help" {
		if len(args) != 0 && args[0] == "--" {
			args = args[1:]
		}
		if len(args) > 1 {
			inv.fail("OPT_VALUE_INVALID", "help accepts at most one command")
			return inv
		}
		if len(args) == 1 {
			known := args[0] == "do"
			for i := range Commands {
				if Commands[i].Name == args[0] {
					known = true
				}
			}
			if !known {
				inv.fail("CMD_UNKNOWN", "unknown command: "+args[0])
				return inv
			}
		}
		inv.Args = slices.Clone(args)
		inv.OK = true
		return inv
	}
	if command == "cache" {
		parseCache(&inv, args)
		return inv
	}
	if command == "clean" {
		parseClean(&inv, args)
		return inv
	}
	if command == "pick" {
		parsePick(&inv, args)
		return inv
	}
	if command == "" && SelectsRun(args) {
		inv := parseRun(args, false)
		inv.rejectMisplacedCommand()
		return inv
	}
	if command == "" && AppendsCommands(args) {
		inv := parseRun(args, true)
		inv.rejectMisplacedCommand()
		return inv
	}
	if !isCommand(command) {
		inv.fail("CMD_UNKNOWN", UnknownCommandMessage(command))
		return inv
	}
	if command == "" || command == "build" {
		parseBuild(&inv, args)
		inv.rejectMisplacedCommand()
		return inv
	}
	if command == "render" {
		parseRender(&inv, args)
		return inv
	}
	if command == "fmt" {
		inv.Lang = "km"
		parseFormat(&inv, args)
		return inv
	}
	if command == "parse" {
		parseParse(&inv, args)
		return inv
	}
	if command == "span" {
		parseGraph(&inv, args, true)
		return inv
	}
	if command == "inputs" || command == "outputs" || command == "plan" {
		inv.Depth = -1
		parseGraph(&inv, args, false)
		return inv
	}
	// Cat executes; tools and list only inspect. Reuse build source/config options.
	parseBuild(&inv, args)
	if inv.OK && command == "list" && len(inv.Targets) > 1 {
		inv.fail("OPT_VALUE_INVALID", "list accepts at most one query")
	}
	if inv.OK && command == "cat" && inv.DryRun {
		inv.fail("OPT_CONFLICT", "cat does not support dry-run")
	}
	if inv.OK && command == "cat" && len(inv.Targets) > 1 {
		inv.fail("OPT_VALUE_INVALID", "cat accepts at most one target")
	}
	if inv.OK && command == "tools" {
		if len(inv.Targets) != 0 && inv.Targets[0] == "check" {
			inv.Args = append(inv.Args, "check")
			copy(inv.Targets, inv.Targets[1:])
			inv.Targets = inv.Targets[:len(inv.Targets)-1]
			if len(inv.Targets) == 0 {
				inv.fail("OPT_NO_VALUE", "tools check requires at least one target")
			}
		} else if len(inv.Targets) != 0 {
			inv.fail("OPT_VALUE_INVALID", "tools does not accept targets")
		}
	}
	return inv
}

func isCommand(command string) bool {
	return command == "" || command == "build" || command == "help" || command == "run" || command == "kash" || command == "shell" || command == "list" || command == "plan" || command == "cat" || command == "inputs" || command == "outputs" || command == "span" || command == "tools" || command == "parse" || command == "fmt" || command == "render" || command == "cache"
}

// UnknownCommandMessage supplies the shared diagnostic for unsupported commands.
func UnknownCommandMessage(command string) string {
	message := "unknown command: " + command
	if command == "expr" {
		message += ". Use kame do run --lang expr -c TEXT (or - for stdin)"
	}
	return message
}

// targetCommands are the `do` subcommands that share build options and targets.
// Leading options would turn their names into build targets.
var targetCommands = []string{"plan", "cat", "inputs", "outputs", "span", "tools", "list"}

// rejectMisplacedCommand also replaces earlier parse errors: an option that the
// build grammar rejects may be valid once it follows the subcommand.
func (inv *Invocation) rejectMisplacedCommand() {
	inv.rejectCommandWords(inv.Targets[:inv.positionalTargets])
	for _, input := range inv.Inputs {
		if input.Lang == "km" {
			inv.rejectCommandWords(input.Entries[:input.positionalEntries])
		}
	}
}

func (inv *Invocation) rejectCommandWords(words []string) {
	if len(words) >= 2 && words[0] == "do" && slices.Contains(targetCommands, words[1]) {
		inv.fail("OPT_CONFLICT", "options must follow the subcommand; use 'kame do "+words[1]+" [OPTIONS]' (example: kame do plan --set NAME=VALUE TARGET)")
	}
}

// parseBuild mirrors the primary and do-plan/cat/tools grammar.
func parseBuild(inv *Invocation, args []string) {
	afterOptions := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if afterOptions {
			inv.Targets = append(inv.Targets, arg)
			continue
		}
		if arg == "--" {
			afterOptions = true
			continue
		}
		option := arg
		for j := range arg {
			if arg[j] == '=' {
				option = arg[:j]
				break
			}
		}
		if inv.Name != "" && inv.Name != "build" && inv.Name != "cat" && inv.Name != "pick" && (option == "-n" || option == "--dry-run" || option == "--force" || option == "--verbose" || option == "-j" || option == "--jobs" || option == "--shell" || option == "--timeout" || option == "--retry" || option == "--log-limit" || option == "--capture-limit" || option == "--env") {
			inv.fail("OPT_UNKNOWN", "execution option is not supported by "+inv.Name+": "+option)
			return
		}
		if arg == "-n" || arg == "--dry-run" {
			inv.DryRun = true
			continue
		}
		if arg == "--watch" {
			inv.Watch = true
			continue
		}
		if option == "--watch" {
			inv.Watch = true
			if value := arg[len("--watch="):]; !assignWatchDebounce(inv, value) {
				return
			}
			continue
		}
		if arg == "--cancel" {
			inv.CancelOnChange = true
			continue
		}
		if arg == "--force" {
			inv.Force = true
			continue
		}
		if arg == "--verbose" {
			inv.Verbose = true
			continue
		}
		if runGrant(inv, arg) {
			if inv.Error.Code != "" {
				return
			}
			continue
		}
		if isBuildValueOption(arg) {
			if i+1 == len(args) {
				inv.fail("OPT_NO_VALUE", "missing value for "+arg)
				return
			}
			i++
			if !assignBuildOption(inv, arg, args[i]) {
				return
			}
			continue
		}
		if equalsValue(arg, "--tool", inv) || equalsValue(arg, "--define", inv) || equalsValue(arg, "--set", inv) || equalsValue(arg, "--file", inv) || equalsValue(arg, "--command", inv) || equalsValue(arg, "--directory", inv) || equalsValue(arg, "--jobs", inv) || equalsValue(arg, "--shell", inv) || equalsValue(arg, "--timeout", inv) || equalsValue(arg, "--retry", inv) || equalsValue(arg, "--log-limit", inv) || equalsValue(arg, "--capture-limit", inv) || equalsValue(arg, "--env", inv) {
			if inv.Error.Code != "" {
				return
			}
			continue
		}
		if len(arg) != 0 && arg[0] == '-' {
			inv.fail("OPT_UNKNOWN", "unknown option: "+arg)
			return
		}
		if inv.Name != "list" && assignmentOperand(inv, arg) {
			if inv.Error.Code != "" {
				return
			}
			if len(arg) >= 4 && arg[:4] == "env/" {
				continue
			}
		}
		inv.Targets = append(inv.Targets, arg)
		inv.positionalTargets++
	}
	if inv.CancelOnChange && !inv.Watch {
		inv.fail("OPT_CONFLICT", "--cancel requires --watch")
		return
	}
	if inv.Watch && inv.Name != "" && inv.Name != "build" && inv.Name != "pick" {
		inv.fail("OPT_CONFLICT", "--watch is supported only for builds")
		return
	}
	if inv.File != "" && inv.Command != "" {
		inv.fail("OPT_CONFLICT", "--file and --command cannot be used together")
		return
	}
	inv.OK = true
}

func assignWatchDebounce(inv *Invocation, value string) bool {
	if value == "" {
		inv.fail("OPT_VALUE_INVALID", "watch debounce must be a nonnegative number of milliseconds")
		return false
	}
	number, err := strconv.Atoi(value)
	if err != nil || number < 0 {
		inv.fail("OPT_VALUE_INVALID", "watch debounce must be a nonnegative number of milliseconds")
		return false
	}
	inv.WatchDebounceMS = number
	return true
}

// assignmentOperand records literal shorthand without deciding whether a name
// is a definition or a target argument; that requires the compiled declarations.
func assignmentOperand(inv *Invocation, arg string) bool {
	for i := range arg {
		if arg[i] != '=' {
			continue
		}
		if len(arg) >= 4 && arg[:4] == "env/" {
			if i <= 4 || !definition.ValidName(arg[4:i]) {
				inv.fail("OPT_VALUE_INVALID", "environment assignment must be env/NAME=VALUE")
				return true
			}
			assignBuildOption(inv, "--env", arg[4:])
			return true
		}
		if i > 0 && definition.ValidName(arg[:i]) {
			inv.Parameters = append(inv.Parameters, arg)
			return true
		}
		return false
	}
	return false
}

func isBuildValueOption(arg string) bool {
	if arg == "--define" || arg == "--set" || arg == "--tool" {
		return true
	}
	if arg == "--capture-limit" {
		return true
	}
	if arg == "-f" || arg == "--file" || arg == "-c" || arg == "--command" || arg == "-C" || arg == "--directory" || arg == "-j" || arg == "--jobs" || arg == "--shell" || arg == "--timeout" || arg == "--retry" || arg == "--log-limit" || arg == "--env" {
		return true
	}
	return false
}

// equalsValue handles the "--name=value" spelling and reports whether arg was
// consumed. A parse failure is left on inv.
func equalsValue(arg string, name string, inv *Invocation) bool {
	prefix := name + "="
	if len(arg) < len(prefix) || arg[:len(prefix)] != prefix {
		return false
	}
	assignBuildOption(inv, name, arg[len(prefix):])
	return true
}

func assignBuildOption(inv *Invocation, option string, value string) bool {
	if option == "--tool" {
		equal := -1
		for i := range value {
			if value[i] == '=' {
				equal = i
				break
			}
		}
		if equal <= 0 || equal+1 == len(value) {
			inv.fail("OPT_VALUE_INVALID", "tool must be NAME=PATH with a nonempty path")
			return false
		}
		inv.ToolOverrides = append(inv.ToolOverrides, value)
		return true
	}
	if option == "--define" || option == "--set" {
		equal := -1
		for i := range value {
			if value[i] == '=' {
				equal = i
				break
			}
		}
		if equal <= 0 || !definition.ValidName(value[:equal]) {
			if option == "--set" {
				inv.fail("OPT_VALUE_INVALID", "--set requires NAME=LITERAL with a valid name")
			} else {
				inv.fail("OPT_VALUE_INVALID", "define must be NAME=VALUE with a valid name")
			}
			return false
		}
		if option == "--set" {
			parsed := expr.Parse(mem.System, "<set>", value[equal+1:])
			valid := len(parsed.Diagnostics) == 0 && expr.IsLiteral(parsed.Expr)
			parsed.Free()
			if !valid {
				inv.fail("OPT_VALUE_INVALID", "--set requires NAME=LITERAL (no names, interpolation, patterns, or calls)")
				return false
			}
			value = cloneText(value[:equal] + ":=" + value[equal+1:])
		}
		inv.Defines = append(inv.Defines, value)
		return true
	}
	if value == "" {
		inv.fail("OPT_VALUE_INVALID", "empty value for "+option)
		return false
	}
	if option == "-f" || option == "--file" {
		if inv.File != "" {
			inv.fail("OPT_CONFLICT", "command accepts only one file source")
			return false
		}
		inv.File = value
		return true
	}
	if option == "-c" || option == "--command" {
		if inv.Command != "" {
			inv.fail("OPT_CONFLICT", "command accepts only one inline source")
			return false
		}
		inv.Command = value
		return true
	}
	if option == "-C" || option == "--directory" {
		inv.Directory = value
		return true
	}
	if option == "--shell" {
		inv.Shell = append(inv.Shell, value)
		return true
	}
	if option == "--env" {
		valid := false
		for i := range value {
			if value[i] == '=' && i != 0 {
				valid = true
				break
			}
		}
		if !valid {
			inv.fail("OPT_VALUE_INVALID", "environment entry must be NAME=VALUE")
			return false
		}
		inv.Environment = append(inv.Environment, value)
		return true
	}
	number, convertErr := strconv.Atoi(value)
	if convertErr != nil {
		inv.fail("OPT_VALUE_INVALID", "invalid numeric option value")
		return false
	}
	if option == "--capture-limit" {
		if number <= 0 {
			inv.fail("OPT_VALUE_INVALID", "capture limit must be positive")
			return false
		}
		inv.CaptureLimit = number
		return true
	}
	if option == "-j" || option == "--jobs" {
		if number <= 0 {
			inv.fail("OPT_VALUE_INVALID", "jobs must be a positive integer")
			return false
		}
		inv.Jobs = number
		return true
	}
	if option == "--timeout" {
		if number < 0 {
			inv.fail("OPT_VALUE_INVALID", "timeout must be nonnegative")
			return false
		}
		inv.TimeoutMS = int64(number)
		return true
	}
	if option == "--retry" {
		if number < 0 {
			inv.fail("OPT_VALUE_INVALID", "retry must be nonnegative")
			return false
		}
		inv.RetryCount = number
		return true
	}
	if number <= 0 {
		inv.fail("OPT_VALUE_INVALID", "log limit must be positive")
		return false
	}
	inv.RetainBytes = number
	return true
}

// parseGraph extracts inspection options without inspecting build-option
// values or the literal tail, then applies the shared build grammar.
func parseGraph(inv *Invocation, args []string, allowExpand bool) {
	var remaining []string
	defer mem.FreeSlice(nil, remaining)
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			for ; i < len(args); i++ {
				remaining = append(remaining, args[i])
			}
			break
		}
		if arg == "--expand" {
			if !allowExpand {
				inv.fail("OPT_UNKNOWN", "unknown option: --expand")
				return
			}
			inv.Expand = true
			continue
		}
		if arg == "--affected" {
			if inv.Name != "plan" {
				inv.fail("OPT_UNKNOWN", "unknown option: --affected")
				return
			}
			inv.Affected = true
			continue
		}
		if arg == "--verbose" && inv.Name == "plan" {
			inv.Verbose = true
			continue
		}
		if arg == "--depth" {
			if i+1 == len(args) {
				inv.fail("OPT_NO_VALUE", "missing value for --depth")
				return
			}
			i++
			depth, valid := parseDepth(args[i])
			if !valid {
				inv.fail("OPT_VALUE_INVALID", "depth must be -1 or a nonnegative integer")
				return
			}
			inv.Depth = depth
			continue
		}
		prefix := "--depth="
		if len(arg) >= len(prefix) && arg[:len(prefix)] == prefix {
			depth, valid := parseDepth(arg[len(prefix):])
			if !valid {
				inv.fail("OPT_VALUE_INVALID", "depth must be -1 or a nonnegative integer")
				return
			}
			inv.Depth = depth
			continue
		}
		remaining = append(remaining, arg)
		if OptionTakesValue(arg) && i+1 < len(args) {
			i++
			remaining = append(remaining, args[i])
		}
	}
	parseBuild(inv, remaining)
}

func parseDepth(value string) (int, bool) {
	if value == "" {
		return 0, false
	}
	number, convertErr := strconv.Atoi(value)
	if convertErr != nil || number < -1 {
		return 0, false
	}
	return number, true
}

// parseFormat mirrors do fmt.
func parseFormat(inv *Invocation, args []string) {
	after := false
	indentSelected, widthSelected, commentSelected := false, false, false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if !after && arg == "--" {
			after = true
			continue
		}
		if after || arg == "-" {
			languageFile(inv, arg)
			if inv.Error.Code != "" {
				return
			}
			continue
		}
		if sourceOption(inv, args, &i) {
			if inv.Error.Code != "" {
				return
			}
			continue
		}
		if arg == "-i" || arg == "--in-place" {
			inv.InPlace = true
			continue
		}
		if arg == "-n" || arg == "--check" {
			inv.Check = true
			continue
		}
		if arg == "-l" || arg == "--lang" {
			if i+1 == len(args) {
				inv.fail("OPT_NO_VALUE", "missing value for --lang")
				return
			}
			i++
			inv.Lang = args[i]
			continue
		}
		if len(arg) >= 7 && arg[:7] == "--lang=" {
			inv.Lang = arg[7:]
			continue
		}
		if arg == "--indent" {
			indentSelected = true
			if i+1 == len(args) {
				inv.fail("OPT_NO_VALUE", "missing value for --indent")
				return
			}
			i++
			inv.Indent = args[i]
			continue
		}
		if arg == "--comment" {
			commentSelected = true
			if i+1 == len(args) {
				inv.fail("OPT_NO_VALUE", "missing value for --comment")
				return
			}
			i++
			inv.Comment = args[i]
			continue
		}
		if len(arg) >= len("--comment=") && arg[:len("--comment=")] == "--comment=" {
			commentSelected = true
			inv.Comment = arg[len("--comment="):]
			continue
		}
		if len(arg) >= len("--indent=") && arg[:len("--indent=")] == "--indent=" {
			indentSelected = true
			inv.Indent = arg[len("--indent="):]
			continue
		}
		if arg == "--indent-width" {
			widthSelected = true
			if i+1 == len(args) {
				inv.fail("OPT_NO_VALUE", "missing value for --indent-width")
				return
			}
			i++
			width, valid := parseIndentWidth(args[i])
			if !valid {
				inv.fail("OPT_VALUE_INVALID", "invalid indent width: "+args[i])
				return
			}
			inv.IndentWidth = width
			continue
		}
		if len(arg) >= len("--indent-width=") && arg[:len("--indent-width=")] == "--indent-width=" {
			widthSelected = true
			value := arg[len("--indent-width="):]
			width, valid := parseIndentWidth(value)
			if !valid {
				inv.fail("OPT_VALUE_INVALID", "invalid indent width: "+value)
				return
			}
			inv.IndentWidth = width
			continue
		}
		if len(arg) != 0 && arg[0] == '-' {
			inv.fail("OPT_UNKNOWN", "unknown option: "+arg)
			return
		}
		languageFile(inv, arg)
		if inv.Error.Code != "" {
			return
		}
	}
	if inv.InPlace && inv.Check {
		inv.fail("OPT_CONFLICT", "-i and -n cannot be used together")
		return
	}
	if inv.Lang != "expr" && inv.Lang != "template" && inv.Lang != "km" && inv.Lang != "kash" {
		inv.fail("OPT_VALUE_INVALID", "invalid language: "+inv.Lang)
		return
	}
	if inv.Indent != "tabs" && inv.Indent != "spaces" {
		inv.fail("OPT_VALUE_INVALID", "invalid indent style: "+inv.Indent)
		return
	}
	if commentSelected && !isCommentStyle(inv.Comment) {
		inv.fail("OPT_VALUE_INVALID", "invalid comment style: "+inv.Comment)
		return
	}
	if (indentSelected || widthSelected) && inv.Lang != "km" && inv.Lang != "kash" {
		inv.fail("OPT_CONFLICT", "indent options require km or kash language")
		return
	}
	if widthSelected && inv.Indent != "spaces" {
		inv.fail("OPT_CONFLICT", "--indent-width requires --indent spaces")
		return
	}
	if commentSelected && inv.Lang != "template" {
		inv.fail("OPT_CONFLICT", "--comment requires template language")
		return
	}
	if !validateLanguageSources(inv, true) {
		return
	}
	for i := range inv.Inputs {
		if inv.Inputs[i].Kind == "file" {
			inv.Files = append(inv.Files, inv.Inputs[i].Value)
		}
	}
	inv.OK = true
}

func isCommentStyle(value string) bool {
	_, ok := template.NormalizeStyle(value)
	return ok
}

func parseIndentWidth(value string) (int, bool) {
	if len(value) == 0 {
		return 0, false
	}
	width := 0
	for i := range value {
		digit := value[i] - '0'
		if digit > 9 {
			return 0, false
		}
		width = width*10 + int(digit)
		if width > 16 {
			return 0, false
		}
	}
	return width, width > 0
}

// parseParse mirrors do parse. Unlike do fmt, --lang has no default.
func parseParse(inv *Invocation, args []string) {
	after := false
	languageSelected := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if !after && arg == "--" {
			after = true
			continue
		}
		if after || arg == "-" {
			languageFile(inv, arg)
			if inv.Error.Code != "" {
				return
			}
			continue
		}
		if sourceOption(inv, args, &i) {
			if inv.Error.Code != "" {
				return
			}
			continue
		}
		if arg == "--check" {
			inv.Check = true
			continue
		}
		if arg == "-l" || arg == "--lang" {
			languageSelected = true
			if i+1 == len(args) {
				inv.fail("OPT_NO_VALUE", "missing value for --lang")
				return
			}
			i++
			inv.Lang = args[i]
			continue
		}
		if len(arg) >= 7 && arg[:7] == "--lang=" {
			languageSelected = true
			inv.Lang = arg[7:]
			continue
		}
		if len(arg) != 0 && arg[0] == '-' {
			inv.fail("OPT_UNKNOWN", "unknown option: "+arg)
			return
		}
		languageFile(inv, arg)
		if inv.Error.Code != "" {
			return
		}
	}
	if !languageSelected {
		inv.fail("OPT_NO_VALUE", "missing required --lang")
		return
	}
	if inv.Lang != "expr" && inv.Lang != "template" && inv.Lang != "km" && inv.Lang != "kash" {
		inv.fail("OPT_VALUE_INVALID", "invalid language: "+inv.Lang)
		return
	}
	if !validateLanguageSources(inv, false) {
		return
	}
	if inv.Inputs[0].Kind == "file" {
		inv.File = inv.Inputs[0].Value
	}
	inv.OK = true
}

func appendGrant(grants []eval.Grant, option string, name string) []eval.Grant {
	capability := eval.Read
	if option == "--allow-write" {
		capability = eval.Write
	}
	if option == "--allow-run" {
		capability = eval.Run
	}
	if option == "--allow-env" {
		capability = eval.Env
	}
	grant := eval.Grant{Capability: capability}
	if name != "" {
		grant.Names = append(grant.Names, cloneText(name))
	}
	return append(grants, grant)
}

func cloneText(text string) string {
	if text == "" {
		return ""
	}
	buffer := make([]byte, len(text))
	copy(buffer, text)
	return string(buffer)
}
