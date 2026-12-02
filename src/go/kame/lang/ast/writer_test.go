package ast

import (
	"bytes"
	"io"
	"testing"
)

type rejectFinalNewline struct{ out bytes.Buffer }

func (w *rejectFinalNewline) Write(data []byte) (int, error) {
	if bytes.Equal(data, []byte("\n")) {
		return 0, io.ErrClosedPipe
	}
	return w.out.Write(data)
}

func TestWriteASTReportsFinalWriteFailure(t *testing.T) {
	var w rejectFinalNewline
	if status := WriteAST(&w, "expr", "input", "42"); status != 1 {
		t.Fatalf("WriteAST returned %d after a failed final write", status)
	}
}
