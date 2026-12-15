package program

import (
	"kame/core"
	"kame/diagnostic"
	"kame/host"
	"kame/internal/mem"
	"kame/lang/eval"
	"kame/lang/expr"
	"kame/lang/script"
	"kame/lang/source"
	"kame/lang/template"
	"slices"
	"strconv"
	"strings"
)

type Fragment struct {
	Name            string
	Text            string
	SourceDirectory string
	Signature       core.Signature
	Lang            string
	Entries         []string
	Inline          bool
	SkipStatements  bool
	Comment         string
	Defines         []string
	Check           bool
	Offset          int
	Includes        []diagnostic.Frame
}

type SessionWork struct {
	Expression      *expr.Expr
	Target          string
	Selected        bool
	Value           bool
	Display         bool // Presentation policy, independent of value evaluation/entry validation.
	Raw             bool
	ImplicitDefault bool
	entryGroup      int
	transient       bool // Stays marked after Expression transfers to a statement node.
}

// Session owns one compiled program; work is sequenced by its host driver.
type Session struct {
	Program              *Program
	Work                 []SessionWork
	JSON                 bool
	reported             bool
	active               int
	JoinExpression       expr.Expr
	Deferred             *eval.DeferScope
	retained             map[*core.Node]*core.Root
	Exit                 diagnostic.Termination
	nextStatement        int
	unit                 eval.ExecutionUnit
	FollowDirectoryRead  bool
	FollowDirectoryWrite bool
	AllowExternalSource  bool
}

func (s *Session) Directory() string { return s.unit.Directory(s.Program.Options.Directory) }

func (s *Session) EnvironmentValue(name string) (string, bool) {
	return s.unit.EnvironmentValue(s.Program.Options.Environment, name)
}

// JSON sessions share the build event encoder, including binary-safe streams.
func (s *Session) SetJSON(enabled bool) {
	s.JSON = enabled
	if enabled {
		s.Program.Eval.SetDefinitionEffectSink(DefinitionEventEffect, s.Program)
	}
}

// DefinitionEventEffect routes selected definition effects through build events.
func DefinitionEventEffect(state any, effect eval.Effect) {
	p := state.(*Program)
	kind := Stdout
	if effect.Kind == eval.EffectErr {
		kind = Stderr
	} else if effect.Kind != eval.EffectOut {
		return
	}
	p.emit(Event{Kind: kind, Data: slices.Clone(effect.Data), FinalizationDeadlineNS: effect.FinalizationDeadlineNS})
}

// Observe reports root failures in every mode and JSON value/statement roots once.
// Recipe roots already emit their
// own lifecycle through observeInstances and must not be duplicated here.
func (s *Session) Observe(h *Handle) {
	if s.active < 0 || s.reported || h == nil || !h.Definition {
		return
	}
	n := h.Node
	if !s.JSON && n.State != core.NodeFailed && n.State != core.NodeCancelled {
		return
	}
	if !n.Current && n.State != core.NodeFailed && n.State != core.NodeCancelled {
		return
	}
	s.reported = true
	p := s.Program
	if s.active == len(s.Work) && n.State != core.NodeFailed && n.State != core.NodeCancelled {
		return
	}
	e := Event{Target: h.Target, Key: n.Key, NodeID: n.ID, Generation: n.Generation, Attempt: n.Attempt, Kind: TargetCompleted}
	e.Exit = n.Diagnostic.Exit
	if n.State == core.NodeFailed || n.State == core.NodeCancelled {
		e.Kind = TargetFailed
		if n.State == core.NodeCancelled {
			e.Kind = TargetCancelled
		}
		if n.Diagnostic.ExitOnly() {
			if n.Diagnostic.Exit.Status == 0 {
				e.Kind = TargetCompleted
			}
		} else {
			e.Diagnostic = n.Diagnostic.Clone(p.Alloc)
		}
	} else {
		if s.active < len(s.Work) && s.Work[s.active].Display && !p.Options.DryRun {
			value := e
			value.Kind, value.Value = TargetValue, n.Latest.Clone(p.Alloc)
			p.emit(value)
		}
	}
	p.emit(e)
}

type SessionCompile struct {
	Session             *Session
	Diagnostics         []diagnostic.Diagnostic
	RegistrationPending bool
}

// Free releases the compilation envelope, not the Session. Retain a successful
// Session before calling Free; its lifetime ends with Session.Free.
func (s *SessionCompile) Free(a mem.Allocator) {
	for i := range s.Diagnostics {
		s.Diagnostics[i].Free(a)
	}
	mem.FreeSlice(nil, s.Diagnostics)
	*s = SessionCompile{}
}

func (s *Session) Free() {
	if s == nil {
		return
	}
	a := s.Program.Alloc
	for _, root := range s.retained {
		s.Program.Engine.Release(root)
	}
	s.retained = nil
	freeSessionWork(a, s.Work)
	s.Program.Free()
	mem.Free(a, s)
}

// CompileSession parses every fragment independently before registering their
// declarations in one scope. The shared text is only span/borrowed-text storage.
func CompileSession(a mem.Allocator, fragments []Fragment, registry *eval.Registry, options Options) SessionCompile {
	b := strings.Builder{}
	var offsets []int
	var sources []CompileSource
	for i := range fragments {
		sources = append(sources, CompileSource{Name: fragments[i].Name, Text: fragments[i].Text, Lang: fragments[i].Lang, SourceDirectory: fragments[i].SourceDirectory, Signature: fragments[i].Signature, Offset: fragments[i].Offset, Includes: fragments[i].Includes})
		offsets = append(offsets, b.Len())
		if len(fragments) > 1 {
			b.WriteString(fragments[i].Text)
			b.WriteByte('\n')
		}
	}
	parsed := mem.Alloc[script.Script](a)
	text := b.String()
	if len(fragments) == 1 {
		text = fragments[0].Text
	}
	parsed.Alloc, parsed.Source = a, source.Borrow(a, "<session>", text)
	parsed.Source.Expanded = true
	b.Reset()
	var work []SessionWork
	valueDefinitions, ruleFragments, kashFragments := false, false, false
	for i := range fragments {
		f := fragments[i]
		if f.Lang == "template" {
			style := f.Comment
			if style == "" && !f.Inline {
				inferred, ok := template.InferStyle(f.Name)
				if ok {
					style = inferred
				} else {
					style = "unknown"
				}
			}
			doc := template.ParseDocumentRange(a, parsed.Source, offsets[i], offsets[i]+len(f.Text), style)
			for j := range doc.Diagnostics {
				parsed.Diagnostics = append(parsed.Diagnostics, doc.Diagnostics[j])
			}
			mem.FreeSlice(nil, doc.Diagnostics)
			doc.Diagnostics = nil
			root := templateBindings(a, doc.Root, f.Defines)
			doc.Root = nil
			doc.Free()
			parsed.Items = append(parsed.Items, script.ScriptItem{Kind: script.Expression, Expression: root, Span: root.Span})
			if !f.Check {
				work = append(work, SessionWork{Expression: root, Value: true, Display: true, Raw: true})
			}
			continue
		}
		input := sources[i]
		// SourceDirectory also identifies the file-backed parts that precede an
		// include, which are marked Inline to suppress an implicit default.
		if f.Lang == "km" && (!f.Inline || f.SourceDirectory != "") {
			input.Lang = script.KameFileLanguage
		}
		part := parseSourceFragment(a, parsed.Source, input, offsets[i])
		first := len(parsed.Items)
		appendSourceFragment(parsed, part)
		for j := first; j < len(parsed.Items); j++ {
			item := parsed.Items[j]
			if item.Kind == script.Rule || item.Kind == script.Generate || item.Kind == script.DeclarationFor || item.Kind == script.Composition {
				ruleFragments = true
			}
			if len(f.Entries) == 0 && !f.SkipStatements && item.Kind == script.Definition && item.Definition.Eager {
				work = append(work, SessionWork{Expression: item.Definition.Expression})
			}
			if item.Kind == script.Include {
				parsed.Diagnostics = append(parsed.Diagnostics, source.Diagnostic{Code: "FEATURE_UNSUP", Severity: source.Error, Span: item.Span, Message: "source composition is required before declaration registration"})
			}
			if item.Kind == script.Definition && f.Lang == "km" {
				valueDefinitions = true
			}
			if len(f.Entries) == 0 && !f.SkipStatements && (item.Kind == script.Expression || item.Kind == script.Command) {
				work = append(work, SessionWork{Expression: item.Expression, Value: f.Lang != "kash", Display: f.Lang == "expr" || (f.Lang == "km" && options.PrintResult)})
			}
		}
		if f.Lang == "kash" {
			kashFragments = true
		}
		for j := range f.Entries {
			work = append(work, SessionWork{Target: cloneText(a, f.Entries[j]), Selected: f.Lang == "km", Value: f.Lang == "km", Display: true, entryGroup: i + 1})
		}
	}
	if len(work) == 0 && (ruleFragments || valueDefinitions) {
		work = append(work, SessionWork{Target: cloneText(a, "default"), Value: !ruleFragments, Display: ruleFragments || options.PrintResult, ImplicitDefault: true})
	}
	compiled := compileSources(a, parsed, registry, options, sources, offsets)
	p := compiled.Program
	result := SessionCompile{RegistrationPending: compiled.RegistrationPending}
	for i := range compiled.Diagnostics {
		result.Diagnostics = append(result.Diagnostics, compiled.Diagnostics[i].Clone(a))
	}
	compiled.Free(a)
	if p == nil {
		parsed.Free()
		freeSessionWork(a, work)
	} else {
		p.ParsedOwned = true
		if !ruleFragments && (options.RequireRuleWork || (options.RequireProcessWork && !kashFragments)) {
			result.Diagnostics = append(result.Diagnostics, diagnostic.Diagnostic{Code: "OPT_CONFLICT", Severity: diagnostic.Error, Message: "option requires rule or process source work"})
			p.Free()
			freeSessionWork(a, work)
			return result
		}
		// Normalize entry operands after declaration registration, so literal
		// definition overrides are not requested as entries or rule arguments.
		var normalized []SessionWork
		for i := 0; i < len(work); i++ {
			if work[i].Target == "" {
				normalized = append(normalized, work[i])
				continue
			}
			var entries []string
			start := i
			// Only operands authored in the same fragment share entry policy.
			for i < len(work) && work[i].Target != "" && work[i].entryGroup == work[start].entryGroup {
				entries = append(entries, work[i].Target)
				i++
			}
			selected := p.NormalizeTargetOperands(entries)
			if len(selected) == 0 {
				selected = append(selected, cloneText(a, "default"))
			}
			mem.FreeSlice(nil, entries)
			for j := range selected {
				entry := work[start]
				entry.Target = selected[j]
				normalized = append(normalized, entry)
			}
			mem.FreeSlice(nil, selected)
			for j := start; j < i; j++ {
				mem.FreeString(a, work[j].Target)
			}
			i--
		}
		mem.FreeSlice(nil, work)
		work = normalized
		p.SessionPolicy = true
		if len(fragments) == 1 {
			mem.FreeString(a, parsed.Source.Name)
			parsed.Source.Name = cloneText(a, fragments[0].Name)
			parsed.Source.Expanded = fragments[0].Offset != 0
		}
		// Reject unknown static value entries before any prior statement executes.
		for i := range work {
			if work[i].Target != "" && p.Eval.Definition(work[i].Target) != nil {
				work[i].Value = true
				work[i].Selected = !work[i].ImplicitDefault
			}
			if work[i].Target != "" && work[i].Value && p.Eval.Definition(work[i].Target) == nil {
				function := false
				for j := range parsed.Items {
					item := parsed.Items[j]
					if item.Definition == nil || !item.Definition.Function || item.Definition.Name != work[i].Target {
						continue
					}
					e := mem.Alloc[expr.Expr](a)
					e.Kind, e.Text, e.Span = expr.Name, work[i].Target, item.Definition.NameSpan
					work[i].Expression = e
					parsed.Items = append(parsed.Items, script.ScriptItem{Kind: script.Expression, Span: e.Span, Expression: e})
					function = true
					break
				}
				if !function && ruleFragments {
					work[i].Value = false
					work[i].Selected = false
				} else if !function {
					code := "TGT_NO_RULE"
					if work[i].Target == "default" {
						code = "TGT_NO_DEFAULT"
					}
					result.Diagnostics = append(result.Diagnostics, failure(a, code, "unknown value entry: "+work[i].Target))
				}
			}
			if work[i].Target != "" && !work[i].Value {
				if work[i].ImplicitDefault && !p.HasTarget("default") {
					d := failure(a, "TGT_NO_DEFAULT", "no target was requested and no default target is defined")
					names := p.NamedTargets()
					joined := strings.Join(names, ", ")
					if len(names) == 0 {
						d.Notes = append(d.Notes, cloneText(a, "available targets: (none)"))
					} else {
						d.Notes = append(d.Notes, cloneText(a, "available targets: "+joined))
					}
					mem.FreeString(a, joined)
					freeStrings(a, names)
					result.Diagnostics = append(result.Diagnostics, d)
					continue
				}
				// Preflight only authored target selection, not dynamic inputs:
				// those may depend on args or earlier session effects.
				selected := p.selectRule(work[i].Target)
				freeArguments(p.Alloc, selected.Arguments)
				mem.FreeString(p.Alloc, selected.Target)
				if selected.Diagnostic.Code != "" {
					result.Diagnostics = append(result.Diagnostics, selected.Diagnostic)
				} else if selected.Ambiguous {
					result.Diagnostics = append(result.Diagnostics, failure(a, "TGT_AMBIG", "multiple rules match target"))
				} else if selected.Rule == nil && p.Eval.Definition(work[i].Target) == nil {
					result.Diagnostics = append(result.Diagnostics, failure(a, "TGT_NO_RULE", "no rule for target: "+work[i].Target))
				}
				freeCaptures(a, selected.Captures)
			}
		}
		if len(result.Diagnostics) == 0 {
			s := mem.Alloc[Session](a)
			s.Program, s.Work, s.active = p, work, -1
			s.Deferred = p.Eval.NewDeferScope(0, 0)
			result.Session = s
		} else {
			p.Free()
			freeSessionWork(a, work)
		}
	}
	for i := range result.Diagnostics {
		qualifyCompileDiagnostic(a, &result.Diagnostics[i], "<session>", sources, offsets)
	}
	mem.FreeSlice(nil, sources)
	mem.FreeSlice(nil, offsets)
	return result
}

type statementState struct {
	Program    *Program
	Expression *expr.Expr
	Raw        bool
	Deferred   *eval.DeferScope
	Session    *Session
	Primary    diagnostic.Diagnostic
	Finishing  bool
	Effects    []eval.Effect
	Owned      bool
}

func freeSessionWork(a mem.Allocator, work []SessionWork) {
	for i := range work {
		mem.FreeString(a, work[i].Target)
		if work[i].transient {
			expr.Free(a, work[i].Expression)
		}
	}
	mem.FreeSlice(nil, work)
}

func freeStatement(a mem.Allocator, value any) {
	state := value.(*statementState)
	state.Primary.Free(a)
	eval.FreeEffects(a, state.Effects)
	if state.Owned {
		expr.Free(a, state.Expression)
	}
	mem.Free(a, state)
}

func runStatement(c *core.EngineContext, id int64) core.ProducerResult {
	_ = id
	state := c.Context().(*statementState)
	p := state.Program
	context := eval.Context{Program: p.Eval, Engine: c, Run: c.Allocator(), Cwd: p.Options.Directory, Source: p.Parsed.Source.Name, Grants: p.Options.Grants, Args: p.Eval.DefinitionArgs, HasArgs: true, DependencyObserver: p.Eval.DefinitionDependencyObserver, ResolverState: p.Eval.DefinitionDependencyState}
	context.Deferred = state.Deferred
	context.Unit, context.Environment = &state.Session.unit, p.Options.Environment
	context.DirectUnit = context.Unit
	context.AllowExternalSource = state.Session.AllowExternalSource
	if endpoint, ok := p.Host.(host.ForeignShellHost); ok && !p.Forwarding {
		context.SupportsForeignShell = endpoint.SupportsForeignShell
		context.CloseForeignShell = endpoint.CloseForeignShell
	}
	if state.Session.FollowDirectoryRead || state.Session.FollowDirectoryWrite {
		context.DirectoryGrantRoot = p.Options.Directory
		context.FollowDirectoryRead = state.Session.FollowDirectoryRead
		context.FollowDirectoryWrite = state.Session.FollowDirectoryWrite
	}
	context.CloneCallableAST = state.Owned
	var r eval.Result
	if !state.Finishing {
		r = p.Eval.EvaluateWith(state.Expression, &context)
		if r.Diagnostic.Exit.Requested {
			state.Primary = r.Diagnostic.Clone(p.Alloc)
			state.Finishing = true
			state.Session.Exit = r.Diagnostic.Exit
			for i := range context.Effects {
				effect := context.Effects[i]
				if p.Eval.DefinitionEffectSink != nil && (effect.Kind == eval.EffectOut || effect.Kind == eval.EffectErr) {
					p.Eval.DefinitionEffectSink(p.Eval.DefinitionEffectState, effect)
					continue
				}
				effect.Data = slices.Clone(effect.Data)
				state.Effects = append(state.Effects, effect)
			}
			eval.FreeEffects(c.Allocator(), context.Effects)
			context.Effects = nil
			r.Free(c.Allocator())
		}
	}
	if state.Finishing {
		r = p.Eval.FinishExit(&state.Primary, state.Deferred, &context)
		if !r.Waiting {
			state.Session.Exit = r.Diagnostic.Exit
		}
	}
	if !r.Waiting && (r.Diagnostic.Code == "" || r.Diagnostic.Exit.Requested) && p.Eval.DefinitionEffectSink != nil {
		for i := range state.Effects {
			p.Eval.DefinitionEffectSink(p.Eval.DefinitionEffectState, state.Effects[i])
		}
		for i := range context.Effects {
			p.Eval.DefinitionEffectSink(p.Eval.DefinitionEffectState, context.Effects[i])
		}
	}
	eval.FreeEffects(c.Allocator(), context.Effects)
	if r.Waiting {
		r.Free(c.Allocator())
		if c.Submitted() {
			return core.ProducerSubmitted
		}
		return core.ProducerWaiting
	}
	if r.Diagnostic.Code != "" {
		c.Fail(r.Diagnostic)
		r.Diagnostic = diagnostic.Diagnostic{}
		r.Free(c.Allocator())
		return core.ProducerFailed
	}
	if r.Completed {
		r.Free(c.Allocator())
		return core.ProducerCompleted
	}
	if r.Value.HasTransientCallable() || r.Value.HasStream() {
		message := "callable is invocation-scoped; apply it immediately instead of publishing it"
		if r.Value.HasStream() {
			message = "a statement cannot publish a stream"
		}
		r.Free(c.Allocator())
		span := state.Expression.Span
		location := p.Eval.LocateSource(context.Source, span)
		d := diagnostic.Diagnostic{Code: "EXPR_INVALID", Severity: diagnostic.Error, Message: message, Source: location.Source, Span: diagnostic.Span{Start: location.Span.Start, End: location.Span.End}}
		if entry := state.Expression.EntrySource; entry != nil {
			d.Source, d.SourceText, d.Span = entry.Name, entry.Text, diagnostic.Span{Start: span.Start, End: span.End}
		}
		c.Fail(d)
		return core.ProducerFailed
	}
	if state.Raw && r.Value.Kind == core.String {
		raw := core.NewBytes(c.Allocator(), []byte(r.Value.Text))
		r.Value.Free(c.Allocator())
		r.Value = raw
	}
	c.Publish(r.Value)
	r.Value = core.Value{}
	r.Free(c.Allocator())
	return core.ProducerCompleted
}

func (s *Session) Start(index int) HandleStart {
	if s.Exit.Requested {
		return HandleStart{Diagnostic: failure(s.Program.Alloc, "PHASE_INVALID", "execution session has terminated")}
	}
	s.reported = false
	prior := s.active
	s.active = index
	w := SessionWork{}
	if index < len(s.Work) {
		w = s.Work[index]
	}
	if index == len(s.Work) {
		s.JoinExpression.Kind = expr.InvocationJoin
		w.Expression = &s.JoinExpression
	}
	if w.transient && w.Expression == nil {
		return HandleStart{Diagnostic: failure(s.Program.Alloc, "HOST_FAIL", "statement has already been started")}
	}
	if w.Expression == nil {
		// Adjacent rule entries from one fragment form a single build request.
		sharedEpoch := w.entryGroup != 0 && !w.Value && index > 0 && prior == index-1 &&
			s.Work[prior].entryGroup == w.entryGroup && !s.Work[prior].Value
		return s.Program.startEntry(w.Target, sharedEpoch)
	}
	p := s.Program
	state := mem.Alloc[statementState](p.Alloc)
	state.Program, state.Expression, state.Raw = p, w.Expression, w.Raw
	state.Deferred = s.Deferred
	state.Session = s
	state.Owned = w.transient

	key := core.NewResourceKey(p.Alloc, core.ResourceDefinition, "<statement:"+strconv.Itoa(s.nextStatement)+">")
	s.nextStatement++
	node := p.Engine.AddOwned(key, runStatement, state, freeStatement)
	key.Free(p.Alloc)
	if node == nil {
		mem.Free(p.Alloc, state)
		return HandleStart{Diagnostic: failure(p.Alloc, "HOST_FAIL", "cannot schedule statement")}
	}
	if w.transient {
		s.Work[index].Expression = nil
	}
	p.Eval.AttachImports(node)
	h := mem.Alloc[Handle](p.Alloc)
	h.Program, h.Node, h.Root, h.Target = p, node, p.Engine.RequestRoot(node), cloneText(p.Alloc, "<statement>")
	h.Definition = true // Value-producing root, not a recipe instance.
	h.Session = s
	return HandleStart{Handle: h}
}

// Keep live lazy dependencies, not their completed consumers. Dropping the last
// interest in a published definition cancels its source and would replay effects.
func (h *Handle) retainSessionStatement() {
	if h.Session == nil || h.Node == nil || !h.Node.Current || h.Node.State == core.NodeFailed || h.Node.State == core.NodeCancelled {
		return
	}
	s := h.Session
	if s.retained == nil {
		s.retained = make(map[*core.Node]*core.Root)
	}
	retain := func(dependencies []*core.Node) {
		for _, node := range dependencies {
			if node.Current && node.HasActiveSource() && s.retained[node] == nil {
				s.retained[node] = s.Program.Engine.RequestRoot(node)
			}
		}
	}
	retain(h.Node.Static)
	retain(h.Node.Dynamic)
}
