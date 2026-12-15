package script

import (
	"kame/internal/mem"
	"kame/lang/rule"
	"kame/lang/source"
	"strings"
)

const emptyKashBody = "empty Kash control body"

// ParseKashEntry parses syntax before a session validates lexical assignments.
func ParseKashEntry(a mem.Allocator, name, text string) *Script {
	return ParseKashEntryAt(a, name, text, 0, false)
}

// ParseKashSessionText also recognizes declarations handled by the session driver.
func ParseKashSessionText(a mem.Allocator, name, text string) *Script {
	return ParseKashEntryAt(a, name, text, 0, true)
}

// ParseKashEntryAt borrows text through the end of this entry. Startup entries
// share one file backing while spans remain absolute within the file.
func ParseKashEntryAt(a mem.Allocator, name, text string, start int, sessionCommands bool) *Script {
	s := &Script{Alloc: a, Source: source.Borrow(a, name, text), BorrowedSource: true}
	s.Source.RuleValues = rule.ParseValue
	parseKash(s, start, sessionCommands)
	return s
}

// KashInput classifies interactive Kash text before it is executed.
type KashInput int

const (
	// KashComplete text parses, or fails before its end; it can be submitted.
	KashComplete KashInput = iota
	// KashOpen text ends inside an expression, e.g. an unclosed parenthesis.
	KashOpen
	// KashBlock text ends with a control header whose body is still empty.
	KashBlock
)

// ClassifyKashInput reports whether an interactive reader needs more lines.
// Only failures reaching the end of the text count as incomplete, so errors
// earlier in the entry are reported immediately.
func ClassifyKashInput(text string) KashInput {
	// The prompt's first line is top level; leading space there is accidental.
	text = strings.TrimLeft(text, " \t")
	if strings.TrimSpace(text) == "" {
		return KashComplete
	}
	// A trailing newline makes an unclosed construct fail at the end.
	s := ParseKashSessionText(mem.System, "<input>", text+"\n")
	defer s.Free()
	end := len(strings.TrimRight(text, " \t\r\n"))
	result := KashComplete
	for i := range s.Diagnostics {
		d := s.Diagnostics[i]
		if d.Severity != source.Error {
			continue
		}
		if d.Message == emptyKashBody && d.Span.End >= end {
			return KashBlock
		}
		if d.Span.Start >= end || strings.HasPrefix(d.Message, "unclosed") {
			result = KashOpen
		}
	}
	return result
}
