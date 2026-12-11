package usecases

import (
	"runtime"
	"testing"
	"time"
)

// raymond leaks its lexer goroutine on every template it fails to parse, and
// Go-syntax templates always fail it. Rendering one for each of fifty
// recipients used to leave fifty goroutines behind; now it is at most the one
// from the first parse.
func TestRenderingAGoTemplateRepeatedlyLeaksAtMostOnce(t *testing.T) {
	r := NewTemplateRenderer()
	data := map[string]any{"Name": "Ada"}
	before := runtime.NumGoroutine()
	for range 50 {
		out, err := r.Render("Hello {{.Name}}", data, false)
		if err != nil || out != "Hello Ada" {
			t.Fatalf("Render = %q, %v", out, err)
		}
	}
	time.Sleep(20 * time.Millisecond)
	if leaked := runtime.NumGoroutine() - before; leaked > 1 {
		t.Fatalf("%d goroutines left behind by 50 renders of one template", leaked)
	}
}
