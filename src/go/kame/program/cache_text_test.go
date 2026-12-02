package program

import (
	"kame/core"
	"slices"
	"testing"
)

func TestCacheTextBytesMatchHashSink(t *testing.T) {
	const text = "café/日本語"
	encoder := newCacheEncoder(nil, 9+2*len(text))
	defer encoder.free()
	hasher := hashSink{state: core.NewDigest()}
	for _, sink := range []manifestSink{&encoder, &hasher} {
		if !sink.appendText(text) || !sink.writeRaw(text) {
			t.Fatal("could not encode text at exact byte budget")
		}
	}
	var want [32]byte
	hasher.state.Sum(want[:])
	if n := len(encoder.buf); n != 9+2*len(text) || core.ContentSignature(encoder.buf).Digest != want {
		t.Fatalf("manifest bytes disagree with hash sink: %x", encoder.buf)
	}
}

func TestCacheRecordPreservesNonASCIIIdentity(t *testing.T) {
	want := cacheRecord{Identity: "café/日本語", Schema: 1, Manifest: []byte{1}}
	got := parseRecord(nil, recordBytes(&want))
	if got.Identity != want.Identity || !slices.Equal(got.Manifest, want.Manifest) {
		t.Fatalf("cache record identity = %q, manifest = %x", got.Identity, got.Manifest)
	}
}
