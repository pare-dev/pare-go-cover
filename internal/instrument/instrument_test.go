package instrument

import (
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"strings"
	"testing"
)

func TestInstrumentAllBranchConstructs(t *testing.T) {
	const src = `//go:build linux

package sample

import "errors"

type box struct{ f bool }

func checkAll(x int, items []int, v any, ch1, ch2 chan int, a, b bool, ptr *bool) error {
	const c = true && false
	type localT int
	var vx = a && b
	_ = vx
	;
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
	for {
		break
	}
	for _, it := range items {
		_ = it
	}
L1:
	for _, it := range items {
		_ = it
		break L1
	}
L2:
L3:
	x++
	{
		x--
	}
	switch y := x; y {
	case 1:
		x = 2
	default:
		x = 3
	}
	switch x {
	case 1:
		x = 2
	}
	switch y := v; y.(type) {
	case int:
		x = 4
	default:
		x = 5
	}
	switch v.(type) {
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
	if (!a) && (a || b) {
		x = 9
	}
	fn := func() {
		if a {
			x = 11
		}
	}
	go fn()
	defer fn()
	ch1 <- x
	arr := []bool{a && b}
	m := map[string]bool{"k": a || b}
	_ = arr[0]
	_ = arr[0:1:1]
	_ = m["k"]
	bx := box{f: a && b}
	_ = bx.f
	_ = v.(int)
	_ = *ptr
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
	if lineProbes == 0 || branchProbes < 20 {
		t.Fatalf("expected lineProbes>0 and branchProbes>=20, got lines=%d branches=%d", lineProbes, branchProbes)
	}

	if reg.MaxID() == 0 {
		t.Fatalf("expected reg.MaxID() > 0")
	}
	// Verify RuntimeSource parses as valid Go and sizes __pareHits accurately.
	rt0 := RuntimeSource("sample", 0)
	if !strings.Contains(string(rt0), "make([]uint32, 2)") {
		t.Fatalf("RuntimeSource(0) should allocate minimum size 2:\n%s", rt0)
	}
	if _, err := parser.ParseFile(token.NewFileSet(), "pare_cover_rt.go", rt0, 0); err != nil {
		t.Fatalf("RuntimeSource(0) is not valid Go: %v\n%s", err, rt0)
	}
	rtN := RuntimeSource("sample", 10)
	if !strings.Contains(string(rtN), "make([]uint32, 11)") {
		t.Fatalf("RuntimeSource(10) should allocate size 11:\n%s", rtN)
	}
	if _, err := parser.ParseFile(token.NewFileSet(), "pare_cover_rt.go", rtN, 0); err != nil {
		t.Fatalf("RuntimeSource(10) is not valid Go: %v\n%s", err, rtN)
	}
}

func TestInstrumentErrorsAndEdgeCases(t *testing.T) {
	reg := NewRegistry()
	if _, err := InstrumentFile(reg, "bad.go", []byte("not valid go")); err == nil {
		t.Fatalf("expected parse error for invalid Go source")
	}

	pkg, err := PackageName("ok.go", []byte("package mypkg\n"))
	if err != nil || pkg != "mypkg" {
		t.Fatalf("PackageName() = (%q, %v), want (mypkg, nil)", pkg, err)
	}
	if _, err := PackageName("bad.go", []byte("not go")); err == nil {
		t.Fatalf("expected PackageName error")
	}

	// Format error path via hook.
	origFormat := formatNode
	defer func() { formatNode = origFormat }()
	formatNode = func(io.Writer, *token.FileSet, any) error {
		return errors.New("format boom")
	}
	if _, err := InstrumentFile(reg, "ok.go", []byte("package ok\n")); err == nil {
		t.Fatalf("expected format error")
	}
	formatNode = origFormat

	// Edge cases on internal AST helpers.
	fset := token.NewFileSet()
	fi := &fileInstrumentor{fset: fset, reg: reg, relPath: "edge.go"}

	if got := fi.lineOf(token.NoPos); got != 1 {
		t.Fatalf("lineOf(NoPos) = %d, want 1", got)
	}
	// A synthetic pos not in fset yields Line == 0, clamped to 1.
	if got := fi.lineOf(token.Pos(999)); got != 1 {
		t.Fatalf("lineOf(unregistered) = %d, want 1", got)
	}
	if got := fi.firstLineOfBlock(nil); got != 1 {
		t.Fatalf("firstLineOfBlock(nil) = %d, want 1", got)
	}
	if got := fi.firstLineOfBlock(&ast.BlockStmt{}); got != 1 {
		t.Fatalf("firstLineOfBlock(empty) = %d, want 1", got)
	}
	if got := fi.instrumentSingleStmt(nil); got != nil {
		t.Fatalf("instrumentSingleStmt(nil) = %v, want nil", got)
	}
	if got := fi.instrumentExpr(nil); got != nil {
		t.Fatalf("instrumentExpr(nil) = %v, want nil", got)
	}

	// Defensive guards in decl/switch/type-switch/select/if/go/defer/range/funclit.
	fi.instrumentDeclStmt(&ast.DeclStmt{Decl: &ast.BadDecl{}})
	fi.instrumentDeclStmt(&ast.DeclStmt{Decl: &ast.GenDecl{Tok: token.VAR, Specs: []ast.Spec{&ast.ImportSpec{}}}})
	fi.instrumentSwitchStmt(&ast.SwitchStmt{Body: &ast.BlockStmt{List: []ast.Stmt{&ast.EmptyStmt{}}}})
	fi.instrumentTypeSwitchStmt(&ast.TypeSwitchStmt{Body: &ast.BlockStmt{List: []ast.Stmt{&ast.EmptyStmt{}}}})
	fi.instrumentSelectStmt(&ast.SelectStmt{Body: &ast.BlockStmt{List: []ast.Stmt{&ast.EmptyStmt{}}}})
	fi.instrumentSingleStmt(&ast.GoStmt{})
	fi.instrumentSingleStmt(&ast.DeferStmt{})
	fi.instrumentIfStmt(&ast.IfStmt{Body: &ast.BlockStmt{}, Else: &ast.EmptyStmt{}})
	fi.instrumentRangeStmt(&ast.RangeStmt{Body: &ast.BlockStmt{}})
	fi.instrumentExpr(&ast.FuncLit{})
}
