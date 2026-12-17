// Package pdf puts landscape pages on a portrait A4 sheet, still horizontal. It appends
// an incremental update, so the original bytes stay untouched.
package pdf

import (
	"bytes"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
)

var (
	reObj      = regexp.MustCompile(`(\d+)\s+(\d+)\s+obj\b`)
	rePage     = regexp.MustCompile(`/Type\s*/Page\b`)
	reBox      = regexp.MustCompile(`/(Crop|Media)Box\s*\[\s*([-+\d.]+)\s+([-+\d.]+)\s+([-+\d.]+)\s+([-+\d.]+)\s*\]`)
	reRotate   = regexp.MustCompile(`/Rotate\s+(-?\d+)`)
	reBoxes    = regexp.MustCompile(`/(Media|Crop|Bleed|Trim|Art)Box\s*\[[^\]]*\]`)
	reContents = regexp.MustCompile(`/Contents\s*(\d+\s+\d+\s+R|\[[^\]]*\])`)
	reSize     = regexp.MustCompile(`/Size\s+(\d+)`)
	rePrev     = regexp.MustCompile(`/(Prev|XRefStm)\s+\d+`)
	reXRefStm  = regexp.MustCompile(`/XRefStm\b`)
	reNotSpace = regexp.MustCompile(`\S`)
)

type page struct {
	num, gen int
	dict     []byte
}

// A4 in points, and the margin kept free for printers that cannot print to the edge.
const a4W, a4H, margin = 595.28, 841.89, 14.17

// Portrait puts every landscape page at the top of a portrait A4 sheet, horizontal and
// scaled down only as far as needed to fit. A PDF without landscape pages comes back unchanged.
func Portrait(b []byte) ([]byte, error) {
	at := bytes.LastIndex(b, []byte("startxref"))
	if at < 0 {
		return nil, errors.New("not a PDF: no startxref")
	}
	f := bytes.Fields(b[at+len("startxref"):])
	if len(f) == 0 {
		return nil, errors.New("not a PDF: no xref offset")
	}
	prev, err := strconv.Atoi(string(f[0]))
	if err != nil || prev < 0 || prev >= len(b) {
		return nil, errors.New("not a PDF: bad xref offset")
	}
	// Only classic cross-reference tables: objects inside compressed streams are out of reach.
	if !bytes.HasPrefix(bytes.TrimLeft(b[prev:], " \r\n\t"), []byte("xref")) {
		return nil, errors.New("this PDF uses a cross-reference stream, which is not supported")
	}
	t := bytes.LastIndex(b[:at], []byte("trailer"))
	if t < 0 {
		return nil, errors.New("not a PDF: no trailer")
	}
	trailer, ok := dict(b, t)
	if !ok {
		return nil, errors.New("not a PDF: unreadable trailer")
	}
	if reXRefStm.Match(trailer) {
		return nil, errors.New("this PDF uses a cross-reference stream, which is not supported")
	}
	m := reSize.FindSubmatch(trailer)
	if m == nil {
		return nil, errors.New("not a PDF: the trailer has no /Size")
	}
	size, _ := strconv.Atoi(string(m[1]))

	pages, err := scan(b)
	if err != nil {
		return nil, err
	}
	nums := make([]int, 0, len(pages))
	for n := range pages {
		nums = append(nums, n)
	}
	sort.Ints(nums)

	type object struct {
		num, gen int
		body     []byte
	}
	var objs []object
	for _, n := range nums {
		p := pages[n]
		d, before, after, ok := onA4(p.dict, size, size+1)
		if !ok {
			continue
		}
		objs = append(objs, object{p.num, p.gen, d}, object{size, 0, stream(before)}, object{size + 1, 0, stream(after)})
		size += 2
	}
	if len(objs) == 0 {
		return b, nil
	}

	out := bytes.NewBuffer(append([]byte(nil), b...))
	if !bytes.HasSuffix(b, []byte("\n")) {
		out.WriteByte('\n')
	}
	offsets := make([]int, len(objs))
	for i, o := range objs {
		offsets[i] = out.Len()
		fmt.Fprintf(out, "%d %d obj\n%s\nendobj\n", o.num, o.gen, o.body)
	}
	xref := out.Len()
	out.WriteString("xref\n")
	for i, o := range objs {
		// Each entry is exactly 20 bytes, as the format requires.
		fmt.Fprintf(out, "%d 1\n%010d %05d n \n", o.num, offsets[i], o.gen)
	}
	inner := rePrev.ReplaceAll(trailer[2:len(trailer)-2], nil)
	inner = reSize.ReplaceAll(inner, []byte("/Size "+strconv.Itoa(size)))
	fmt.Fprintf(out, "trailer\n<<%s /Prev %d>>\nstartxref\n%d\n%%%%EOF\n", bytes.TrimSpace(inner), prev, xref)
	return out.Bytes(), nil
}

func stream(s string) []byte {
	return []byte(fmt.Sprintf("<</Length %d>>\nstream\n%s\nendstream", len(s), s))
}

// scan returns the latest version of every page object, stepping over streams.
func scan(b []byte) (map[int]page, error) {
	pages := map[int]page{}
	for i := 0; i < len(b); {
		m := reObj.FindSubmatchIndex(b[i:])
		if m == nil {
			break
		}
		start := i + m[1]
		num, _ := strconv.Atoi(string(b[i+m[2] : i+m[3]]))
		gen, _ := strconv.Atoi(string(b[i+m[4] : i+m[5]]))
		i = start
		k := reNotSpace.FindIndex(b[start:])
		if k == nil || !bytes.HasPrefix(b[start+k[0]:], []byte("<<")) {
			continue
		}
		d, ok := dict(b, start+k[0])
		if !ok {
			return nil, fmt.Errorf("object %d is unreadable", num)
		}
		i = start + k[0] + len(d)
		if rePage.Match(d) {
			pages[num] = page{num, gen, d}
		} else {
			delete(pages, num)
		}
		if rest := bytes.TrimLeft(b[i:], " \r\n\t"); bytes.HasPrefix(rest, []byte("stream")) {
			e := bytes.Index(rest, []byte("endstream"))
			if e < 0 {
				return nil, fmt.Errorf("object %d has no end of stream", num)
			}
			i = len(b) - len(rest) + e + len("endstream")
		}
	}
	if len(pages) == 0 {
		return nil, errors.New("no pages found")
	}
	return pages, nil
}

// dict returns the dictionary starting at the first "<<" from i, nested ones included.
func dict(b []byte, i int) ([]byte, bool) {
	s := bytes.Index(b[i:], []byte("<<"))
	if s < 0 {
		return nil, false
	}
	s += i
	depth := 0
	for j := s; j < len(b); j++ {
		switch {
		case bytes.HasPrefix(b[j:], []byte("<<")):
			depth++
			j++
		case bytes.HasPrefix(b[j:], []byte(">>")):
			depth--
			j++
			if depth == 0 {
				return b[s : j+1], true
			}
		case b[j] == '(': // a literal string may hold unbalanced brackets
			for n := 0; j < len(b); j++ {
				if b[j] == '\\' {
					j++
				} else if b[j] == '(' {
					n++
				} else if b[j] == ')' {
					if n--; n == 0 {
						break
					}
				}
			}
		case b[j] == '<':
			if e := bytes.IndexByte(b[j:], '>'); e >= 0 {
				j += e
			}
		case b[j] == '%':
			if e := bytes.IndexAny(b[j:], "\r\n"); e >= 0 {
				j += e
			}
		}
	}
	return nil, false
}

// onA4 returns the page dictionary moved onto a portrait A4 sheet, with the content
// streams to draw before and after the page's own (objects pre and post).
func onA4(d []byte, pre, post int) (page []byte, before, after string, ok bool) {
	if m := reRotate.FindSubmatch(d); m != nil {
		if r, _ := strconv.Atoi(string(m[1])); r%360 != 0 {
			return nil, "", "", false // already turned by the viewer: leave as it is
		}
	}
	var box []float64
	for _, m := range reBox.FindAllSubmatch(d, -1) {
		if box != nil && string(m[1]) == "Media" {
			continue // the crop box is what is shown
		}
		box = box[:0]
		for _, v := range m[2:] {
			f, err := strconv.ParseFloat(string(v), 64)
			if err != nil {
				return nil, "", "", false
			}
			box = append(box, f)
		}
	}
	c := reContents.FindSubmatch(d)
	if len(box) != 4 || c == nil {
		return nil, "", "", false
	}
	x0, y0 := min(box[0], box[2]), min(box[1], box[3])
	w, h := abs(box[2]-box[0]), abs(box[3]-box[1])
	if w <= h {
		return nil, "", "", false
	}
	s := min(1, (a4W-2*margin)/w, (a4H-2*margin)/h)
	tx := (a4W-s*w)/2 - s*x0
	ty := a4H - margin - s*h - s*y0
	// The page's own content may change the graphics state; q/Q keep it inside the transform.
	before = fmt.Sprintf("q %.5f 0 0 %.5f %.3f %.3f cm", s, s, tx, ty)
	after = "Q"

	old := bytes.TrimSpace(c[1])
	if old[0] == '[' {
		old = bytes.TrimSpace(old[1 : len(old)-1])
	}
	d = reBoxes.ReplaceAll(d, nil)
	d = reContents.ReplaceAll(d, nil)
	page = append([]byte(fmt.Sprintf("<</MediaBox[0 0 %.2f %.2f]/Contents[%d 0 R %s %d 0 R]", a4W, a4H, pre, old, post)), d[2:]...)
	return page, before, after, true
}

func abs(f float64) float64 {
	if f < 0 {
		return -f
	}
	return f
}
