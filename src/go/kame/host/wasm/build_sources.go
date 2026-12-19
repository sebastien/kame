package wasm

import (
	"bytes"
	"kame/core"
	"kame/host"
	"kame/internal/mem"
	"kame/lang/script"
	"kame/program"
	"slices"
)

// SetBuildSources copies host-loaded include fragments. Compilation remains
// portable and effect-free, and CompileMany retains authored source mapping.
func (r *Runtime) SetBuildSources(data []byte) PureResult {
	reloading := r.Watching && r.Program != nil
	if r.Node != nil || (r.Program != nil && !r.Watching) || (len(r.BuildSources) != 0 && !reloading) {
		return PureResult{Code: pureText(r.Alloc, "PHASE_INVALID"), Message: pureText(r.Alloc, "build sources already configured or active")}
	}
	if reloading {
		r.freeBuildSources()
	}
	var descriptor core.Value
	if !CompletionValueFromJSON(r.Alloc, data, &descriptor) {
		return PureResult{Code: pureText(r.Alloc, "PARSE_ERR"), Message: pureText(r.Alloc, "invalid build source descriptor")}
	}
	defer descriptor.Free(r.Alloc)
	if !validDescriptorOptions(descriptor, false) {
		return PureResult{Code: pureText(r.Alloc, "PARSE_ERR"), Message: pureText(r.Alloc, "invalid build options")}
	}
	inputs := host.PayloadList(descriptor, "sources")
	if len(inputs) == 0 {
		return PureResult{Code: pureText(r.Alloc, "PARSE_ERR"), Message: pureText(r.Alloc, "empty build source descriptor")}
	}
	total := 0
	for i := range inputs {
		valid, hasName, hasText := validDescriptorSource(inputs[i]), false, false
		for j := range inputs[i].Record {
			field := inputs[i].Record[j]
			if field.Key == "name" {
				hasName = true
			}
			if field.Key == "text" {
				hasText = true
			}
		}
		name := host.PayloadText(inputs[i], "name")
		lang := host.PayloadText(inputs[i], "lang")
		if lang == "" {
			lang = script.KameFileLanguage
		}
		offset := host.PayloadInt(inputs[i], "offset")
		if !valid || !hasName || !hasText || name == "" || (lang != "km" && lang != script.KameFileLanguage && lang != "kash" && lang != "expr") {
			r.freeBuildSources()
			return PureResult{Code: pureText(r.Alloc, "PARSE_ERR"), Message: pureText(r.Alloc, "invalid build source fragment")}
		}
		text := host.PayloadText(inputs[i], "text")
		if !validDescriptorSourceSpan(inputs[i]) {
			r.freeBuildSources()
			return PureResult{Code: pureText(r.Alloc, "PARSE_ERR"), Message: pureText(r.Alloc, "build source span exceeds instance range")}
		}
		if len(text) > 65536-total {
			r.freeBuildSources()
			return PureResult{Code: pureText(r.Alloc, "NO_MEMORY"), Message: pureText(r.Alloc, "build sources exceed instance capacity")}
		}
		total += len(text)
		r.BuildSources = append(r.BuildSources, program.CompileSource{Name: pureText(r.Alloc, name), Text: pureText(r.Alloc, text), Lang: pureText(r.Alloc, lang), SourceDirectory: pureText(r.Alloc, host.PayloadText(inputs[i], "sourceDirectory")), Signature: descriptorSourceSignature(inputs[i]), Offset: int(offset), Includes: descriptorIncludes(r.Alloc, inputs[i])})
	}
	tools := host.PayloadList(descriptor, "toolOverrides")
	for i := range tools {
		if tools[i].Kind != core.String {
			r.freeBuildSources()
			return PureResult{Code: pureText(r.Alloc, "PARSE_ERR"), Message: pureText(r.Alloc, "invalid tool override")}
		}
		r.BuildToolOverrides = append(r.BuildToolOverrides, pureText(r.Alloc, tools[i].Text))
	}
	defines := host.PayloadList(descriptor, "defines")
	for i := range defines {
		if defines[i].Kind != core.String {
			r.freeBuildSources()
			return PureResult{Code: pureText(r.Alloc, "PARSE_ERR"), Message: pureText(r.Alloc, "invalid definition override")}
		}
		r.BuildDefines = append(r.BuildDefines, pureText(r.Alloc, defines[i].Text))
	}
	environment := host.PayloadList(descriptor, "environment")
	parameters := host.PayloadList(descriptor, "parameters")
	for i := range parameters {
		if parameters[i].Kind != core.String {
			r.freeBuildSources()
			return PureResult{Code: pureText(r.Alloc, "PARSE_ERR"), Message: pureText(r.Alloc, "invalid parameter override")}
		}
		r.BuildParameters = append(r.BuildParameters, pureText(r.Alloc, parameters[i].Text))
	}
	for i := range environment {
		if environment[i].Kind != core.String {
			r.freeBuildSources()
			return PureResult{Code: pureText(r.Alloc, "PARSE_ERR"), Message: pureText(r.Alloc, "invalid build environment")}
		}
		r.BuildEnvironment = append(r.BuildEnvironment, pureText(r.Alloc, environment[i].Text))
	}
	r.BuildForce = host.PayloadInt(descriptor, "force") != 0
	r.BuildTrackTimings = host.PayloadInt(descriptor, "trackTimings") != 0
	r.BuildJobs = int(host.PayloadInt(descriptor, "jobs"))
	r.BuildTimeoutMS = host.PayloadInt(descriptor, "timeoutMS")
	r.BuildRetryCount = int(host.PayloadInt(descriptor, "retryCount"))
	r.BuildRetainBytes = int(host.PayloadInt(descriptor, "retainBytes"))
	r.BuildCaptureLimit = int(host.PayloadInt(descriptor, "captureLimit"))
	var valid bool
	r.BuildCompositionDiscoveries, valid = descriptorCompositionDiscoveries(r.Alloc, descriptor)
	if !valid {
		r.freeBuildSources()
		return PureResult{Code: pureText(r.Alloc, "PARSE_ERR"), Message: pureText(r.Alloc, "invalid source-selection discoveries")}
	}
	return PureResult{}
}

func (r *Runtime) freeBuildSources() {
	r.BuildForce = false
	r.BuildTrackTimings = false
	r.BuildJobs = 0
	r.BuildRetainBytes = 0
	r.BuildCaptureLimit = 0
	freeCompositionDiscoveries(r.Alloc, r.BuildCompositionDiscoveries)
	r.BuildCompositionDiscoveries = nil
	for i := range r.BuildSources {
		freeDescriptorIncludes(r.Alloc, r.BuildSources[i].Includes)
		mem.FreeString(r.Alloc, r.BuildSources[i].Name)
		mem.FreeString(r.Alloc, r.BuildSources[i].Text)
		mem.FreeString(r.Alloc, r.BuildSources[i].Lang)
		mem.FreeString(r.Alloc, r.BuildSources[i].SourceDirectory)
	}
	mem.FreeSlice(nil, r.BuildSources)
	r.BuildSources = nil
	for i := range r.BuildToolOverrides {
		mem.FreeString(r.Alloc, r.BuildToolOverrides[i])
	}
	mem.FreeSlice(nil, r.BuildToolOverrides)
	r.BuildToolOverrides = nil
	for i := range r.BuildDefines {
		mem.FreeString(r.Alloc, r.BuildDefines[i])
	}
	for i := range r.BuildParameters {
		mem.FreeString(r.Alloc, r.BuildParameters[i])
	}
	mem.FreeSlice(nil, r.BuildParameters)
	r.BuildParameters = nil
	for i := range r.BuildEnvironment {
		mem.FreeString(r.Alloc, r.BuildEnvironment[i])
	}
	mem.FreeSlice(nil, r.BuildDefines)
	r.BuildDefines = nil
	mem.FreeSlice(nil, r.BuildEnvironment)
	r.BuildEnvironment = nil
}

func (r *Runtime) compileBuild(options program.Options) program.CompileResult {
	r.configureDeclarationRead(&options)
	options.CompositionDiscoveries = r.BuildCompositionDiscoveries
	options.Force = r.BuildForce
	options.TrackTimings = r.BuildTrackTimings
	options.Jobs = max(1, r.BuildJobs)
	options.TimingNow, options.TimingClock = runtimeFinalizationNow, r
	options.TimeoutMS, options.RetryCount = r.BuildTimeoutMS, r.BuildRetryCount
	options.RetainBytes = r.BuildRetainBytes
	options.CaptureLimit = r.BuildCaptureLimit
	options.Defines = r.BuildDefines
	options.Parameters = r.BuildParameters
	options.ToolOverrides = r.BuildToolOverrides
	var environment []string
	for i := range options.Environment {
		environment = append(environment, options.Environment[i])
	}
	for i := range r.BuildEnvironment {
		environment = append(environment, r.BuildEnvironment[i])
	}
	options.Environment = environment
	defer mem.FreeSlice(nil, environment)
	var compiled program.CompileResult
	if len(r.BuildSources) != 0 {
		compiled = program.CompileMany(r.Alloc, r.BuildSources, r.Registry, options)
	} else {
		compiled = program.Compile(r.Alloc, r.Parsed, r.Registry, options)
	}
	r.saveDeclarationSnapshots(compiled.Discoveries)
	compiled.Discoveries = nil
	return compiled
}

func (r *Runtime) buildCompileFailure(compiled *program.CompileResult) PureResult {
	buffer := bytes.Buffer{}
	for i := range compiled.Diagnostics {
		program.WriteJSONDiagnostic(&buffer, compiled.Diagnostics[i])
	}
	r.EventJSONClear()
	r.EventJSON = slices.Clone([]byte(buffer.String()))
	buffer.Reset()
	if len(compiled.Diagnostics) != 0 {
		d := compiled.Diagnostics[0]
		return PureResult{Code: pureText(r.Alloc, d.Code), Message: pureText(r.Alloc, d.Message), SpanStart: d.Span.Start, SpanEnd: d.Span.End}
	}
	return PureResult{Code: pureText(r.Alloc, "PARSE_ERR"), Message: pureText(r.Alloc, "source cannot be compiled")}
}
