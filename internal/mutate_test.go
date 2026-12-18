package internal_test

import (
	"bytes"
	"encoding/json"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

type mutationSpec struct {
	relFile  string
	pkgArg   string
	funcName string
	oldOp    token.Token
	newOp    token.Token
	nth      int // 0-based occurrence of oldOp inside funcName
}

func TestASTMutationsKilled(t *testing.T) {
	repoRoot, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}

	mutants := []mutationSpec{
		// internal/instrument
		{
			relFile:  "internal/instrument/instrument.go",
			pkgArg:   "./internal/instrument",
			funcName: "RuntimeSource",
			oldOp:    token.LSS,
			newOp:    token.GEQ,
			nth:      0,
		},
		{
			relFile:  "internal/instrument/instrument.go",
			pkgArg:   "./internal/instrument",
			funcName: "instrumentExpr",
			oldOp:    token.EQL,
			newOp:    token.NEQ,
			nth:      0,
		},
		{
			relFile:  "internal/instrument/instrument.go",
			pkgArg:   "./internal/instrument",
			funcName: "instrumentStmtList",
			oldOp:    token.LOR,
			newOp:    token.LAND,
			nth:      0,
		},
		// internal/report
		{
			relFile:  "internal/report/report.go",
			pkgArg:   "./internal/report",
			funcName: "dedupSortInts",
			oldOp:    token.LSS,
			newOp:    token.GEQ,
			nth:      0,
		},
		{
			relFile:  "internal/report/report.go",
			pkgArg:   "./internal/report",
			funcName: "dedupSortBranches",
			oldOp:    token.NEQ,
			newOp:    token.EQL,
			nth:      0,
		},
		{
			relFile:  "internal/report/report.go",
			pkgArg:   "./internal/report",
			funcName: "WriteFile",
			oldOp:    token.NEQ,
			newOp:    token.EQL,
			nth:      1, // if dir != "."
		},
		// internal/runner
		{
			relFile:  "internal/runner/runner.go",
			pkgArg:   "./internal/runner",
			funcName: "buildReport",
			oldOp:    token.EQL,
			newOp:    token.NEQ,
			nth:      0,
		},
		{
			relFile:  "internal/runner/runner.go",
			pkgArg:   "./internal/runner",
			funcName: "Run",
			oldOp:    token.NEQ,
			newOp:    token.EQL,
			nth:      3, // if cfg.CoverProfile != ""
		},
		{
			relFile:  "internal/runner/coverprofile.go",
			pkgArg:   "./internal/runner",
			funcName: "normalizeCoverFile",
			oldOp:    token.LAND,
			newOp:    token.LOR,
			nth:      0,
		},
	}

	tmpDir := t.TempDir()

	for i, m := range mutants {
		absFile := filepath.Join(repoRoot, filepath.FromSlash(m.relFile))
		mutatedSrc, line, err := applyMutation(absFile, m)
		if err != nil {
			t.Fatalf("mutant %d (%s:%s %s->%s): %v", i, m.relFile, m.funcName, m.oldOp, m.newOp, err)
		}

		mutPath := filepath.Join(tmpDir, filepath.Base(m.relFile))
		if err := os.WriteFile(mutPath, mutatedSrc, 0o644); err != nil {
			t.Fatal(err)
		}
		overlay := struct {
			Replace map[string]string `json:"Replace"`
		}{
			Replace: map[string]string{absFile: mutPath},
		}
		overlayBytes, err := json.Marshal(overlay)
		if err != nil {
			t.Fatal(err)
		}
		overlayPath := filepath.Join(tmpDir, "overlay.json")
		if err := os.WriteFile(overlayPath, overlayBytes, 0o644); err != nil {
			t.Fatal(err)
		}

		cmd := exec.Command("go", "test", "-count=1", "-overlay", overlayPath, m.pkgArg)
		cmd.Dir = repoRoot
		if err := cmd.Run(); err == nil {
			t.Errorf("SURVIVOR: %s:%d in %s (%s -> %s)", m.relFile, line, m.funcName, m.oldOp, m.newOp)
		}
	}
}

func applyMutation(absFile string, m mutationSpec) ([]byte, int, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, absFile, nil, parser.ParseComments)
	if err != nil {
		return nil, 0, err
	}

	var mutatedLine int
	found := false
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name != m.funcName || fn.Body == nil {
			continue
		}
		seen := 0
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			if found {
				return false
			}
			be, ok := n.(*ast.BinaryExpr)
			if !ok || be.Op != m.oldOp {
				return true
			}
			if seen == m.nth {
				be.Op = m.newOp
				mutatedLine = fset.Position(be.OpPos).Line
				found = true
				return false
			}
			seen++
			return true
		})
	}
	if !found {
		return nil, 0, os.ErrNotExist
	}

	var buf bytes.Buffer
	if err := format.Node(&buf, fset, file); err != nil {
		return nil, 0, err
	}
	return buf.Bytes(), mutatedLine, nil
}
