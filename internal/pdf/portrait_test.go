package pdf

import (
	"bytes"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// build makes a small PDF with a classic cross-reference table.
func build(page string) []byte {
	objs := []string{
		"<</Type/Catalog/Pages 2 0 R>>",
		"<</Type/Pages/Count 1/Kids[3 0 R]>>",
		page,
		"<</Length 30>>\nstream\n9 0 obj << /Type/Page (( >>\nendstream",
	}
	var b bytes.Buffer
	b.WriteString("%PDF-1.6\n")
	offs := []int{}
	for i, o := range objs {
		offs = append(offs, b.Len())
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	x := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, o := range offs {
		fmt.Fprintf(&b, "%010d 00000 n \n", o)
	}
	fmt.Fprintf(&b, "trailer\n<</Root 1 0 R/Size %d/ID[<AB><AB>]>>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, x)
	return b.Bytes()
}

const landscape = "<</Type/Page/MediaBox[0 0 623.6 283.5]/Group<</Type/Group/S/Transparency>>/Parent 2 0 R/Contents 4 0 R/Title (a >> b)>>"

func TestPortraitPutsLandscapeOnA4(t *testing.T) {
	in := build(landscape)
	out, err := Portrait(in)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(out, in) {
		t.Fatal("the original bytes must stay untouched")
	}
	tail := string(out[len(in):])
	if !strings.Contains(tail, "3 0 obj\n<</MediaBox[0 0 595.28 841.89]/Contents[5 0 R 4 0 R 6 0 R]/Type/Page/Group") ||
		strings.Contains(tail, "623.6") || !strings.Contains(tail, "/Title (a >> b)>>\nendobj") {
		t.Fatalf("new page object:\n%s", tail)
	}
	// 623.6 pt wide on 595.28 - 2*14.17 pt: scaled to fit, centred, at the top.
	if !strings.Contains(tail, "5 0 obj\n<</Length 39>>\nstream\nq 0.90914 0 0 0.90914 14.170 569.979 cm\nendstream") ||
		!strings.Contains(tail, "6 0 obj\n<</Length 1>>\nstream\nQ\nendstream") {
		t.Fatalf("new content streams:\n%s", tail)
	}
	xr := regexp.MustCompile(`(?s)\nxref\n(.*)trailer\n<<(.*)>>\nstartxref\n(\d+)\n%%EOF\n$`).FindStringSubmatch(tail)
	if xr == nil {
		t.Fatalf("xref section:\n%s", tail)
	}
	// Every new xref entry must point exactly at its object.
	for _, e := range regexp.MustCompile(`(\d+) 1\n(\d{10}) 00000 n \n`).FindAllStringSubmatch(xr[1], -1) {
		off, _ := strconv.Atoi(e[2])
		if !bytes.HasPrefix(out[off:], []byte(e[1]+" 0 obj")) {
			t.Errorf("xref entry for %s points at %q", e[1], out[off:off+8])
		}
	}
	old := bytes.LastIndex(in, []byte("startxref"))
	if !strings.Contains(xr[2], "/Root 1 0 R") || !strings.Contains(xr[2], "/Size 7") || !strings.Contains(xr[2], "/Prev "+strings.Fields(string(in[old+9:]))[0]) {
		t.Fatalf("trailer: %s", xr[2])
	}
	if x, _ := strconv.Atoi(xr[3]); !bytes.HasPrefix(out[x:], []byte("xref\n")) {
		t.Fatal("startxref does not point at the new xref")
	}
	again, err := Portrait(out)
	if err != nil || !bytes.Equal(again, out) {
		t.Fatal("a page already on A4 must not be moved again:", err)
	}
}

func TestPortraitKeepsOtherPages(t *testing.T) {
	for _, p := range []string{
		"<</Type/Page/MediaBox[0 0 283.5 623.6]/Parent 2 0 R/Contents 4 0 R>>",
		"<</Type/Page/MediaBox[0 0 623.6 283.5]/Rotate 90/Parent 2 0 R/Contents 4 0 R>>",
		"<</Type/Page/MediaBox[0 0 623.6 900]/CropBox[0 0 283.5 600]/Parent 2 0 R/Contents 4 0 R>>",
	} {
		in := build(p)
		if out, err := Portrait(in); err != nil || !bytes.Equal(out, in) {
			t.Errorf("%s changed: %v", p, err)
		}
	}
	// A small landscape page is not enlarged, and an existing contents array is kept in order.
	out, _ := Portrait(build("<</Type/Page/MediaBox[0 0 300 200]/Parent 2 0 R/Contents[4 0 R 4 0 R]>>"))
	if !bytes.Contains(out, []byte("/Contents[5 0 R 4 0 R 4 0 R 6 0 R]")) || !bytes.Contains(out, []byte("q 1.00000 0 0 1.00000 147.640 627.720 cm")) {
		t.Errorf("small page:\n%s", out)
	}
}

func TestPortraitRefuses(t *testing.T) {
	stream := []byte("%PDF-1.6\n1 0 obj\n<</Type/XRef/Size 2>>\nstream\nx\nendstream\nendobj\nstartxref\n9\n%%EOF\n")
	for name, in := range map[string][]byte{"not a PDF": []byte("hello"), "cross-reference stream": stream} {
		if _, err := Portrait(in); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
