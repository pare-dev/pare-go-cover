package instrument

import (
	"go/parser"
	"go/token"
	"strings"
	"testing"
)

func TestInstrumentAllBranchConstructs(t *testing.T) {
	const src = `//go:build linux

package sample

import "errors"

func checkAll(x int, items []int, v any, ch1, ch2 chan int, a, b bool) error {
	if err := mayFail(x); err != nil {
		return err
	}
	if x > 10 {
		x = 10
	} else if x < 0 {
		x = 0
	} else {
		x++
	}
	for i := 0; i < x; i++ {
		_ = i
	}
	for _, it := range items {
		_ = it
	}
	switch x {
	case 1:
		x = 2
	case 2:
		x = 3
	}
	switch v.(type) {
	case int:
		x = 4
	case string:
		x = 5
	}
	select {
	case <-ch1:
		x = 6
	case <-ch2:
		x = 7
	default:
		x = 8
	}
	if a && b {
		x = 9
	}
	if a || b {
		x = 10
	}
	return nil
}

func mayFail(x int) error {
	if x < 0 {
		return errors.New("neg")
	}
	return nil
}
`
	reg := NewRegistry()
	out, err := InstrumentFile(reg, "sample.go", []byte(src))
	if err != nil {
		t.Fatalf("InstrumentFile() error = %v", err)
	}

	// Must parse cleanly as valid Go.
	fset := token.NewFileSet()
	if _, err := parser.ParseFile(fset, "sample.go", out, parser.ParseComments); err != nil {
		t.Fatalf("instrumented output is not valid Go: %v\n%s", err, out)
	}

	// Build tag must remain untouched (no OS/build-tag masking).
	if !strings.Contains(string(out), "//go:build linux") {
		t.Fatalf("expected build tag to be preserved without masking")
	}

	var lineProbes, branchProbes int
	for _, p := range reg.Probes {
		switch p.Kind {
		case ProbeLine:
			lineProbes++
		case ProbeBranch:
			branchProbes++
		}
	}
	if lineProbes == 0 {
		t.Fatalf("expected line probes > 0")
	}
	// We have: 3 if stmts + else-if (8), 1 for (2), 1 range (2), 1 switch + implicit default (3),
	// 1 type switch + implicit default (3), 1 select (3), && (2), || (2), plus 1 if in mayFail (2) = 27+ branches.
	if branchProbes < 20 {
		t.Fatalf("expected >= 20 branch probes across all constructs, got %d", branchProbes)
	}

	// Verify RuntimeSource parses as valid Go.
	rt := RuntimeSource("sample", reg.MaxID())
	if _, err := parser.ParseFile(token.NewFileSet(), "pare_cover_rt.go", rt, 0); err != nil {
		t.Fatalf("RuntimeSource() is not valid Go: %v\n%s", err, rt)
	}
}
