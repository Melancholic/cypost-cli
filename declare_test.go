package main

import (
	"context"
	"strings"
	"testing"
)

func TestDeclare(t *testing.T) {
	for in, want := range map[string]bool{"y\nyes\nY\n": true, "y\nn\ny\n": false, "y\n": false, "": false} {
		var out strings.Builder
		if got := declare(context.Background(), strings.NewReader(in), &out); got != want {
			t.Errorf("%q: got %v", in, got)
		}
		if asked := strings.Count(out.String(), "Do you accept?"); want && asked != len(declarations) {
			t.Errorf("%q: asked %d times", in, asked)
		}
	}
	var out strings.Builder
	declare(context.Background(), strings.NewReader("y\ny\ny\n"), &out)
	for _, d := range declarations[1:] {
		if !strings.Contains(out.String(), d.Link) {
			t.Errorf("the prompt does not show %s", d.Link)
		}
	}
}
