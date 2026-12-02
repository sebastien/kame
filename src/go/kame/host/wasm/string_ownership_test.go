package wasm

import (
	"kame/core"
	"kame/diagnostic"
	"testing"
)

func TestGoStringsDoNotRetainRawHeap(t *testing.T) {
	heap := NewHeap(make([]byte, 2048))
	key := core.NewResourceKey(&heap, core.ResourceFile, "café")
	key.Free(&heap)
	pattern := core.NewPattern(&heap, "café")
	pattern.Free(&heap)
	d := diagnostic.Diagnostic{Code: "EXAMPLE", Message: "café"}
	clone := d.Clone(&heap)
	clone.Free(&heap)
	uri := core.ParseResourceURI(&heap, "mem://source/./caf%C3%A9")
	if uri.Error != "" || uri.URI.Canonical(&heap) != "mem://source/café" {
		t.Fatalf("unexpected URI: %+v", uri)
	}
	uri.URI.Free()
	if heap.UsedBytes != 0 {
		t.Fatalf("released strings retained %d raw heap bytes", heap.UsedBytes)
	}
}
