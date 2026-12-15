package cli

import "strings"

// KashSourceWidth counts the words introducing the interpreter's single source.
// All subsequent words are literal script arguments, including "--".
func KashSourceWidth(arg string) int {
	switch arg {
	case "-c", "-lc", "-ic", "--command", "-f", "--file":
		return 2
	}
	if arg == "-" || strings.HasPrefix(arg, "--file=") || strings.HasPrefix(arg, "--command=") ||
		(!strings.HasPrefix(arg, "-") && !strings.Contains(arg, "=")) {
		return 1
	}
	return 0
}

// KashInterpreterArgs selects Kash and treats tokens following its source as
// script arguments, like a normal language interpreter. The returned slice is
// owned by mem.System; its strings borrow args or static storage. Without a
// source, -i/--interactive selects the REPL instead of reading stdin as source.
func KashInterpreterArgs(args []string) []string {
	return KashSessionArgs(args, false)
}

// KashSessionArgs defaults only a sourceless terminal invocation to the REPL.
func KashSessionArgs(args []string, terminal bool) []string {
	var result []string
	interactive := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "-l" || arg == "--login" {
			result = append(result, "--login")
			continue
		}
		if arg == "-lc" || arg == "-ic" {
			if arg == "-lc" {
				result = append(result, "--login")
			} else {
				result = append(result, "--interactive")
				interactive = true
			}
			arg = "-c"
		}
		if arg == "-il" || arg == "-li" {
			result = append(result, "--login", "--interactive")
			interactive = true
			continue
		}
		interactive = interactive || arg == "-i" || arg == "--interactive"
		if arg == "--lang" {
			if i+1 == len(args) {
				return append(result, arg)
			}
			i++
			continue
		}
		if strings.HasPrefix(arg, "--lang=") {
			continue
		}
		if width := KashSourceWidth(arg); width != 0 {
			result = append(result, "--lang=kash", arg)
			if width == 2 {
				i++
				if i == len(args) {
					return result
				}
				result = append(result, args[i])
			}
			return append(append(result, "--"), args[i+1:]...)
		}
		if OptionTakesValue(arg) {
			result = append(result, arg)
			if i+1 == len(args) {
				return result
			}
			i++
			result = append(result, args[i])
			continue
		}
		result = append(result, arg)
	}
	result = append(result, "--lang=kash")
	if interactive {
		return result
	}
	if terminal {
		return append(result, "--interactive")
	}
	return append(result, "-")
}
