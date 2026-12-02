package rule_test

import (
	"kame/lang/expr"
	"kame/lang/rule"
	"kame/lang/script"
	"testing"
)

func TestRuleGrammarRequiresExplicitComposition(t *testing.T) {
	standalone := expr.Parse(nil, "input", "task hello")
	defer standalone.Free()
	if len(standalone.Diagnostics) == 0 {
		t.Fatal("linking rule changed the standalone expression grammar")
	}

	full := rule.ParseExpression(nil, "input", "task hello")
	defer full.Free()
	if len(full.Diagnostics) != 0 || full.Expr == nil || full.Expr.Kind != expr.RuleValue {
		t.Fatalf("full grammar did not parse a rule value: %+v", full.Diagnostics)
	}

	file := script.ParseKameFile(nil, "Kamefile", "value = (task hello)\n")
	defer file.Free()
	if len(file.Diagnostics) != 0 || len(file.Items) != 1 {
		t.Fatalf("file failed to parse a nested rule value: %+v", file.Diagnostics)
	}
}
