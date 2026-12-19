package main

import (
	"io"
	"kame/cli"
	"kame/diagnostic"
	"kame/host/posix"
	"kame/internal/mem"
	"kame/lang/ast"
	"kame/lang/eval"
	"kame/lang/script"
	"kame/lang/source"
	"kame/operations"
	"kame/ownership"
	"kame/program"
	"os"
	"path"
	"slices"
	"strings"
)

// buildArguments is the shared, portable CLI grammar. The native CLI and the
// freestanding JavaScript wrapper parse argv with the same code.
type buildArguments = cli.Invocation

func runBuild(args []string, out io.Writer, errOut io.Writer) int {
	parsed := parseBuildArguments(args, errOut)
	defer parsed.Free()
	if !parsed.OK {
		return 2
	}
	if parsed.Watch {
		return runWatch(parsed, out, errOut)
	}
	// A bare primary invocation with no build source is a discoverability
	// opportunity: present the overview instead of a terse diagnostic.
	bare := len(args) == 0
	session := openBuildSession(parsed, errOut, !bare)
	defer session.Free()
	if session.Status != 0 {
		if bare && session.Source.Missing {
			writeTopHelp(out)
			return 0
		}
		return session.Status
	}
	if len(parsed.Targets) == 1 && parsed.Targets[0] == "clean" && !session.Program.HasTarget("clean") {
		cleanArgs := []string{"-C", parsed.Directory}
		if parsed.DryRun {
			cleanArgs = append(slices.Clone(cleanArgs), "--dry-run")
		} else {
			cleanArgs = slices.Clone(cleanArgs)
		}
		if parsed.JSON {
			cleanArgs = append(cleanArgs, "--json")
		}
		status := runClean(cleanArgs, out, errOut)
		mem.FreeSlice(nil, cleanArgs)
		return status
	}
	targets := selectTargets(session.Program, parsed.Targets)
	parsed.Targets = nil
	defer program.FreeStrings(mem.System, targets)
	if len(targets) == 0 {
		return reportNoDefault(session.Program, out, errOut, parsed.JSON)
	}
	return materializeTargets(session.Program, targets, out, errOut, parsed.JSON)
}

// selectTargets consumes the borrowed-operand slice and returns owned strings
// after shared assignment normalization and implicit default selection.
func selectTargets(p *program.Program, targets []string) []string {
	joined := p.NormalizeTargetOperands(targets)
	mem.FreeSlice(nil, targets)
	return joined
}

// reportNoDefault reports TGT_NO_DEFAULT when no target was requested and the
// program defines no "default". The available literal named targets are offered
// as a note so the user can choose one. It returns the CLI failure status.
func reportNoDefault(p *program.Program, out io.Writer, errOut io.Writer, json bool) int {
	note := "available targets: (none)"
	if names := p.NamedTargets(); len(names) != 0 {
		joined := strings.Join(names, ", ")
		note = "available targets: " + joined
		mem.FreeString(mem.System, joined)
		program.FreeStrings(mem.System, names)
	}
	d := diagnostic.Diagnostic{
		Code:     cloneCommandText("TGT_NO_DEFAULT"),
		Severity: diagnostic.Error,
		Message:  cloneCommandText("no target was requested and no default target is defined"),
		Owned:    true,
	}
	d.Notes = append(d.Notes, cloneCommandText(note))
	d.Tips = append(d.Tips, cloneCommandText("define a default target or name a target explicitly"))
	emitDiagnostic(diagnosticWriter(out, errOut, json), d, json, nil)
	d.Free(mem.System)
	return 1
}

type buildSession struct {
	Ledger      *outputLedger
	Source      buildSource
	Registry    *eval.Registry
	Parsed      *script.Script // Borrowed from Program after successful compilation.
	Program     *program.Program
	Status      int
	Discoveries []program.DeclarationSnapshot
}

type watchSessionConfig struct {
	Host              *posix.Host
	SharedHost        bool
	Services          *program.ServiceRetainer
	Generation        uint64
	RequestIDBase     int64
	EvalRequestIDBase int64
}

func openBuildSession(options buildArguments, errOut io.Writer, reportMissing bool) buildSession {
	return openBuildSessionForTools(options, errOut, reportMissing, false)
}

func openBuildSessionForTools(options buildArguments, errOut io.Writer, reportMissing bool, listTools bool) buildSession {
	return openBuildSessionForToolsWithConfig(options, errOut, reportMissing, listTools, nil)
}

func openBuildSessionForToolsWithConfig(options buildArguments, errOut io.Writer, reportMissing bool, listTools bool, watch *watchSessionConfig) buildSession {
	if options.Watch {
		// Diagnostic excerpts belong to the current load, including failed loads.
		restoreDiagnosticSources(nil)
	}
	configureDiagnosticPresentation(options)
	session := buildSession{Source: loadBuildSource(options, errOut, reportMissing)}
	if session.Source.Status != 0 {
		session.Status = session.Source.Status
		session.Discoveries, session.Source.Discoveries = session.Source.Discoveries, nil
		return session
	}
	// Capability roots and canonical file keys compare against an absolute
	// working directory; discovery above already resolved source names.
	directoryOwned := false
	if !path.IsAbs(options.Directory) {
		buffer := mem.AllocSlice[byte](mem.System, 4096, 4096)
		working, workingErr := os.Getwd()
		if workingErr == nil && working != "" {
			options.Directory = path.Join(working, options.Directory)
			directoryOwned = true
		}
		mem.FreeSlice(mem.System, buffer)
	}
	session.Registry = eval.NewRegistry(mem.System)
	if !operations.Register(session.Registry) {
		cliError(errOut, "HOST_FAIL", "cannot register standard operations")
		if directoryOwned {
			mem.FreeString(mem.System, options.Directory)
		}
		session.Free()
		session.Status = 1
		return session
	}
	defaultGrants := []eval.Grant{{Capability: eval.Read, Names: []string{options.Directory}}, {Capability: eval.Write, Names: []string{options.Directory}}, {Capability: eval.Run}}
	grants := effectiveGrants(options.Grants, defaultGrants, options.NoDefaultGrants || options.ExplicitGrantsOnly)
	environment := posix.Environment(mem.System)
	environment = mergeEnvironment(environment, options.Environment)
	// CompileMany remaps spans to authored offsets, not its combined parse text.
	var authored *source.Source
	if len(session.Source.Files) != 0 {
		authored = source.Borrow(mem.System, session.Source.Files[0].Name, session.Source.Files[0].Text)
	}
	defer authored.Free(mem.System)
	var buildHost *posix.Host
	if watch != nil && watch.Host != nil {
		buildHost = watch.Host
	} else {
		buildHost = posix.New(mem.System)
	}
	programOptions := program.Options{Host: buildHost, Directory: options.Directory, Shell: options.Shell, Jobs: options.Jobs, DryRun: options.DryRun, Force: options.Force, CacheDisabled: options.Force, Environment: environment, Defines: options.Defines, Parameters: options.Parameters, ToolOverrides: options.ToolOverrides, TimeoutMS: options.TimeoutMS, RetryCount: options.RetryCount, RetainBytes: options.RetainBytes, CaptureLimit: options.CaptureLimit, Verbose: options.Verbose, Grants: grants, ResolveTool: resolveBuildTool}
	programOptions.Watch = options.Watch
	if watch != nil {
		programOptions.SharedHost = watch.SharedHost
		programOptions.ServiceRetainer = watch.Services
		programOptions.ServiceGeneration = watch.Generation
		programOptions.RequestIDBase = watch.RequestIDBase
		programOptions.EvalRequestIDBase = watch.EvalRequestIDBase
	}
	programOptions.CompositionDiscoveries = session.Source.Discoveries
	programOptions.TrackTimings = true
	if ownership.Supported() {
		session.Ledger = mem.Alloc[outputLedger](mem.System)
		session.Ledger.Source = cleanupSource(&session.Source)
		session.Ledger.Store = ownership.New(mem.System, options.Directory)
		session.Ledger.Out, session.Ledger.Err, session.Ledger.JSON = cliDiagnosticOut, errOut, options.JSON
		programOptions.Ownership, programOptions.OwnershipState = recordProduction, session.Ledger
		programOptions.LockResources, programOptions.UnlockResources, programOptions.ResourcesState = lockProduction, unlockProduction, session.Ledger
		programOptions.AutomaticClean, programOptions.AutomaticCleanState = automaticClean, session.Ledger
	}
	compiled := program.CompileMany(mem.System, session.Source.Parts, session.Registry, programOptions)
	session.Discoveries, compiled.Discoveries = compiled.Discoveries, nil
	posix.FreeEnvironment(mem.System, environment)
	if compiled.Program == nil {
		if directoryOwned {
			mem.FreeString(mem.System, options.Directory)
		}
		for i := range compiled.Diagnostics {
			emitDiagnostic(diagnosticWriter(cliDiagnosticOut, errOut, cliDiagnosticJSON), compiled.Diagnostics[i], cliDiagnosticJSON, authored)
		}
		compiled.Free(mem.System)
		discoveries := session.Discoveries
		session.Discoveries = nil
		var failedSource buildSource
		if options.Watch {
			failedSource, session.Source = session.Source, buildSource{}
		}
		session.Free()
		session.Discoveries, session.Source = discoveries, failedSource
		session.Status = 1
		return session
	}
	if listTools {
		for i := range compiled.Program.Tools {
			compiled.Program.ResolveTool(compiled.Program.Tools[i].Name)
		}
	}
	if directoryOwned {
		mem.FreeString(mem.System, options.Directory)
	}
	for i := range compiled.Diagnostics {
		if compiled.Diagnostics[i].Severity == diagnostic.Warning {
			emitDiagnostic(diagnosticWriter(cliDiagnosticOut, errOut, cliDiagnosticJSON), compiled.Diagnostics[i], cliDiagnosticJSON, authored)
		}
	}
	session.Program = compiled.Program
	session.Parsed = compiled.Program.Parsed
	compiled.Free(mem.System)
	return session
}

func resolveBuildTool(a mem.Allocator, name string, cwd string, environment []string) string {
	_ = environment // Tool references use startup PATH, not recipe --env overrides.
	return posix.ResolveTool(a, name, cwd, nil)
}

func (s *buildSession) Free() {
	if s == nil {
		return
	}
	if s.Program != nil {
		s.Program.Free()
	}
	if s.Ledger != nil {
		s.Ledger.Store.Free()
		mem.Free(mem.System, s.Ledger)
	}
	if s.Registry != nil {
		s.Registry.Free()
	}
	for i := range s.Discoveries {
		s.Discoveries[i].Free(mem.System)
	}
	mem.FreeSlice(nil, s.Discoveries)
	freeBuildSource(&s.Source)
	*s = buildSession{}
}

func parseBuildArguments(args []string, errOut io.Writer) buildArguments {
	inv := cli.Parse("build", args)
	applyInvocationPresentation(&inv)
	if !inv.OK {
		cliError(errOut, inv.Error.Code, inv.Error.Message)
		inv.Free()
		return buildArguments{}
	}
	return inv
}

func writeAST(out io.Writer, lang string, name string, text string) int {
	return ast.WriteAST(out, lang, name, text)
}
