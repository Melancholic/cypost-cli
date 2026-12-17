package pdf

import (
	"bytes"
	"testing"
)

func TestSample(t *testing.T) {
	b := Sample("A-1 (x\\y) é")
	if !bytes.HasPrefix(b, []byte("%PDF-")) || !bytes.Contains(b, []byte(`(Reference: A-1 \(x\\y\) ?) Tj`)) {
		t.Fatalf("%s", b)
	}
	p, err := Portrait(b)
	if err != nil || !bytes.Contains(p, []byte("/MediaBox[0 0 595.28 841.89]")) {
		t.Fatal("Portrait must handle the sample:", err)
	}
}
