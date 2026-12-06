package program

import (
	"kame/core"
	"kame/internal/mem"
	"kame/lang/rule"
	"kame/lang/template"
	"path"
	"strings"
)

// expandInvocationHome uses the invocation snapshot, not a recipe's edits.
func (p *Program) expandInvocationHome(name string) (string, bool) {
	if !core.HomeRelative(name) {
		return name, true
	}
	home, _ := p.configuredEnvironment("HOME")
	return core.ExpandHome(name, home)
}

func (p *Program) canonicalTarget(target string, file bool) string {
	if !file {
		return cloneText(p.Alloc, target)
	}
	target, _ = p.expandInvocationHome(target)
	return p.canonicalFilePath(target)
}

// Host requests already carry authorized operands. Do not expand them again.
func (p *Program) canonicalFilePath(name string) string {
	if core.IsResourceURIName(name) {
		return cloneText(p.Alloc, name)
	}
	if path.IsAbs(name) {
		return path.Clean(name)
	}
	return path.Join(p.Options.Directory, name)
}

// Put the canonical path in the template's authored coordinates without
// parsing HOME as pattern syntax. Clean the entire prefix before the first capture.
func (p *Program) homePatternSubject(form *template.Target, name string) string {
	if len(form.Parts) == 0 || form.Parts[0].Kind != template.TargetLiteral {
		return name
	}
	prefix := form.Parts[0].Text
	absolutePrefix := p.canonicalPatternPrefix(prefix)
	defer mem.FreeString(p.Alloc, absolutePrefix)
	canonical := p.canonicalFilePath(name)
	defer mem.FreeString(p.Alloc, canonical)
	if suffix, ok := strings.CutPrefix(canonical, absolutePrefix); ok {
		return prefix + suffix
	}
	return ""
}

func (p *Program) canonicalPatternPrefix(prefix string) string {
	// The sentinel preserves a slash or partial segment at the capture boundary.
	const sentinel = "__capture__"
	return strings.TrimSuffix(p.canonicalTarget(prefix+sentinel, true), sentinel)
}

func (p *Program) renderOutputPath(target rule.Target, captures []template.CaptureValue) string {
	name := renderTarget(p.Alloc, target, captures)
	if !target.Path {
		return name
	}
	expanded, _ := p.expandInvocationHome(name)
	if expanded != name {
		mem.FreeString(p.Alloc, name)
		return path.Clean(expanded)
	}
	return name
}

func (p *Program) renderStaticInput(input rule.Input, captures []template.CaptureValue) string {
	if input.Kind == rule.InputTemplate {
		return p.renderOutputPath(rule.Target{Text: input.Text, Path: strings.HasPrefix(input.Text, "~/"), Template: true, TargetForm: input.TargetForm}, captures)
	}
	name, _ := p.expandInvocationHome(input.Text)
	if name != input.Text {
		return path.Clean(name)
	}
	return cloneText(p.Alloc, name)
}
