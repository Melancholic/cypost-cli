package pdf

import (
	"bytes"
	"fmt"
	"strings"
)

// Sample makes a one-page landscape PDF, the size of a real label, that says it is not one.
// Dry runs return it so callers can test their label handling. It uses a classic
// cross-reference table, so Portrait works on it.
func Sample(reference string) []byte {
	lines := []string{
		"SAMPLE LABEL - NOT A SHIPMENT",
		"Dry run: nothing was created and nothing will be sent.",
		"Reference: " + reference,
	}
	var c strings.Builder
	c.WriteString("2 w 10 10 603.6 263.5 re S\nBT\n/F1 26 Tf 30 200 Td\n")
	for i, l := range lines {
		if i == 1 {
			c.WriteString("/F1 14 Tf 0 -50 Td\n")
		} else if i > 1 {
			c.WriteString("0 -28 Td\n")
		}
		fmt.Fprintf(&c, "(%s) Tj\n", text(l, 70))
	}
	c.WriteString("ET\n")

	objs := []string{
		"<</Type/Catalog/Pages 2 0 R>>",
		"<</Type/Pages/Count 1/Kids[3 0 R]>>",
		"<</Type/Page/Parent 2 0 R/MediaBox[0 0 623.6 283.5]/Resources<</Font<</F1 5 0 R>>>>/Contents 4 0 R>>",
		fmt.Sprintf("<</Length %d>>\nstream\n%sendstream", c.Len(), c.String()),
		"<</Type/Font/Subtype/Type1/BaseFont/Helvetica-Bold>>",
	}
	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n")
	offs := make([]int, len(objs))
	for i, o := range objs {
		offs[i] = b.Len()
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	x := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, o := range offs {
		fmt.Fprintf(&b, "%010d 00000 n \n", o)
	}
	fmt.Fprintf(&b, "trailer\n<</Root 1 0 R/Size %d>>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, x)
	return b.Bytes()
}

// text makes s safe inside a PDF string with a standard font: printable ASCII only, cut to max.
func text(s string, max int) string {
	var b strings.Builder
	for i, r := range []rune(s) {
		if i == max {
			b.WriteString("...")
			break
		}
		switch {
		case r == '(' || r == ')' || r == '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case r < 0x20 || r > 0x7e:
			b.WriteByte('?')
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}
