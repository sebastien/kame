package main

import (
	"io"
	"kame/cli"
	"kame/host/posix"
	"kame/internal/mem"
	"kame/program"
	"os"
	"time"
)

// Invocation policy and lifecycle shared by the native command handlers.
var selectedOutput = "ansi"

var invocationHadDiagnostic bool

var formatHasResults bool
var presentationClock time.Time

func presentationNow() int64 { return int64(time.Since(presentationClock)) }

func applyInvocationPresentation(inv *cli.Invocation) {
	inv.Output, inv.JSON = selectedOutput, cliDiagnosticJSON
	inv.Color, inv.DiagnosticFormat = requestedDiagnosticColor, requestedDiagnosticFormat
}

func streamCommand(args []string) string {
	if len(args) > 0 && args[0] == "do" {
		if len(args) < 2 {
			return ""
		}
		command := args[1]
		if command == "kash" || command == "shell" {
			return "run"
		}
		if command == "run" || command == "render" || command == "cat" || command == "fmt" {
			return command
		}
		if command == "cache" || command == "tools" {
			inv := cli.Parse(command, args[2:])
			streaming := len(inv.Args) != 0 && ((command == "cache" && inv.Args[0] == "clean") || (command == "tools" && inv.Args[0] == "check"))
			inv.Free()
			if streaming {
				return command
			}
		}
		return ""
	}
	if cli.SelectsRun(args) || cli.AppendsCommands(args) {
		return "run"
	}
	if len(args) == 0 {
		candidates := cli.BuildSourceCandidates()
		found := false
		for i := range candidates {
			_, err := os.Stat(candidates[i])
			if err == nil {
				found = true
				break
			}
		}
		if !found {
			return ""
		}
	}
	return "build"
}

func hasDryRun(args []string) bool {
	for i := 0; i < len(args); i++ {
		if args[i] == "--" {
			break
		}
		if args[i] == "-n" || args[i] == "--dry-run" {
			return true
		}
		if cli.OptionTakesValue(args[i]) {
			i++
		}
	}
	return false
}

func tickCLIProgram(p *program.Program, wait int, errOut io.Writer, json bool) {
	if !json && dashboardCanDraw() {
		dashboardOutput, p.ObserveWork = errOut, observeNativeWork
	}
	p.Tick(wait)
	p.ObserveWork, dashboardOutput = nil, nil
	if posix.TerminalHandoffActive() && dashboardRows != 0 {
		clearDashboard(errOut)
	}
}

func resetInvocationPresentation() {
	invocationHadDiagnostic = false
	dashboardRows, dashboardLast = 0, 0
	mem.FreeString(mem.System, dashboardFrame)
	dashboardFrame = ""
	dashboardUnsafe, dashboardPending = false, false
	dashboardIdle = false
	dashboardDryRun = false
	dashboardCycle, dashboardCycleElapsed = 0, 0
	formatHasResults = false
	presentationClock = time.Now()
	dashboardStarted = 0
	dashboardLive = selectedOutput == "ansi" && !cliDiagnosticJSON && terminalDashboardAvailable()
}

func freeInvocationPresentation(out io.Writer) {
	emitTaskbar(out, 0, 0)
	taskbarEnabled = false
	clearDashboard(out)
	state := cli.ProgressState{Workers: workers, Outcomes: outcomes}
	state.Free(mem.System)
	workers, outcomes = state.Workers, state.Outcomes
	mem.FreeString(mem.System, dashboardSubject)
	dashboardSubject = ""
}

var (
	invocationCounts buildProgress

	stdoutColor bool
)
