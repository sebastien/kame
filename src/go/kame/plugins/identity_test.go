package plugins

import (
	"kame/lang/eval"
	"testing"
)

func TestFreshnessIdentityIncludesProvider(t *testing.T) {
	register := func(name, version string) *eval.Registry {
		r := eval.NewRegistry(nil)
		t.Cleanup(r.Free)
		if !Register(nil, r, []Plugin{{Name: name, Version: "1", Operations: []Operation{{Name: "label", Version: version}}}}) {
			t.Fatal("registration failed")
		}
		return r
	}
	first := register("alpha", "1")
	for _, other := range []*eval.Registry{register("beta", "1"), register("alpha", "2")} {
		l, r := first.TaskKey(nil, "build", "label"), other.TaskKey(nil, "build", "label")
		if !l.OK || !r.OK || l.Key == r.Key || first.Items[0].VersionSignature().Equal(other.Items[0].VersionSignature()) {
			t.Fatal("different implementations must have distinct task keys and operation signatures")
		}
	}
}
