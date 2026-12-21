package eval

import (
	"kame/core"
	"kame/diagnostic"
	"kame/internal/mem"
	"kame/lang/expr"
	"kame/lang/source"

	"strconv"
)

type Result struct {
	Value        core.Value
	Waiting      bool
	Completed    bool
	Returned     bool      // explicit return from the current function, value block or rule body
	Yielded      bool      // suspend after advancing past the reached yield statement
	LoopTransfer expr.Kind // KashBreak/KashContinue, consumed by the nearest loop.
	Stream       *core.Source
	Diagnostic   diagnostic.Diagnostic
}

func (r *Result) Free(a mem.Allocator) {
	freeCallables(a, &r.Value)
	r.Value.Free(a)
	if r.Stream != nil {
		core.FreeSource(a, r.Stream)
	}
	r.Diagnostic.Free(a)
	*r = Result{}
}

// failure builds an owned diagnostic. Dynamic messages are stack strings and
// must be copied into the run allocator before the result escapes the call.
func failure(a mem.Allocator, code string, span source.Span, message string) Result {
	return Result{Diagnostic: diagnostic.Diagnostic{Code: cloneFailureText(a, code), Severity: diagnostic.Error, Message: cloneFailureText(a, message), Span: diagnostic.Span{Start: span.Start, End: span.End}, Owned: true}}
}

func renderFailure(a mem.Allocator, expression *expr.Expr, span source.Span, actual core.Kind) Result {
	result := failure(a, "EXPR_INVALID", span, "cannot render "+core.KindName(actual)+" as text; use an explicit conversion")
	if actual == core.Callable {
		tip := "Invoke the callable explicitly before rendering its result."
		if expression != nil && expression.Expansion != "" && (expression.Kind == expr.Name || expression.Kind == expr.Reference) {
			name := expr.Compact(a, expression)
			tip = owned(a, "Use "+expression.Expansion+name+" ()} to invoke it without arguments.")
			mem.FreeString(a, name)
			result.Diagnostic.Tips = append(result.Diagnostic.Tips, tip)
		} else {
			result.Diagnostic.Tips = append(result.Diagnostic.Tips, owned(a, tip))
		}
	}
	return result
}

func (c *Context) InvalidRender(index int, actual core.Kind) Result {
	var expression *expr.Expr
	span := c.Span
	if index >= 0 && index < len(c.operationArguments) {
		expression = c.operationArguments[index]
		span = expression.Span
	}
	return renderFailure(c.Run, expression, span, actual)
}

func environmentDenied(a mem.Allocator, span source.Span, name string) Result {
	message := "environment-read access denied"
	if name != "" {
		message += " for " + name
	}
	result := failure(a, "CAP_DENIED", span, message)
	result.Diagnostic.Tips = append(result.Diagnostic.Tips, owned(a, "Use --allow-env=NAME to grant reads for that name. Definition configuration and child environment settings do not authorize environment reads."))
	return result
}

func (c *Context) EnvironmentDenied(name string) Result {
	return environmentDenied(c.Run, c.Span, name)
}

func cloneFailureText(a mem.Allocator, text string) string {
	if len(text) == 0 {
		return ""
	}
	b := mem.AllocSlice[byte](a, len(text), len(text))
	copy(b, []byte(text))
	return string(b)
}

// Expectations shared by InvalidArgument and InvalidElement. Rejected paths get
// a conversion tip only for these text-like values.
const (
	ExpectString = "string"
	ExpectJSON   = "JSON-compatible value"
)

func (c *Context) addPathTip(result *Result, expected string, actual core.Kind, tip string) {
	if actual == core.Path && (expected == ExpectString || expected == ExpectJSON) {
		c.AddTip(result, tip)
	}
}

// AddTip appends remediation advice to a failure created in this context.
func (c *Context) AddTip(result *Result, tip string) {
	result.Diagnostic.Tips = append(result.Diagnostic.Tips, owned(c.Run, tip))
}

// InvalidArgument identifies an operand without retaining its potentially
// sensitive value. Indices are zero-based here and one-based in messages.
func (c *Context) InvalidArgument(index int, expected string, actual core.Kind) Result {
	span := c.Span
	if index >= 0 && index < len(c.operationArguments) {
		span = c.operationArguments[index].Span
	}

	number := strconv.FormatInt(int64(index+1), 10)
	result := failure(c.Run, "EXPR_INVALID", span, "`"+c.OperationName+"` argument "+number+" expects "+expected+"; got "+core.KindName(actual))
	c.addPathTip(&result, expected, actual, "Convert the path to text with (str path).")
	attachSource(&result, c)
	return result
}

// InvalidElement keeps the primary location on the containing operand while
// identifying the rejected list item and its kind in the message.
func (c *Context) InvalidElement(index int, item int, expected string, actual core.Kind) Result {
	span := c.Span
	if index >= 0 && index < len(c.operationArguments) {
		span = c.operationArguments[index].Span
	}

	argNumber := strconv.FormatInt(int64(index+1), 10)
	itemNumber := strconv.FormatInt(int64(item+1), 10)
	result := failure(c.Run, "EXPR_INVALID", span, "`"+c.OperationName+"` argument "+argNumber+" item "+itemNumber+" expects "+expected+"; got "+core.KindName(actual))
	c.addPathTip(&result, expected, actual, "Convert paths to text with (map str paths).")
	attachSource(&result, c)
	return result
}

// InvalidOperation reports a value constraint or result contract, rather than
// inventing a type mismatch when all operand kinds are valid.
func (c *Context) InvalidOperation(message string) Result {
	result := failure(c.Run, "EXPR_INVALID", c.Span, "`"+c.OperationName+"` "+message)
	attachSource(&result, c)
	return result
}

func diagnosticSeverity(severity source.Severity) diagnostic.Severity {
	if severity == source.Warning {
		return diagnostic.Warning
	}
	return diagnostic.Error
}
