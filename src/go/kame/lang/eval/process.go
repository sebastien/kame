package eval

import (
	"kame/core"
	"kame/diagnostic"
	"kame/host"
	"kame/internal/mem"
	"kame/lang/expr"
	"kame/lang/source"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Progress is generation-owned: replaying an outer application must neither
// relaunch an earlier substitution nor let it consume a later completion.
type captureState struct {
	Program        *Program
	PredicateScope *Scope
	Predicates     []*expr.Expr
	OperandSlots   []core.Value
	Alloc          mem.Allocator
	Index          int
	Stage          int
	Stages         []core.Value
	Argv           []core.Value
	Input          string
	Output         string
	Append         bool
	Error          string
	ErrorAppend    bool
	ErrorMode      int
	Stderr         bool
	Setups         []core.Value
	Accepted       core.Value
	CapturePolicy  core.Value
	PolicyDone     bool // capture! policy evaluated once across suspension
	Environment    []core.Value
	Cwd            string
	Timeout        int64
	TTY            setupFlag // this stage's explicit tty:
	Foreground     setupFlag // this stage's explicit foreground:
	ID             int64
	Done           bool
	Async          bool
	Recovering     bool
	Value          core.Value
	Effects        []Effect
	WritePaths     []string
	Callables      map[int]*preparedCallable
	CallableStages []*functionStage
	GraphTerminal  *core.Completion
}

func freeCaptureState(a mem.Allocator, value any) {
	s := value.(*captureState)
	for _, stage := range s.CallableStages {
		stage.release()
	}
	for _, callable := range s.Callables {
		callable.free(a)
	}
	if s.GraphTerminal != nil {
		freeValueWithCallables(a, &s.GraphTerminal.Value)
		s.GraphTerminal.Diagnostic.Free(a)
	}
	if s.Program != nil {
		for i := range s.Program.StreamStates {
			if s.Program.StreamStates[i] == s {
				copy(s.Program.StreamStates[i:], s.Program.StreamStates[i+1:])
				s.Program.StreamStates = s.Program.StreamStates[:len(s.Program.StreamStates)-1]
				break
			}
		}
	}
	if s.PredicateScope != nil {
		s.PredicateScope.Free()
	}
	for i := range s.Predicates {
		expr.Free(a, s.Predicates[i])
	}
	mem.FreeSlice(nil, s.Predicates)
	for i := range s.OperandSlots {
		s.OperandSlots[i].Free(a)
	}
	mem.FreeSlice(nil, s.OperandSlots)
	freeValuesWithCallables(a, s.Argv)
	for i := range s.Stages {
		s.Stages[i].Free(a)
	}
	mem.FreeSlice(nil, s.Stages)
	mem.FreeString(a, s.Input)
	mem.FreeString(a, s.Output)
	mem.FreeString(a, s.Error)
	mem.FreeString(a, s.Cwd)
	for i := range s.Setups {
		s.Setups[i].Free(a)
	}
	mem.FreeSlice(nil, s.Setups)
	s.Accepted.Free(a)
	s.CapturePolicy.Free(a)
	for i := range s.Environment {
		s.Environment[i].Free(a)
	}
	mem.FreeSlice(nil, s.Environment)
	freeValueWithCallables(a, &s.Value)
	FreeEffects(a, s.Effects)
	for i := range s.WritePaths {
		mem.FreeString(a, s.WritePaths[i])
	}
	mem.FreeSlice(nil, s.WritePaths)
	mem.Free(a, s)
}

func (p *Program) capture(e *expr.Expr, c *Context) Result {
	if c.PurePredicate {
		return failure(c.Run, "KASH_PREDICATE_EFFECT", e.Span, "stream predicates cannot execute processes")
	}
	if c.Phase != EvaluatePhase {
		return failure(c.Run, "PHASE_INVALID", e.Span, "process execution is invalid in this phase")
	}
	if e.ActionPrefix == "$&(" {
		return p.startAsyncCapture(e, c)
	}
	if !e.Topology && hasProcessTopology(e) {
		return p.captureTopology(e, c)
	}
	previousInput, previousBackground := c.InputClosed, c.TerminalBackground
	if e.Async {
		c.TerminalBackground = p.Terminal && !previousInput && !c.RecordBody
	} else if e.Kind == expr.CommandCapture || e.TypedCapture {
		c.TerminalBackground = false
	}
	if e.Kind == expr.CommandCapture || e.TypedCapture || e.Async {
		c.InputClosed = true
	}
	r, handled, heads := p.localCommand(e, c)
	if !handled {
		if heads.hasLocalStages() && !e.Topology {
			c.InputClosed, c.TerminalBackground = previousInput, previousBackground
			return p.captureTopology(e, c)
		} else if !c.allowed(Run) && !outputOnlyGraph(e, heads) {
			r = failure(c.Run, "CAP_DENIED", e.Span, "command substitution requires run capability")
		} else {
			previousStart, previousEnd := c.operationStart, c.operationEnd
			c.operationStart, c.operationEnd = e.Span.Start, e.Span.End
			r = p.captureRequest(e, c, heads)
			c.operationStart, c.operationEnd = previousStart, previousEnd
		}
	}
	c.InputClosed, c.TerminalBackground = previousInput, previousBackground
	if e.ActionPrefix != "$?(" {
		return r
	}
	if p.DryRun {
		if r.Waiting || r.Diagnostic.Code != "" {
			return r
		}
		r.Free(c.Run)
		return Result{Completed: true}
	}
	if processFailureCanBeInspected(r.Diagnostic) {
		record := processFailureOutcome(c, e, r.Diagnostic, r.Value)
		r.Free(c.Run)
		return record
	}
	return r
}

func outputOnlyGraph(e *expr.Expr, heads commandHeads) bool {
	if !heads.hasLocalStages() {
		return false
	}
	for i, stage := range e.Items {
		if (stage.Kind == expr.CommandStage && !heads.localStage(i)) || stage.Text == "each" {
			return false
		}
	}
	return true
}

func (p *Program) captureRequest(e *expr.Expr, c *Context, heads commandHeads) Result {
	if c.Engine == nil {
		return failure(c.Run, "HOST_FAIL", e.Span, "process execution requires an execution host")
	}
	var state *captureState
	if stored := c.OperationState(); stored != nil {
		state = stored.(*captureState)
	}
	if state == nil {
		state = mem.Alloc[captureState](p.Alloc)
		state.Alloc = p.Alloc
		c.SetOperationState(state, freeCaptureState)
	}
	if state.Async {
		c.InputClosed = true
	}
	if e.Topology && state.Program == nil {
		state.Program, state.PredicateScope = p, c.Scope
		c.Scope.Retain()
		// Stream predicates run in a host callback without an engine context.
		// Record every signed source before dispatch; pure predicate calls may
		// reach closures that cannot report their own host-side observations.
		for i := range e.Items {
			if e.Items[i].Kind == expr.CommandMux && e.Items[i].Text == "filter" {
				for j := range p.SourceParts {
					c.observeSourcePart(j + 1)
				}
				break
			}
		}
		for i := range e.Items {
			var predicate *expr.Expr
			if e.Items[i].Kind == expr.CommandMux && e.Items[i].Text == "filter" {
				predicate = expr.Clone(state.Alloc, e.Items[i].Items[0])
			}
			state.Predicates = append(state.Predicates, predicate)
		}
		p.StreamStates = append(p.StreamStates, state)
	}
	for i := range state.Effects {
		effect := state.Effects[i]
		c.Effects = append(c.Effects, effect.clone())
	}
	for i := range state.WritePaths {
		c.WritePaths = append(c.WritePaths, owned(c.Run, state.WritePaths[i]))
	}
	if e.Topology || state.Stderr {
		for i := range state.Setups {
			output := host.PayloadText(state.Setups[i], host.FieldOutput)
			if output != "" {
				c.Emit(EffectProcessWrite, []byte(output))
			}
			errorPath := host.PayloadText(state.Setups[i], host.FieldError)
			if errorPath != "" {
				c.Emit(EffectProcessWrite, []byte(errorPath))
			}
			input := host.PayloadText(state.Setups[i], host.FieldInput)
			if e.Topology && !demandProcessInput(c, input) {
				return Result{Waiting: true}
			}
		}
	}
	if state.Recovering {
		if state.Output != "" {
			c.Emit(EffectProcessWrite, []byte(state.Output))
		}
		if state.Error != "" {
			c.Emit(EffectProcessWrite, []byte(state.Error))
		}
		return p.captureFallback(e, c)
	}
	if state.Stage == len(e.Items) && !demandProcessInput(c, state.Input) {
		return Result{Waiting: true}
	}
	if state.Done {
		if c.PrepareDeferred == e {
			return Result{}
		}
		if state.Output != "" {
			c.Emit(EffectProcessWrite, []byte(state.Output))
		}
		if state.Error != "" {
			c.Emit(EffectProcessWrite, []byte(state.Error))
		}
		return Result{Value: borrowValue(c.Run, state.Value)}
	}
	if state.ID != 0 {
		if state.Output != "" {
			c.Emit(EffectProcessWrite, []byte(state.Output))
		}
		if state.Error != "" {
			c.Emit(EffectProcessWrite, []byte(state.Error))
		}
		var completion core.Completion
		if len(state.CallableStages) == 0 {
			if c.Completion().RequestID != state.ID {
				return Result{Waiting: true}
			}
			completion = c.TakeCompletion()
		} else {
			joined, ready := state.joinCallableStages(c)
			if !ready {
				return Result{Waiting: true}
			}
			completion = joined
		}
		if completion.Diagnostic.Code != "" {
			r := Result{Diagnostic: completion.Diagnostic.Clone(c.Run)}
			completion.Diagnostic.Free(c.Run)
			if r.Diagnostic.Exit.Requested && e.Kind == expr.CommandCapture && completion.HasValue {
				captured := captureValue(c.Run, completion.Value, e.Span, true, false)
				if captured.Diagnostic.Code != "" {
					r.Free(c.Run)
					r = captured
				} else {
					r.Value = captured.Value
					if (e.ActionPrefix == "$?(" || c.captureListOutcome != nil) && inspectCaptureExit(r.Diagnostic) {
						outcome := captureGraphExit(c, e, completion.Value, state.Stages, r)
						if outcome.Diagnostic.Code != "" {
							r.Free(c.Run)
							r = outcome
						} else if e.ActionPrefix == "$?(" {
							r.Value.Free(c.Run)
							r.Value = outcome.Value
						} else {
							c.recordListOperand(e, outcome.Value, false)
							outcome.Free(c.Run)
						}
					}
				}
			}
			freeValueWithCallables(c.Run, &completion.Value)
			if r.Diagnostic.Span.Start == 0 && r.Diagnostic.Span.End == 0 {
				r.Diagnostic.Span.Start, r.Diagnostic.Span.End = e.Span.Start, e.Span.End
			}
			return p.captureRecovery(e, c, state, r)
		}
		if !completion.HasValue {
			return failure(c.Run, "HOST_FAIL", e.Span, "process completion omitted its result")
		}
		if (e.Kind == expr.CommandGraph || e.Kind == expr.CommandTest || e.Kind == expr.CommandResult) && !e.TypedCapture {
			// A statement streams bytes; only status is interpreted, never stdout.
			for i := range completion.Value.Record {
				if completion.Value.Record[i].Key == "stdout" {
					completion.Value.Record[i].Value.Free(c.Run)
					completion.Value.Record[i].Value = core.NewString(c.Run, "")
				}
				if completion.Value.Record[i].Key == "stdoutTruncated" {
					completion.Value.Record[i].Value.Bool = false
				}
			}
		}
		outcome := e.ActionPrefix == "$?("
		r := captureValue(c.Run, completion.Value, e.Span, e.AcceptExit || e.Kind == expr.CommandTest || (outcome && len(e.Body) == 0), e.TypedCapture)
		if e.Topology && r.Diagnostic.Code == "RECIPE_FAIL" {
			stages := host.PayloadStages(completion.Value)
			for i := range stages {
				if i < len(e.Items) && e.Items[i].Kind == expr.CommandMux && host.PayloadInt(stages[i], "status") == host.PayloadInt(completion.Value, "status") {
					status := int(host.PayloadInt(stages[i], "status"))
					if status == 125 && (e.Items[i].Text == "out" || e.Items[i].Text == "err") {
						r.Free(c.Run)
						r = failure(c.Run, "HOST_FAIL", e.Items[i].Span, "presentation output delivery failed")
						break
					}
					if (status >= StreamEncoding && status <= StreamPredicateFailure) || status == StreamBufferLimit {
						r.Free(c.Run)
						r = streamFailure(c, status, e.Items[i].Span)
						break
					}
				}
			}
		}
		if (e.Kind == expr.CommandResult || e.Kind == expr.CommandGraph) && r.Diagnostic.Code == "" {
			r.Value.Free(c.Run)
			r = processResult(c.Run, completion.Value, e.Span)
			if r.Diagnostic.Code == "" && e.TypedCapture {
				r = typedCapturedResult(c, r, completion.Value, state.CapturePolicy, e.Span)
			}
			if r.Diagnostic.Code == "" && e.Topology {
				r = processGraphResult(c.Run, r, e, completion.Value, state.Stages)
			}
		}
		if e.Kind == expr.CommandTest && r.Diagnostic.Code == "" {
			r.Value.Free(c.Run)
			r.Value = core.Value{Kind: core.Bool, Bool: host.EffectiveStatus(completion.Value) == 0 && host.PayloadInt(completion.Value, "signal") == 0}
		}
		if outcome && r.Diagnostic.Code == "" {
			captured := r.Value
			r = captureOutcome(c, e, completion.Value, captured)
			if e.Topology && r.Diagnostic.Code == "" {
				r = processGraphResult(c.Run, r, e, completion.Value, state.Stages)
			}
			captured.Free(c.Run)
		}
		if r.Diagnostic.Code == "RECIPE_FAIL" && !r.Diagnostic.Protected {
			c.handledFinalizerFailure()
			stages := host.PayloadStages(completion.Value)
			for i := range stages {
				if i >= len(e.Items) {
					break
				}
				if status := host.EffectiveStatus(stages[i]); status != 0 && (!e.Topology || status == host.EffectiveStatus(completion.Value)) {
					r.Diagnostic.Span.Start, r.Diagnostic.Span.End = e.Items[i].Span.Start, e.Items[i].Span.End
				}
			}
		}
		if operand := c.captureListOutcome; operand != nil && operand.graph == e &&
			(r.Diagnostic.Code == "" || (eligibleCommandExit(r.Diagnostic) && len(e.Body) == 0)) {
			record := captureOutcome(c, e, completion.Value, r.Value)
			if e.Topology && record.Diagnostic.Code == "" {
				record = processGraphResult(c.Run, record, e, completion.Value, state.Stages)
			}
			c.recordListOperand(e, record.Value, false)
			record.Free(c.Run)
		}
		if c.asyncHandle != nil && (r.Diagnostic.Code == "" || (eligibleCommandExit(r.Diagnostic) && len(e.Body) == 0)) {
			c.asyncHandle.recordOutcome(c, e, completion.Value, state.Stages)
		}
		freeValueWithCallables(c.Run, &completion.Value)
		if r.Diagnostic.Code == "" {
			if IsProcessResult(r.Value) {
				// Plain status records are finished; suspended blocks can share them.
				r.Value.Share(c.Run)
			}
			state.Value, state.Done = borrowValue(state.Alloc, r.Value), true
		}
		return p.captureRecovery(e, c, state, r)
	}
	if e.TypedCapture && !state.PolicyDone {
		if e.CapturePolicy == nil {
			return failure(c.Run, "EXPR_INVALID", e.Span, "capture policy is missing")
		}
		if !p.DryRun {
			before, beforePaths := len(c.Effects), len(c.WritePaths)
			previous := c.sequencedOperand
			c.sequencedOperand = true
			r := p.commandWord(e.CapturePolicy, c, "capture policy")
			c.sequencedOperand = previous
			if r.Waiting || r.Diagnostic.Code != "" {
				return r
			}
			rememberArgumentEffects(state, c, before, beforePaths)
			policy := normalizeCapturePolicy(c, r.Value, e.CapturePolicy.Span)
			r.Free(c.Run)
			if policy.Diagnostic.Code != "" {
				return policy
			}
			state.CapturePolicy = policy.Value.Clone(state.Alloc)
			policy.Free(c.Run)
		}
		state.PolicyDone = true
	}
	for state.Stage < len(e.Items) {
		stage := e.Items[state.Stage]
		emitter := heads.emitters[state.Stage]
		callable := heads.callables[state.Stage]
		historyScope := heads.history[state.Stage]
		typedArgs := heads.localStage(state.Stage)
		head := heads.typed[state.Stage]
		commandHead := expr.CommandHead(stage)
		if stage.Kind == expr.CommandMux {
			state.Stages = append(state.Stages, core.NewList(state.Alloc, nil))
			setup := host.StageSetupPayload(state.Alloc, "", 0, nil)
			if stage.Text == "tee" {
				if len(stage.Items) == 0 {
					setup.Free(state.Alloc)
					return failure(c.Run, "EXPR_INVALID", stage.Span, "tee requires a path")
				}
				before := len(c.Effects)
				beforePaths := len(c.WritePaths)
				r := p.commandPathWord(stage.Items[0], c, "redirection")
				if r.Waiting || r.Diagnostic.Code != "" {
					setup.Free(state.Alloc)
					return r
				}
				rememberArgumentEffects(state, c, before, beforePaths)
				text, ok := processScalar(c.Run, r.Value)
				r.Free(c.Run)
				if !ok || text == "" {
					mem.FreeString(c.Run, text)
					setup.Free(state.Alloc)
					return failure(c.Run, "EXPR_INVALID", stage.Span, "tee requires one nonempty scalar path without NUL bytes")
				}
				cwd := state.Cwd
				if cwd == "" {
					cwd = c.commandDirectory()
				}
				resolved := canonicalPath(state.Alloc, cwd, text)
				mem.FreeString(c.Run, text)
				if !c.Allows(Write, resolved) {
					mem.FreeString(state.Alloc, resolved)
					setup.Free(state.Alloc)
					return failure(c.Run, "CAP_DENIED", stage.Span, "redirection access denied")
				}
				host.ConfigureRedirections(state.Alloc, &setup, "", resolved, stage.Bool)
				c.Emit(EffectProcessWrite, []byte(resolved))
				mem.FreeString(state.Alloc, resolved)
			}
			state.Setups = append(state.Setups, setup)
			state.Stage++
			continue
		}
		for state.Index < len(stage.Items) {
			word := stage.Items[state.Index]
			if word.Kind == expr.CommandOperand {
				if typedArgs {
					return failure(c.Run, "EXPR_INVALID", word.Span, "callable command cannot use a live stream operand")
				}
				if len(state.Argv) == 0 {
					return failure(c.Run, "EXPR_INVALID", word.Span, "live stream operand cannot be an executable")
				}
				slot := []core.Value{{Kind: core.Int, Int: int64(state.Index + 1)}, {Kind: core.Int, Int: int64(len(state.Argv))}}
				state.OperandSlots = append(state.OperandSlots, core.NewList(state.Alloc, slot))
				state.Argv = append(state.Argv, core.NewString(state.Alloc, "<stream>"))
				state.Index++
				continue
			}
			if word.Kind == expr.CommandSetup {
				kind, valid := expr.ClassifySetupKey(word.Text)
				if !valid {
					return failure(c.Run, "EXPR_INVALID", word.Span, "invalid process setup key")
				}
				// Computed environments may fetch credentials. A dry-run defers
				// this runtime boundary instead of demanding or fabricating a record.
				if (kind == expr.SetupEnvRecord || kind == expr.SetupAcceptExit) && p.DryRun {
					state.Index++
					continue
				}
				before := len(c.Effects)
				beforePaths := len(c.WritePaths)
				r := p.commandWord(word.Items[0], c, "setup "+word.Text+":")
				if kind == expr.SetupCwd {
					r = p.expandCommandHome(word.Items[0], c, r, false)
				}
				if r.Waiting || r.Diagnostic.Code != "" {
					return r
				}
				rememberArgumentEffects(state, c, before, beforePaths)
				switch kind {
				case expr.SetupAcceptExit:
					if !host.ValidAcceptedExits(r.Value) {
						r.Free(c.Run)
						return failure(c.Run, "EXPR_INVALID", word.Span, "accept-exit requires distinct integers from 1 through 255")
					}
					state.Accepted = r.Value.Clone(state.Alloc)
					r.Free(c.Run)
					state.Index++
					continue
				case expr.SetupEnvRecord:
					if !validProcessEnvironment(r.Value) {
						r.Free(c.Run)
						return failure(c.Run, "EXPR_INVALID", word.Span, "stage env requires a record of valid environment names and string values without NUL")
					}
					for i := range r.Value.Record {
						field := r.Value.Record[i]
						state.Environment = append(state.Environment, core.NewString(state.Alloc, field.Key+"="+field.Value.Text))
					}
					r.Free(c.Run)
					state.Index++
					continue
				case expr.SetupTTY, expr.SetupForeground:
					d := p.terminalSetup(state, kind, r.Value, literalSetupWord(word.Items[0]), word.Span, c)
					r.Free(c.Run)
					if d.Diagnostic.Code != "" {
						return d
					}
					state.Index++
					continue
				case expr.SetupTimeout:
					timeout, ok := stageTimeout(r.Value, literalSetupWord(word.Items[0]))
					r.Free(c.Run)
					if !ok {
						return failure(c.Run, "EXPR_INVALID", word.Span, "stage timeout requires positive finite seconds")
					}
					state.Timeout = timeout
					state.Index++
					continue
				case expr.SetupAsync:
					if r.Value.Kind != core.Bool {
						r.Free(c.Run)
						return failure(c.Run, "EXPR_INVALID", word.Span, "async setup requires a boolean")
					}
					async := r.Value.Bool
					r.Free(c.Run)
					state.Async = async
					if async {
						c.InputClosed = true
					}
					state.Index++
					continue
				}
				text, ok := processScalar(c.Run, r.Value)
				r.Free(c.Run)
				if !ok {
					return failure(c.Run, "EXPR_INVALID", word.Span, "stage setup requires one scalar without NUL bytes")
				}
				if kind == expr.SetupCwd {
					if text == "" {
						mem.FreeString(c.Run, text)
						return failure(c.Run, "EXPR_INVALID", word.Span, "stage cwd must not be empty")
					}
					state.Cwd = canonicalPath(state.Alloc, c.commandDirectory(), text)
				} else {
					state.Environment = append(state.Environment, core.NewString(state.Alloc, word.Text+"="+text))
				}
				mem.FreeString(c.Run, text)
				state.Index++
				continue
			}
			if word.Kind == expr.CommandRedirection {
				if word.Text == "2>&1" {
					if state.ErrorMode != 0 {
						return failure(c.Run, "EXPR_INVALID", word.Span, "duplicate stderr redirection")
					}
					// A stdout disposition already parsed for this stage makes the
					// alias copy that destination; otherwise stdout is still the
					// presentation sink that a later disposition may replace.
					if state.Output != "" || word.Bool {
						state.ErrorMode = host.StderrStdout
					} else {
						state.ErrorMode = host.StderrPresentation
					}
					state.Index++
					continue
				}
				before := len(c.Effects)
				beforePaths := len(c.WritePaths)
				r := p.commandPathWord(word.Items[0], c, "redirection")
				if r.Waiting || r.Diagnostic.Code != "" {
					return r
				}
				rememberArgumentEffects(state, c, before, beforePaths)
				text, ok := processScalar(c.Run, r.Value)
				r.Free(c.Run)
				if !ok || text == "" {
					mem.FreeString(c.Run, text)
					return failure(c.Run, "EXPR_INVALID", word.Span, "redirection requires one nonempty scalar path without NUL bytes")
				}
				if word.Text == "<" {
					state.Input = owned(state.Alloc, text)
				} else if word.Text == "2>" || word.Text == "2>>" {
					if state.ErrorMode != 0 {
						mem.FreeString(c.Run, text)
						return failure(c.Run, "EXPR_INVALID", word.Span, "duplicate stderr redirection")
					}
					state.Error, state.ErrorAppend = owned(state.Alloc, text), word.Text == "2>>"
					state.ErrorMode = host.StderrFile
				} else {
					state.Output, state.Append = owned(state.Alloc, text), word.Text == ">>"
				}
				mem.FreeString(c.Run, text)
				state.Index++
				continue
			}
			if typedArgs {
				if word != commandHead && historyScope == "" {
					before, beforePaths := len(c.Effects), len(c.WritePaths)
					r := p.commandArg(word, c, state.Cwd, true)
					if r.Waiting || r.Completed || r.Diagnostic.Code != "" {
						return r
					}
					rememberArgumentEffects(state, c, before, beforePaths)
					if word.CommandGlob || word.Bool && strings.HasPrefix(word.Parts[0].Form, "$...") {
						if r.Value.Kind != core.List {
							r.Free(c.Run)
							return failure(c.Run, "EXPR_INVALID", word.Span, "list spread requires a list")
						}
						for _, item := range r.Value.List {
							state.Argv = append(state.Argv, borrowValue(state.Alloc, item))
						}
					} else {
						state.Argv = append(state.Argv, borrowValue(state.Alloc, r.Value))
					}
					r.Free(c.Run)
				}
				state.Index++
				continue
			}
			before := len(c.Effects)
			beforePaths := len(c.WritePaths)
			destination := "argument"
			if len(state.Argv) == 0 {
				destination = "command head"
			}
			if len(state.Argv) == 0 && p.CommandAlias != nil && literalSetupWord(word) && !strings.ContainsRune(word.Parts[0].Text, '/') {
				if prefix := p.CommandAlias(p.CommandAliasState, word.Parts[0].Text); len(prefix) != 0 {
					for _, argument := range prefix {
						state.Argv = append(state.Argv, argument.Clone(state.Alloc))
					}
					state.Index++
					continue
				}
			}
			var r Result
			if len(state.Argv) == 0 && head != nil {
				r.Value = borrowValue(c.Run, *head)
				r = p.expandCommandHome(word, c, r, false)
			} else {
				r = p.commandArg(word, c, state.Cwd, destination == "argument")
			}
			if r.Waiting || r.Completed || r.Diagnostic.Code != "" {
				return r
			}
			rememberArgumentEffects(state, c, before, beforePaths)
			spread := word.Bool && strings.HasPrefix(word.Parts[0].Form, "$...")
			if spread && r.Value.Kind != core.List {
				r.Free(c.Run)
				return failure(c.Run, "EXPR_INVALID", word.Span, "list spread requires a flat list of scalar arguments")
			}
			if len(state.Argv) == 0 {
				if stage.Kash && literalSetupWord(word) {
					if tool, explicit := strings.CutPrefix(r.Value.Text, "x/"); explicit {
						value := core.NewString(c.Run, tool)
						r.Free(c.Run)
						r.Value = value
					}
				}
				executable := r.Value
				if spread {
					if len(r.Value.List) == 0 {
						r.Free(c.Run)
						return failure(c.Run, "EXPR_INVALID", word.Span, "command list spread requires a nonempty list")
					}
					executable = r.Value.List[0]
				}
				if !executable.IsPathText() || executable.Text == "" || strings.IndexByte(executable.Text, 0) >= 0 {
					r.Free(c.Run)
					return failure(c.Run, "EXPR_INVALID", word.Span, "executable requires one nonempty string or path without NUL")
				}
			}
			if r.Value.Kind == core.Nil && len(state.Argv) != 0 {
				// A standalone nil argument contributes no argument.
				state.Index++
				continue
			}
			if r.Value.Kind == core.List {
				for i := range r.Value.List {
					if !appendArgument(state, r.Value.List[i]) {
						r.Free(c.Run)
						return failure(c.Run, "EXPR_INVALID", word.Span, "command argument requires a scalar without NUL bytes")
					}
				}
			} else if !appendArgument(state, r.Value) {
				r.Free(c.Run)
				return failure(c.Run, "EXPR_INVALID", word.Span, "command argument requires a scalar without NUL bytes")
			}
			r.Free(c.Run)
			state.Index++
		}
		cwd := state.Cwd
		if cwd == "" {
			cwd = c.commandDirectory()
		}
		if !typedArgs && (len(state.Argv) == 0 || state.Argv[0].Text == "") {
			return failure(c.Run, "EXPR_INVALID", stage.Span, "expected nonempty executable")
		}
		if !typedArgs && state.Argv[0].ToolName() == "" && strings.IndexByte(state.Argv[0].Text, '/') >= 0 {
			resolved := canonicalPath(state.Alloc, cwd, state.Argv[0].Text)
			state.Argv[0].Free(state.Alloc)
			state.Argv[0] = core.Value{Kind: core.String, Text: resolved}
		}
		headSpan := stage.Span
		for i := range stage.Items {
			if stage.Items[i].Kind == expr.CommandWord {
				headSpan = stage.Items[i].Span
				break
			}
		}
		if !typedArgs && !p.DryRun {
			toolName := state.Argv[0].ToolName()
			if toolName == "" {
				toolName = state.Argv[0].Text
			}
			if stage.Kash && !strings.ContainsRune(toolName, '/') && !authorizeExecutable(c, toolName) {
				return failure(c.Run, "CAP_DENIED", headSpan, "executable access denied; PATH lookup requires unrestricted run capability")
			}
			previousCwd := c.Cwd
			if p.SessionTool != nil {
				c.Cwd = cwd
			}
			tool := c.TrackedTool(toolName, headSpan)
			c.Cwd = previousCwd
			if tool.Waiting {
				return tool
			}
			if tool.Diagnostic.Code != "" {
				return p.captureRecovery(e, c, state, tool)
			}
			state.Argv[0].Free(state.Alloc)
			state.Argv[0] = tool.Value
		}
		if !typedArgs && !authorizeExecutable(c, state.Argv[0].Text) {
			return failure(c.Run, "CAP_DENIED", stage.Span, "executable access denied; PATH lookup requires unrestricted run capability")
		}
		for i := range stage.Items {
			word := stage.Items[i]
			if word.Kind != expr.CommandRedirection || word.Text == "2>&1" {
				continue
			}
			text, capability := state.Output, Write
			if word.Text == "<" {
				text, capability = state.Input, Read
			} else if word.Text == "2>" || word.Text == "2>>" {
				text = state.Error
			}
			resolved := canonicalPath(state.Alloc, cwd, text)
			if !c.Allows(capability, resolved) {
				mem.FreeString(state.Alloc, resolved)
				return failure(c.Run, "CAP_DENIED", word.Span, "redirection access denied")
			}
			mem.FreeString(state.Alloc, text)
			if word.Text == "<" {
				state.Input = resolved
			} else if word.Text == "2>" || word.Text == "2>>" {
				state.Error = resolved
			} else {
				state.Output = resolved
			}
		}
		if e.Topology && !demandProcessInput(c, state.Input) {
			return Result{Waiting: true}
		}
		timeout := state.Timeout
		if timeout == 0 {
			timeout = c.TimeoutMS
		}
		if c.PrepareDeferred == e && state.Cwd == "" && c.StageDirectory == "" {
			cwd = ""
		}
		setup := host.StageSetupPayload(state.Alloc, cwd, timeout, state.Environment)
		if historyScope != "" && !p.DryRun {
			host.ConfigureEmission(state.Alloc, &setup, []byte(p.SessionHistory(historyScope)), false)
		}
		if emitter != nil {
			r := p.prepareEmittedStage(emitter, state, c, stage)
			if r.Waiting || r.Completed || r.Diagnostic.Code != "" {
				setup.Free(state.Alloc)
				return r
			}
			host.ConfigureEmission(state.Alloc, &setup, r.Value.Bytes, emitter.OperationName == "err!")
			r.Free(c.Run)
		}
		if callable != nil {
			if state.Callables == nil {
				state.Callables = make(map[int]*preparedCallable)
			}
			state.Callables[state.Stage] = &preparedCallable{callee: borrowValue(state.Alloc, *callable), args: state.Argv, span: headSpan}
			state.Argv = nil
		}
		if c.PrepareDeferred != e {
			setStageEnvironment(state.Alloc, &setup, c)
		}
		state.Setups = append(state.Setups, setup)
		terminalStageSetup(state, &state.Setups[len(state.Setups)-1])
		if state.Accepted.Kind == core.List {
			setup := &state.Setups[len(state.Setups)-1]
			setup.Record = append(setup.Record, core.RecordField{Key: owned(state.Alloc, "acceptExit"), Value: state.Accepted})
			state.Accepted = core.Value{}
		}
		if len(state.OperandSlots) != 0 {
			setup := &state.Setups[len(state.Setups)-1]
			setup.Record = append(setup.Record, core.RecordField{Key: owned(state.Alloc, "operandSlots"), Value: core.NewList(state.Alloc, state.OperandSlots)})
			for i := range state.OperandSlots {
				state.OperandSlots[i].Free(state.Alloc)
			}
			mem.FreeSlice(nil, state.OperandSlots)
			state.OperandSlots = nil
		}
		if state.ErrorMode != 0 {
			state.Stderr = true
			host.ConfigureStderr(state.Alloc, &state.Setups[len(state.Setups)-1], state.Error, state.ErrorAppend, state.ErrorMode)
		}
		mem.FreeString(state.Alloc, state.Error)
		state.Error, state.ErrorAppend, state.ErrorMode = "", false, 0
		if e.Topology {
			host.ConfigureRedirections(state.Alloc, &state.Setups[len(state.Setups)-1], state.Input, state.Output, state.Append)
			mem.FreeString(state.Alloc, state.Input)
			mem.FreeString(state.Alloc, state.Output)
			state.Input, state.Output, state.Append = "", "", false
		}
		mem.FreeString(state.Alloc, state.Cwd)
		state.Cwd, state.Timeout = "", 0
		for i := range state.Environment {
			state.Environment[i].Free(state.Alloc)
		}
		mem.FreeSlice(nil, state.Environment)
		state.Environment = nil
		argv := core.Value{Kind: core.List, List: state.Argv}
		argv.Share(state.Alloc)
		state.Stages = append(state.Stages, argv)
		state.Argv = nil
		state.Stage++
		state.Index = 0
	}
	if c.PrepareDeferred == e {
		p.appendDefer(e, c, state)
		state.Done = true
		return Result{}
	}
	if p.DryRun {
		if state.Async || e.Async {
			return Result{Value: core.Value{Kind: core.Process, Handle: p}}
		}
		if e.Kind == expr.CommandTest {
			return Result{Value: core.Value{Kind: core.Bool, Bool: false}}
		}
		if e.ActionPrefix == "$?(" {
			return Result{Completed: true}
		}
		if e.Kind == expr.CommandResult || e.Kind == expr.CommandGraph {
			fields := []core.RecordField{{Key: "status", Value: core.Value{Kind: core.Int}}}
			completion := core.NewRecord(c.Run, fields)
			r := processResult(c.Run, completion, e.Span)
			completion.Free(c.Run)
			return r
		}
		return Result{Value: core.NewString(c.Run, "")}
	}
	if !demandProcessInput(c, state.Input) {
		return Result{Waiting: true}
	}
	inputRoot := 0
	if e.Topology {
		inputRoot = e.InputRoot
	}
	defaultInput := !c.InputClosed && !c.RecordBody && !state.Async && !e.Async && inputRoot >= 0 && state.Input == ""
	if heads.emits(inputRoot) {
		defaultInput = false
	}
	if defaultInput && e.Topology && host.PayloadText(state.Setups[inputRoot], host.FieldInput) != "" {
		defaultInput = false
	}
	stage := c.functionStage
	inheritInput := defaultInput && p.InputSupplied && (stage == nil || stage.borrowedInput)
	var parent host.ProcessStageParent
	if stage != nil {
		parent = host.ProcessStageParent{
			Graph: stage.graph, Index: stage.index, Input: defaultInput && stage.graphInput && !stage.inputEOF,
			Stdout: e.Kind != expr.CommandCapture && !e.TypedCapture && e.ActionPrefix != "$?(" && c.commandOutput == nil,
			Stderr: !host.PayloadBool(state.CapturePolicy, "stderr"),
		}
	}
	// The callable reads borrowed stdin through the record reader, which
	// preserves the descriptor's unread bytes and supports cancellation.
	borrowedInput := inheritInput && state.Callables[inputRoot] != nil
	inheritInput = inheritInput && !borrowedInput
	configured := inheritInput || stage != nil || (c.commandDirectory() != "" && c.commandDirectory() != p.DefinitionCwd)
	for i := range e.Items {
		for j := range e.Items[i].Items {
			if e.Items[i].Items[j].Kind == expr.CommandSetup {
				configured = true
			}
		}
	}
	var payload core.Value
	if e.Topology || configured || state.Stderr || c.HasCommandEnvironment() || c.TimeoutMS != 0 || len(state.Stages) > 1 || state.Input != "" || state.Output != "" || e.Kind == expr.CommandGraph || e.Kind == expr.CommandTest || e.Kind == expr.CommandResult || e.AcceptExit || e.ActionPrefix == "$?(" {
		payload = host.PipelinePayload(c.Run, state.Stages)
	} else {
		payload = host.ArgvPayload(c.Run, state.Stages[0].List)
	}
	if e.Topology {
		var kinds, edges, framed []core.Value
		workers := false
		for i := range e.Items {
			kind := ""
			if e.Items[i].Kind == expr.CommandMux {
				kind = streamKind(e.Items[i].Text)
			} else if host.PayloadEmits(state.Setups[i]) {
				kind = "emit"
			} else if state.Callables[i] != nil {
				kind = "callable"
			}
			if e.Items[i].Each {
				kind, workers = "each", true
			}
			kinds = append(kinds, core.NewString(c.Run, kind))
		}
		for i := range e.StreamKinds {
			framed = append(framed, core.Value{Kind: core.Bool, Bool: e.StreamKinds[i] == 1})
		}
		payload.Record = append(payload.Record, core.RecordField{Key: owned(c.Run, "framed"), Value: core.NewList(c.Run, framed)})
		mem.FreeSlice(nil, framed)
		for i := range e.Edges {
			connection := e.Edges[i]
			edge := []core.Value{{Kind: core.Int, Int: int64(connection.From)}, {Kind: core.Int, Int: int64(connection.To)}}
			value := core.NewList(c.Run, edge)
			if connection.Argument != 0 {
				actual := 0
				slots := host.PayloadList(state.Setups[connection.To], "operandSlots")
				for j := range slots {
					if len(slots[j].List) == 2 && slots[j].List[0].Int == int64(connection.Argument) {
						actual = int(slots[j].List[1].Int)
					}
				}
				if actual == 0 {
					value.Free(c.Run)
					payload.Free(c.Run)
					for j := range kinds {
						kinds[j].Free(c.Run)
					}
					mem.FreeSlice(nil, kinds)
					for j := range edges {
						edges[j].Free(c.Run)
					}
					mem.FreeSlice(nil, edges)
					return failure(c.Run, "KASH_DOUBLE_CONSUME", e.Span, "live operand lost its expanded argument slot")
				}
				value.List = append(value.List, core.Value{Kind: core.Int, Int: int64(actual)})
			}
			edges = append(edges, value)
		}
		host.ConfigureTopology(c.Run, &payload, kinds, edges)
		var buffers, overflows, itemLimits, orders []core.Value
		configuredBuffer, lossy, ordered := false, false, false
		collect := e.StreamFailure == 2
		for i := range e.Items {
			budget := int64(0)
			if e.Items[i].Kind == expr.CommandMux {
				budget = e.Items[i].Int
			}
			if budget != 0 {
				configuredBuffer = true
			}
			buffers = append(buffers, core.Value{Kind: core.Int, Int: budget})
			overflows = append(overflows, core.Value{Kind: core.Int, Int: int64(e.Items[i].StreamOverflow)})
			itemLimits = append(itemLimits, core.Value{Kind: core.Int, Int: int64(e.Items[i].BufferItems)})
			if e.Items[i].StreamOverflow != 0 {
				lossy = true
			}
			orders = append(orders, core.Value{Kind: core.Int, Int: int64(e.Items[i].StreamOrder)})
			if e.Items[i].StreamOrder != 0 {
				ordered = true
			}
		}
		if configuredBuffer || ordered || collect || workers {
			payload.Record = append(payload.Record, core.RecordField{Key: owned(c.Run, "buffers"), Value: core.NewList(c.Run, buffers)})
		}
		if ordered || collect || workers {
			payload.Record = append(payload.Record, core.RecordField{Key: owned(c.Run, "orders"), Value: core.NewList(c.Run, orders)})
		}
		if collect || workers {
			policy := int64(0)
			if collect {
				policy = 1
			}
			payload.Record = append(payload.Record, core.RecordField{Key: owned(c.Run, "failurePolicy"), Value: core.Value{Kind: core.Int, Int: policy}})
		}
		if lossy || ordered || collect || workers {
			payload.Record = append(payload.Record, core.RecordField{Key: owned(c.Run, "overflows"), Value: core.NewList(c.Run, overflows)})
			payload.Record = append(payload.Record, core.RecordField{Key: owned(c.Run, "bufferItems"), Value: core.NewList(c.Run, itemLimits)})
		}
		mem.FreeSlice(nil, buffers)
		mem.FreeSlice(nil, overflows)
		mem.FreeSlice(nil, itemLimits)
		mem.FreeSlice(nil, orders)
		for i := range kinds {
			kinds[i].Free(c.Run)
		}
		mem.FreeSlice(nil, kinds)
		for i := range edges {
			edges[i].Free(c.Run)
		}
		mem.FreeSlice(nil, edges)
	}
	if state.Input != "" || state.Output != "" {
		host.ConfigureRedirections(c.Run, &payload, state.Input, state.Output, state.Append)
	}
	mode := "closed"
	if inheritInput {
		mode = "invocation"
		c.UnvalidatedRead()
	}
	payload.Record = append(payload.Record, core.RecordField{Key: owned(c.Run, "inputMode"), Value: core.NewString(c.Run, mode)})
	if inheritInput {
		payload.Record = append(payload.Record, core.RecordField{Key: owned(c.Run, "inputRoot"), Value: core.Value{Kind: core.Int, Int: int64(inputRoot)}})
	}
	if stage != nil {
		host.ConfigureStageParent(c.Run, &payload, parent)
		if parent.Input {
			payload.Record = append(payload.Record, core.RecordField{Key: owned(c.Run, "inputRoot"), Value: core.Value{Kind: core.Int, Int: int64(inputRoot)}})
		}
	}
	if e.Kind == expr.CommandGraph || e.Kind == expr.CommandTest || e.Kind == expr.CommandResult {
		payload.Record = append(payload.Record, core.RecordField{Key: owned(c.Run, "stream"), Value: core.Value{Kind: core.Bool, Bool: true}})
	}
	if e.AcceptExit {
		payload.Record = append(payload.Record, core.RecordField{Key: owned(c.Run, "acceptExit"), Value: core.Value{Kind: core.Bool, Bool: true}})
	}
	// Capture, background, cleanup and record-fed graphs keep their pipes; the
	// same boundaries that close invocation input exclude the terminal. An
	// interactive session's & graph runs (Async cleared) as a background graph.
	eligible := stage == nil && (!c.InputClosed || c.TerminalBackground) && !c.RecordBody && !state.Async && !e.Async && len(e.Body) == 0 && (e.Kind == expr.CommandGraph || e.Kind == expr.CommandTest || e.Kind == expr.CommandResult)
	if r := p.terminalPayload(state, &payload, eligible, e.Span, c); r.Diagnostic.Code != "" {
		payload.Free(c.Run)
		return r
	}
	if eligible && p.OutputPassthrough && c.commandOutput == nil {
		payload.Record = append(payload.Record, core.RecordField{Key: owned(c.Run, "passthrough"), Value: core.Value{Kind: core.Bool, Bool: true}})
	}
	captureLimit := p.CaptureLimit
	if c.captureBudget > 0 && e.Span.Start == c.captureBudgetStart && e.Span.End == c.captureBudgetEnd {
		captureLimit = c.captureBudget
	}
	if captureLimit > 0 {
		payload.Record = append(payload.Record, core.RecordField{Key: owned(c.Run, "captureLimit"), Value: core.Value{Kind: core.Int, Int: int64(captureLimit)}})
	}
	if e.Topology || configured || state.Stderr || c.HasCommandEnvironment() || c.TimeoutMS != 0 || e.Kind == expr.CommandGraph || e.Kind == expr.CommandTest || e.Kind == expr.CommandResult || e.AcceptExit || e.ActionPrefix == "$?(" {
		if state.CapturePolicy.Kind == core.Record {
			payload.Record = append(payload.Record, core.RecordField{Key: owned(c.Run, "capture"), Value: state.CapturePolicy.Clone(c.Run)})
		}
		host.ConfigureStages(c.Run, &payload, state.Setups)
	}
	if state.Async || e.Async {
		r := p.startProcess(e, c, state)
		payload.Free(c.Run)
		if r.Diagnostic.Code == "" {
			state.Value, state.Done = r.Value.Clone(state.Alloc), true
		}
		return r
	}
	// Recipe-local captures are execution steps, just like ordinary commands.
	// Lazy definitions still revalidate external values before proving reuse.
	if c.RecipeNode == 0 && (e.Kind == expr.CommandCapture || e.TypedCapture) {
		c.UnvalidatedRead()
	}
	// The queue can own the finished payload without copying its stage records.
	payload.Share(c.Run)
	state.ID = c.Submit(host.RequestProcess, payload)
	payload.Free(c.Run)
	if state.ID == 0 {
		return failure(c.Run, "HOST_FAIL", e.Span, "host request was not accepted")
	}
	for index := range e.Items {
		if callable := state.Callables[index]; callable != nil {
			setup := state.Setups[index]
			graphInput := host.PayloadText(setup, host.FieldInput) != "" || parent.Input && index == inputRoot
			graphOutput := false
			for _, edge := range e.CommandEdges() {
				if edge.To == index && edge.Argument == 0 {
					graphInput = true
				}
				if edge.From == index {
					graphOutput = true
				}
			}
			stage := p.startCallableStage(c, state.ID, index, callable, setup, borrowedInput && index == inputRoot, graphInput, graphOutput)
			if stage == nil {
				return failure(c.Run, "HOST_FAIL", callable.span, "cannot schedule callable stage")
			}
			state.CallableStages = append(state.CallableStages, stage)
		}
	}
	return Result{Waiting: true}
}

// Consume the published artifact signature as well as demanding its producer.
// An ordering edge alone does not persist a generated input's content identity.
func demandProcessInput(c *Context, name string) bool {
	if name == "" || c.DirectHostRequests {
		return true
	}
	key := core.NewResourceKey(c.Run, core.ResourceFile, name)
	ready := c.Dependency(key)
	if ready {
		c.Value(key)
	}
	key.Free(c.Run)
	return ready
}

// streamKind maps a surface operator to its host wire kind. Almost every
// operator uses its own name; `tee` is a `copy` because copy is the host's
// generic 1:1 pass-through that may own a side output file (host.OperatorKind).
func streamKind(name string) string {
	if name == "tee" {
		return "copy"
	}
	return name
}

// Completed argument values are not reevaluated after a later argument waits.
// Retain their declarative effects alongside the cached argv progress.
func rememberArgumentEffects(state *captureState, c *Context, before int, beforePaths int) {
	for i := before; i < len(c.Effects); i++ {
		effect := c.Effects[i]
		state.Effects = append(state.Effects, effect.clone())
	}
	for i := beforePaths; i < len(c.WritePaths); i++ {
		state.WritePaths = append(state.WritePaths, owned(state.Alloc, c.WritePaths[i]))
	}
}

// Only a completed process failure selects the fallback. Argument evaluation,
// authorization, and waiting never reach this recovery boundary.
func (p *Program) captureRecovery(e *expr.Expr, c *Context, state *captureState, r Result) Result {
	if r.Diagnostic.Protected || len(e.Body) == 0 || (r.Diagnostic.Code != "RECIPE_FAIL" && r.Diagnostic.Code != "HOST_FAIL" && r.Diagnostic.Code != "TOOL_MISSING" && r.Diagnostic.Code != "RECIPE_TIMEOUT" && !strings.HasPrefix(r.Diagnostic.Code, "KASH_PREDICATE_") && r.Diagnostic.Code != "KASH_RECORD_LIMIT" && r.Diagnostic.Code != "KASH_BUFFER_LIMIT" && r.Diagnostic.Code != "KASH_FRAME_ENCODING") {
		return r
	}
	c.handledFinalizerFailure()
	state.Recovering = true
	r.Free(c.Run)
	return p.captureFallback(e, c)
}

func (p *Program) captureFallback(e *expr.Expr, c *Context) Result {
	fallback := e.Body[0]
	if e.ActionPrefix == "$?(" {
		outcome := *fallback
		outcome.ActionPrefix = e.ActionPrefix
		fallback = &outcome
	}
	restoreOperand := c.redirectListOperand(e, fallback)
	defer restoreOperand()
	return p.capture(fallback, c)
}

// Reserved settings may interpret literal text. Evaluated fragments retain
// their original value kind.
func literalSetupWord(word *expr.Expr) bool {
	return len(word.Parts) == 1 && word.Parts[0].Expr == nil
}

func stageTimeout(value core.Value, literal bool) (int64, bool) {
	var seconds float64
	switch value.Kind {
	case core.Int:
		seconds = float64(value.Int)
	case core.Float:
		seconds = value.Float
	case core.String:
		if !literal {
			return 0, false
		}
		var err error
		seconds, err = strconv.ParseFloat(value.Text, 64)
		if err != nil {
			integer, err := strconv.ParseInt(value.Text, 0, 64)
			if err != nil {
				return 0, false
			}
			seconds = float64(integer)
		}
	default:
		return 0, false
	}
	milliseconds := seconds * 1000
	if !(milliseconds > 0 && milliseconds < 9007199254740991) {
		return 0, false
	}
	timeout := int64(milliseconds)
	if float64(timeout) < milliseconds {
		timeout++
	}
	return timeout, true
}

// Scalar conversion is shared with argv, but redirections never splice lists.
func processScalar(a mem.Allocator, value core.Value) (string, bool) {
	if !value.IsPathText() && value.Kind != core.Symbol && value.Kind != core.Pattern && value.Kind != core.Int && value.Kind != core.Float && value.Kind != core.Bool {
		return "", false
	}
	text, ok := Stringify(a, value)
	if !ok {
		return "", false
	}
	if strings.IndexByte(text, 0) >= 0 {
		mem.FreeString(a, text)
		return "", false
	}
	return text, true
}

func authorizeExecutable(c *Context, executable string) bool {
	// A lexical relative path grant must not accidentally authorize a different
	// executable discovered through PATH. Scoped grants require an explicit path.
	if strings.IndexByte(executable, '/') < 0 {
		unrestricted := false
		for i := range c.Grants {
			if c.Grants[i].Capability == Run && len(c.Grants[i].Names) == 0 {
				unrestricted = true
			}
		}
		if !unrestricted {
			return false
		}
	}
	return c.Allows(Run, executable)
}

func appendArgument(state *captureState, value core.Value) bool {
	if !value.IsPathText() && value.Kind != core.Symbol && value.Kind != core.Pattern && value.Kind != core.Int && value.Kind != core.Float && value.Kind != core.Bool {
		return false
	}
	text, ok := Stringify(state.Alloc, value)
	if !ok {
		return false
	}
	if strings.IndexByte(text, 0) >= 0 {
		mem.FreeString(state.Alloc, text)
		return false
	}
	argument := core.Value{Kind: core.String, Text: text}
	if len(state.Argv) == 0 {
		if name := value.ToolName(); name != "" {
			argument = argument.WithToolName(name)
		}
	}
	state.Argv = append(state.Argv, argument)
	return true
}

func (p *Program) commandWord(e *expr.Expr, c *Context, destination string) Result {
	return p.renderCommandWord(e, c, destination, false)
}

func (p *Program) commandPathWord(e *expr.Expr, c *Context, destination string) Result {
	return p.expandCommandHome(e, c, p.commandWord(e, c, destination), false)
}

func (p *Program) renderCommandWord(e *expr.Expr, c *Context, destination string, pattern bool) Result {
	if e.Bool {
		return p.evaluate(c.Engine, c.Scope, e.Parts[0].Expr, c)
	}
	var children []*expr.Expr
	for i := range e.Parts {
		if e.Parts[i].Expr != nil {
			children = append(children, e.Parts[i].Expr)
		}
	}
	operands := p.argumentValues(c.Scope, children, c, e.Span)
	mem.FreeSlice(nil, children)
	if operands.Result.Waiting || operands.Result.Diagnostic.Code != "" {
		return operands.Result
	}
	defer freeValuesWithCallables(c.Run, operands.Values)
	b := strings.Builder{}
	next := 0
	for i := range e.Parts {
		part := e.Parts[i]
		if part.Expr == nil {
			if pattern && part.Spelling != "" {
				b.WriteString(part.Spelling)
			} else {
				b.WriteString(part.Text)
			}
			continue
		}
		value := operands.Values[next]
		next++
		if part.Form == "${" {
			if pattern {
				var literal strings.Builder
				writeInterpolationText(c.Run, &literal, value)
				expr.WriteCommandPatternLiteral(&b, literal.String())
			} else {
				writeInterpolationText(c.Run, &b, value)
			}
			continue
		}
		if value.Kind == core.Nil {
			// A nil fragment renders as empty text, like an unset shell variable.
			continue
		}
		if !value.IsPathText() && value.Kind != core.Symbol && value.Kind != core.Pattern && value.Kind != core.Int && value.Kind != core.Float && value.Kind != core.Bool {
			b.Reset()
			return failure(c.Run, "EXPR_INVALID", part.Span, destination+" word requires a scalar fragment; got "+core.KindName(value.Kind)+"; list splicing is only valid in standalone unquoted argv substitutions")
		}
		text, ok := Stringify(c.Run, value)
		if !ok {
			b.Reset()
			return failure(c.Run, "EXPR_INVALID", part.Span, "invalid command word")
		}
		if pattern {
			expr.WriteCommandPatternLiteral(&b, text)
		} else {
			b.WriteString(text)
		}
		mem.FreeString(c.Run, text)
	}
	value := core.NewString(c.Run, b.String())
	b.Reset()
	return Result{Value: value}
}

func captureValue(a mem.Allocator, value core.Value, span source.Span, acceptExit bool, typed bool) Result {
	// A host may complete a successful capture as text directly, avoiding JSON
	// escaping and extra copies for large strings. Failures retain exit metadata.
	if value.Kind == core.String {
		if !utf8.Valid([]byte(value.Text)) {
			return failure(a, "CAPTURE_ENCODING", span, "command substitution output is not valid UTF-8")
		}
		return Result{Value: value.Clone(a)}
	}
	if value.Kind != core.Record {
		return failure(a, "HOST_FAIL", span, "invalid process completion")
	}
	var output core.Value
	status, signal, hasStatus := int64(0), int64(0), false
	for i := range value.Record {
		field := value.Record[i]
		if field.Key == "status" && field.Value.Kind == core.Int {
			status, hasStatus = field.Value.Int, true
		}
		if field.Key == "signal" {
			signal = field.Value.Int
		}
		if field.Key == "stdout" {
			output = field.Value
		}
		if field.Key == "stdoutTruncated" && field.Value.Bool {
			return failure(a, "CAPTURE_LIMIT", span, "command substitution exceeded capture limit")
		}
	}
	if !hasStatus {
		return failure(a, "HOST_FAIL", span, "process completion omitted status")
	}
	status = host.EffectiveStatus(value)
	signal = host.EffectiveSignal(value)
	if !typed && ((output.Kind == core.String && !utf8.Valid([]byte(output.Text))) || (output.Kind == core.Bytes && !utf8.Valid(output.Bytes))) {
		return failure(a, "CAPTURE_ENCODING", span, "command substitution output is not valid UTF-8")
	}
	if !acceptExit && (status != 0 || signal != 0) {
		if signal != 0 && status == 0 {
			status = 128 + signal
		}
		r := failure(a, "RECIPE_FAIL", span, "command substitution exited unsuccessfully")
		r.Diagnostic.Cause = diagnostic.Cause{Kind: owned(a, "process"), Message: owned(a, "process exited"), Status: int(status), HasStatus: true, Signal: int(signal), HasSignal: signal != 0}
		if output.Kind == core.String && utf8.Valid([]byte(output.Text)) {
			r.Value = output.Clone(a)
		} else if output.Kind == core.Bytes && utf8.Valid(output.Bytes) {
			r.Value = core.NewString(a, string(output.Bytes))
		}
		return r
	}
	if typed {
		return Result{}
	}
	if output.Kind == core.String {
		return captureValue(a, output, span, acceptExit, false)
	}
	if output.Kind != core.Bytes {
		return failure(a, "HOST_FAIL", span, "process completion omitted stdout")
	}
	if !utf8.Valid(output.Bytes) {
		return failure(a, "CAPTURE_ENCODING", span, "command substitution output is not valid UTF-8")
	}
	return Result{Value: core.NewString(a, string(output.Bytes))}
}
