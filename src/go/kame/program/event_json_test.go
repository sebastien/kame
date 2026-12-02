package program

import (
	"bytes"
	"encoding/json"
	"kame/core"
	"testing"
)

func TestJSONEventDistinguishesPathKinds(t *testing.T) {
	for kind, want := range map[core.Kind]string{
		core.Path: "path", core.PathPattern: "path-pattern", core.PathTemplate: "path-template",
	} {
		var out bytes.Buffer
		WriteJSONEvent(&out, Event{Kind: TargetValue, Value: core.Value{Kind: kind, Text: "./input"}})
		var event struct{ Value struct{ Kind, Data string } }
		if err := json.Unmarshal(out.Bytes(), &event); err != nil || event.Value.Kind != want || event.Value.Data != "./input" {
			t.Fatalf("%s event: %s (err=%v)", want, &out, err)
		}
	}
}
