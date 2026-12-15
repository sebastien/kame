package cli

// Presentation extracts only global controls, preserving option values and the
// literal tail. Args owns its backing array; all strings still borrow argv.
func Presentation(args []string) Invocation {
	inv := Invocation{Name: "@presentation", Directory: ".", Output: "ansi", OK: true}
	requestedJSON := false
	selected := ""
	var shellSource []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if inv.IsShell() {
			if KashSourceWidth(arg) != 0 {
				shellSource = args[i:]
				break
			}
			if arg == "-l" {
				arg = "--login"
			}
		}
		if arg == "--" {
			for j := i; j < len(args); j++ {
				inv.Args = append(inv.Args, args[j])
			}
			break
		}
		name, value, equals := arg, "", false
		for j := 0; j < len(arg); j++ {
			if arg[j] == '=' && len(arg) > 2 && arg[:2] == "--" {
				name, value, equals = arg[:j], arg[j+1:], true
				break
			}
		}
		if name == "--json" && !equals {
			name, value, equals = "--output", "json", true
		}
		if name == "-o" || name == "--output" || name == "--color" || name == "--diagnostic-format" {
			if !equals {
				if i+1 == len(args) {
					if inv.OK {
						inv.fail("OPT_NO_VALUE", "missing value for "+name)
					}
					break
				}
				i++
				value = args[i]
			}
			// Keep scanning after the first error for diagnostic output selection,
			// but never inspect a script's argument tail for --json.
			output := name == "-o" || name == "--output"
			requestedJSON = requestedJSON || output && value == "json"
			if !inv.OK {
				continue
			}
			if output {
				if value != "ansi" && value != "text" && value != "json" {
					inv.fail("OPT_VALUE_INVALID", "output must be ansi, text, or json")
				} else if selected != "" && selected != value {
					inv.fail("OPT_CONFLICT", "conflicting output modes")
				} else {
					selected, inv.Output, inv.JSON = value, value, value == "json"
				}
			} else {
				assignPresentationOption(&inv, name, value)
			}
			continue
		}
		inv.Args = append(inv.Args, arg)
		if OptionTakesValue(arg) && i+1 < len(args) {
			i++
			inv.Args = append(inv.Args, args[i])
		}
	}
	if !inv.OK {
		inv.JSON = requestedJSON
		return inv
	}
	for i := 0; i < len(inv.Args); i++ {
		arg := inv.Args[i]
		if arg == "--" {
			break
		}
		if arg == "-h" || arg == "--help" {
			inv.EarlyAction = "help"
		}
		if (arg == "-V" || arg == "--version") && inv.EarlyAction != "help" {
			inv.EarlyAction = "version"
		}
		if OptionTakesValue(arg) {
			i++
		}
	}
	inv.Args = append(inv.Args, shellSource...)
	if len(inv.Args) != 0 && inv.Args[0] == "do" {
		inv.HelpTopic = "do"
		if len(inv.Args) > 1 && inv.Args[1] != "help" && len(inv.Args[1]) != 0 && inv.Args[1][0] != '-' {
			inv.HelpTopic = inv.Args[1]
		}
	}
	return inv
}

// IsShell recognizes do shell only at the start of presentation-stripped argv.
func (inv *Invocation) IsShell() bool {
	return len(inv.Args) >= 2 && inv.Args[0] == "do" && inv.Args[1] == "shell"
}

// OptionTakesValue is shared with help/source dispatch. Never inspect the next
// argv token for global controls when it belongs to one of these options.
func OptionTakesValue(arg string) bool {
	return isBuildValueOption(arg) || arg == "-o" || arg == "--output" ||
		arg == "--color" || arg == "--diagnostic-format" || arg == "-l" || arg == "--lang" ||
		arg == "--entry" || arg == "--depth" || arg == "--indent" ||
		arg == "--indent-width" || arg == "--comment" || arg == "--picker"
}

func assignPresentationOption(inv *Invocation, option string, value string) {
	if option == "--color" {
		if value != "auto" && value != "always" && value != "never" {
			inv.fail("OPT_VALUE_INVALID", "color must be auto, always, or never")
			return
		}
		inv.Color = value
		return
	}
	if value != "human" && value != "plain" {
		inv.fail("OPT_VALUE_INVALID", "diagnostic format must be human or plain")
		return
	}
	inv.DiagnosticFormat = value
}
