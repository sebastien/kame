package operations

import (
	"kame/core"
	"kame/internal/mem"
	"kame/lang/eval"

	"strings"
	"unicode/utf8"
)

func opJoin(c *eval.Context, s any, v []core.Value) eval.Result {
	_ = s
	if v[1].Kind != core.List {
		return invalidArgument(c, v, 1, "list of strings")
	}
	if v[0].Kind != core.String {
		return invalidArgument(c, v, 0, eval.ExpectString)
	}
	b := strings.Builder{}
	defer b.Reset()
	for i := 0; i < v[1].ListLen(); i++ {
		item := v[1].ListAt(i)
		if item.Kind != core.String {
			discardArgCallables(c, v)
			return c.InvalidElement(1, i, eval.ExpectString, item.Kind)
		}
		if i != 0 {
			b.WriteString(v[0].Text)
		}
		b.WriteString(item.Text)
	}
	return eval.Result{Value: core.NewString(c.Run, b.String())}
}
func opSplit(c *eval.Context, s any, v []core.Value) eval.Result {
	_ = s
	left, ok := text(v[1])
	if !ok {
		return invalidArgument(c, v, 1, eval.ExpectString)
	}
	if v[0].Kind != core.String || v[0].Text == "" {
		return invalidArgument(c, v, 0, "non-empty string")
	}
	separator := v[0].Text
	if c.PackedListResult() {
		return eval.Result{Value: core.PackedStrings(strings.Split(left, separator))}
	}
	out := make([]core.Value, 0, strings.Count(left, separator)+1)
	for part := range strings.SplitSeq(left, separator) {
		out = append(out, core.NewString(c.Run, part))
	}
	return eval.Result{Value: core.Value{Kind: core.List, List: out}}
}
func opStrip(c *eval.Context, s any, v []core.Value) eval.Result {
	_ = s
	value, ok := text(v[0])
	if !ok {
		return invalidArgument(c, v, 0, eval.ExpectString)
	}
	return eval.Result{Value: core.NewString(c.Run, strings.TrimSpace(value))}
}
func opLine(c *eval.Context, s any, v []core.Value) eval.Result {
	_ = s
	if v[0].Kind != core.String {
		return invalidArgument(c, v, 0, eval.ExpectString)
	}
	return eval.Result{Value: core.NewString(c.Run, strings.TrimSuffix(v[0].Text, "\n"))}
}
func opReplace(c *eval.Context, s any, v []core.Value) eval.Result {
	_ = s
	if v[0].Kind == core.PathTemplate {
		discardArgCallables(c, v)
		return ownedFailure(c.Run, "PAT_INVALID", "subst requires a matching pattern")
	}
	if v[0].Kind != core.Pattern && v[0].Kind != core.PathPattern {
		// Literal form: parameters precede the subject, as in pattern substitution.
		if len(v) != 3 || v[0].Kind != core.String || v[1].Kind != core.String || v[2].Kind != core.String {
			discardArgCallables(c, v)
			return c.InvalidOperation("expects FROM TO TEXT strings, or MATCH-PATTERN EXPANSION [TEXT]")
		}
		value := strings.ReplaceAll(v[2].Text, v[0].Text, v[1].Text)
		return eval.Result{Value: core.Value{Kind: core.String, Text: value}}
	}
	var state *replaceState
	parsed := parseReplaceState(c, v[0], v[1], &state)
	if parsed.Diagnostic.Code != "" {
		discardArgCallables(c, v)
		return parsed
	}
	state.preserveNonmatches = true
	if len(v) == 2 {
		return replaceSection(c, state)
	}
	out := substitute(c, state, v[2], 2)
	freeReplaceState(c.Run, state)
	return out
}
func opIncludes(c *eval.Context, s any, v []core.Value) eval.Result {
	_, _ = c, s
	left, ok := text(v[1])
	if !ok {
		return invalidArgument(c, v, 1, eval.ExpectString)
	}
	if v[0].Kind != core.String {
		return invalidArgument(c, v, 0, eval.ExpectString)
	}
	return eval.Result{Value: core.Value{Kind: core.Bool, Bool: strings.Contains(left, v[0].Text)}}
}
func opStarts(c *eval.Context, s any, v []core.Value) eval.Result {
	_, _ = c, s
	left, ok := text(v[1])
	if !ok {
		return invalidArgument(c, v, 1, eval.ExpectString)
	}
	if v[0].Kind != core.String {
		return invalidArgument(c, v, 0, eval.ExpectString)
	}
	return eval.Result{Value: core.Value{Kind: core.Bool, Bool: strings.HasPrefix(left, v[0].Text)}}
}
func opEnds(c *eval.Context, s any, v []core.Value) eval.Result {
	_, _ = c, s
	left, ok := text(v[1])
	if !ok {
		return invalidArgument(c, v, 1, eval.ExpectString)
	}
	if v[0].Kind != core.String {
		return invalidArgument(c, v, 0, eval.ExpectString)
	}
	return eval.Result{Value: core.Value{Kind: core.Bool, Bool: strings.HasSuffix(left, v[0].Text)}}
}
func opUppercase(c *eval.Context, s any, v []core.Value) eval.Result {
	_ = s
	value, ok := text(v[0])
	if !ok {
		return invalidArgument(c, v, 0, eval.ExpectString)
	}
	return eval.Result{Value: core.Value{Kind: core.String, Text: strings.ToUpper(value)}}
}
func opLowercase(c *eval.Context, s any, v []core.Value) eval.Result {
	_ = s
	value, ok := text(v[0])
	if !ok {
		return invalidArgument(c, v, 0, eval.ExpectString)
	}
	return eval.Result{Value: core.Value{Kind: core.String, Text: strings.ToLower(value)}}
}

func opTerminalStyle(c *eval.Context, state any, v []core.Value) eval.Result {
	_ = state
	start, end := "", ""
	switch c.OperationName {
	case "black":
		start, end = "\x1b[30m", "\x1b[39m"
	case "red":
		start, end = "\x1b[31m", "\x1b[39m"
	case "green":
		start, end = "\x1b[32m", "\x1b[39m"
	case "yellow":
		start, end = "\x1b[33m", "\x1b[39m"
	case "blue":
		start, end = "\x1b[34m", "\x1b[39m"
	case "magenta":
		start, end = "\x1b[35m", "\x1b[39m"
	case "cyan":
		start, end = "\x1b[36m", "\x1b[39m"
	case "white":
		start, end = "\x1b[37m", "\x1b[39m"
	case "bold":
		start, end = "\x1b[1m", "\x1b[22m"
	case "dim":
		start, end = "\x1b[2m", "\x1b[22m"
	}
	if v[0].Kind != core.String {
		return invalidArgument(c, v, 0, eval.ExpectString)
	}
	b := strings.Builder{}
	defer b.Reset()
	b.WriteString(start)
	b.WriteString(v[0].Text)
	b.WriteString(end)
	return eval.Result{Value: core.NewString(c.Run, b.String())}
}

// opTemplateCat is the document-lowering primitive, not scalar conversion.
func opTemplateCat(c *eval.Context, s any, v []core.Value) eval.Result {
	_ = s
	b := strings.Builder{}
	defer b.Reset()
	for i := range v {
		text, ok := eval.InterpolationText(c.Run, v[i])
		if !ok {
			discardArgCallables(c, v)
			return c.InvalidRender(i, v[i].Kind)
		}
		b.WriteString(text)
		mem.FreeString(c.Run, text)
	}
	return eval.Result{Value: core.NewString(c.Run, b.String())}
}

func opText(c *eval.Context, s any, v []core.Value) eval.Result {
	_ = s
	switch v[0].Kind {
	case core.String:
		return eval.Result{Value: v[0].Clone(c.Run)}
	case core.Bytes:
		if !utf8.Valid(v[0].Bytes) {
			discardArgCallables(c, v)
			return c.InvalidOperation("argument 1 contains bytes that are not valid UTF-8")
		}
		// Copy bytes as a string; Bytes holds binary, String holds UTF-8 text.
		b := mem.AllocSlice[byte](c.Run, len(v[0].Bytes), len(v[0].Bytes))
		copy(b, v[0].Bytes)
		return eval.Result{Value: core.Value{Kind: core.String, Text: string(b)}}
	}
	return invalidArgument(c, v, 0, "string or UTF-8 bytes")
}
