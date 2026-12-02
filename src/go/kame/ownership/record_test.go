package ownership

import (
	"strings"
	"testing"
)

func TestRecordPreservesNonASCIIPath(t *testing.T) {
	s := Store{}
	want := record{Path: "café/日本語.txt", Producer: "make-café", Batch: strings.Repeat("a", 64), Accepted: true}
	got := s.decode(s.encode(&want))
	if s.Status != 0 || got != want {
		t.Fatalf("ownership record did not round-trip: %+v (status %d)", got, s.Status)
	}
}
