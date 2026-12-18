package instrument

import (
	"go/parser"
	"go/token"
	"strings"
	"testing"
)

func TestEvilConstructs(t *testing.T) {
	const src = `//go:build linux || darwin
// +build linux darwin

package evil

import "errors"

func EvilAll(a, b, c, d bool, n int, s []int, v any, ch chan int) (res int) {
	// Chained && / ||
	if (a && b && c) || (b && !d) || (a && (c || d)) {
		res++
	}

	// if err := ...; err != nil + else if ladder
	if err := failIf(n < 0); err != nil {
		return -1
	} else if n == 0 {
		res = 0
	} else if n == 1 {
		res = 1
	} else if n == 2 {
		res = 2
	} else {
		res = n
	}

	// Infinite for {}
	for {
		if res >= 0 {
			break
		}
	}

	// range over nil slice
	var nilSlice []int
	for _, x := range nilSlice {
		res += x
	}
	for _, x := range s {
		res += x
	}

	// Multi-type type switch
	switch x := v.(type) {
	case int, int64:
		_ = x
		res += 10
	case string, []byte:
		_ = x
		res += 20
	default:
		res += 30
	}

	// select with default
	select {
	case val := <-ch:
		res += val
	default:
		res += 1
	}

	// Closures inside defer and return
	defer func() {
		if res > 100 {
			res = 100
		}
	}()

	fn := func() int {
		if a || b {
			return res + 1
		}
		return res
	}
	return fn()
}

func failIf(cond bool) error {
	if cond {
		return errors.New("failed")
	}
	return nil
}
`
	reg := NewRegistry()
	out, err := InstrumentFile(reg, "evil.go", []byte(src))
	if err != nil {
		t.Fatalf("InstrumentFile(evil.go) error = %v", err)
	}

	fset := token.NewFileSet()
	if _, err := parser.ParseFile(fset, "evil.go", out, parser.ParseComments); err != nil {
		t.Fatalf("instrumented evil.go is not valid Go: %v\n%s", err, out)
	}

	// Verify both //go:build and // +build tags are preserved with zero masking.
	outStr := string(out)
	if !strings.Contains(outStr, "//go:build linux || darwin") || !strings.Contains(outStr, "// +build linux darwin") {
		t.Fatalf("build tags were altered or stripped:\n%s", outStr)
	}

	// Verify rich branch instrumentation across chained &&/||, ladders, loops, switches, select, closures.
	var branches int
	for _, p := range reg.Probes {
		if p.Kind == ProbeBranch {
			branches++
		}
	}
	if branches < 25 {
		t.Fatalf("expected >= 25 branch probes in evil.go, got %d", branches)
	}
}

func TestEvilEmptyAndCommentOnlyFiles(t *testing.T) {
	const commentOnly = `//go:build windows
// +build windows

// Package empty contains only comments and no executable statements.
package empty
`
	reg := NewRegistry()
	out, err := InstrumentFile(reg, "empty.go", []byte(commentOnly))
	if err != nil {
		t.Fatalf("InstrumentFile(empty.go) error = %v", err)
	}
	if _, err := parser.ParseFile(token.NewFileSet(), "empty.go", out, parser.ParseComments); err != nil {
		t.Fatalf("instrumented empty.go is not valid Go: %v", err)
	}
	if len(reg.Probes) != 0 {
		t.Fatalf("expected 0 probes for comment-only file, got %d", len(reg.Probes))
	}
}
