package runner

import (
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOverlayNonDestructiveAndBranchExecution(t *testing.T) {
	tmpMod := t.TempDir()

	goMod := "module example.com/demo\n\ngo 1.22\n"
	demoSrc := `package demo

import "errors"

func Eval(x int, items []int, v any, a, b bool) error {
	if x < 0 {
		return errors.New("negative")
	}
	sum := 0
	for i := 0; i < x; i++ {
		sum += i
	}
	for _, it := range items {
		sum += it
	}
	switch x {
	case 1:
		sum += 10
	case 2:
		sum += 20
	}
	switch v.(type) {
	case int:
		sum += 1
	case string:
		sum += 2
	}
	ch := make(chan int, 1)
	ch <- 1
	select {
	case <-ch:
		sum++
	default:
		sum--
	}
	if a && b {
		sum += 100
	}
	if a || b {
		sum += 200
	}
	_ = sum
	return nil
}
`
	demoTest := `package demo

import "testing"

func TestEval(t *testing.T) {
	if err := Eval(1, []int{1, 2}, 42, true, false); err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
}
`
	if err := os.WriteFile(filepath.Join(tmpMod, "go.mod"), []byte(goMod), 0o644); err != nil {
		t.Fatal(err)
	}
	demoPath := filepath.Join(tmpMod, "demo.go")
	if err := os.WriteFile(demoPath, []byte(demoSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmpMod, "demo_test.go"), []byte(demoTest), 0o644); err != nil {
		t.Fatal(err)
	}

	rep, code, err := Run(Config{
		WorkDir: tmpMod,
		Targets: []string{"./..."},
	})
	if err != nil || code != 0 {
		t.Fatalf("Run() code=%d err=%v", code, err)
	}

	// Verify non-destructiveness: demo.go is byte-for-byte unchanged and no extra files exist.
	afterSrc, err := os.ReadFile(demoPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(afterSrc) != demoSrc {
		t.Fatalf("working tree file was modified by overlay runner")
	}
	entries, err := os.ReadDir(tmpMod)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 3 {
		t.Fatalf("expected exactly 3 files in temp module, got %d", len(entries))
	}

	fc, ok := rep.Files["demo.go"]
	if !ok {
		t.Fatalf("expected demo.go in report files, got %v", rep.Files)
	}
	if len(fc.ExecutedLines) == 0 || len(fc.MissingLines) == 0 {
		t.Fatalf("expected both executed and missing lines, got exec=%v miss=%v", fc.ExecutedLines, fc.MissingLines)
	}
	if len(fc.ExecutedBranches) == 0 || len(fc.MissingBranches) == 0 {
		t.Fatalf("expected both executed and missing branches, got exec=%v miss=%v", fc.ExecutedBranches, fc.MissingBranches)
	}
}

func TestParseCoverProfile(t *testing.T) {
	tmpDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(tmpDir, "go.mod"), []byte("module example.com/cp\n\ngo 1.22\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	profile := `mode: set
example.com/cp/pkg/a.go:10.1,12.2 2 1
example.com/cp/pkg/a.go:13.1,15.2 2 0
`
	profPath := filepath.Join(tmpDir, "cover.out")
	if err := os.WriteFile(profPath, []byte(profile), 0o644); err != nil {
		t.Fatal(err)
	}

	rep, code, err := Run(Config{
		WorkDir:      tmpDir,
		CoverProfile: profPath,
	})
	if err != nil || code != 0 {
		t.Fatalf("Run(CoverProfile) code=%d err=%v", code, err)
	}
	fc, ok := rep.Files["pkg/a.go"]
	if !ok {
		t.Fatalf("expected pkg/a.go in report, got %v", rep.Files)
	}
	if len(fc.ExecutedLines) != 3 || fc.ExecutedLines[0] != 10 || fc.ExecutedLines[2] != 12 {
		t.Fatalf("ExecutedLines = %v, want [10 11 12]", fc.ExecutedLines)
	}
	if len(fc.MissingLines) != 3 || fc.MissingLines[0] != 13 || fc.MissingLines[2] != 15 {
		t.Fatalf("MissingLines = %v, want [13 14 15]", fc.MissingLines)
	}
}

func TestZeroNonStdlibImports(t *testing.T) {
	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	const modPrefix = "github.com/pare-dev/pare-go-cover/"

	err = filepath.WalkDir(repoRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if strings.HasPrefix(d.Name(), ".") && path != repoRoot {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(d.Name(), ".go") {
			return nil
		}
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		for _, imp := range f.Imports {
			p := strings.Trim(imp.Path.Value, `"`)
			if strings.HasPrefix(p, modPrefix) {
				continue
			}
			// Stdlib packages never contain a dot in their first path element.
			first := strings.Split(p, "/")[0]
			if strings.Contains(first, ".") {
				t.Errorf("non-stdlib import %q in %s", p, path)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
