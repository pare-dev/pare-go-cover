package internal_test

import (
	"bytes"
	"fmt"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/pare-dev/pare-go-cover/internal/instrument"
	"github.com/pare-dev/pare-go-cover/internal/report"
	"github.com/pare-dev/pare-go-cover/internal/runner"
)

func TestScale250FilesMemoryAndDeterminism(t *testing.T) {
	tmpMod := t.TempDir()
	if err := os.WriteFile(filepath.Join(tmpMod, "go.mod"), []byte("module example.com/scale\n\ngo 1.22\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	const numPkgs = 5
	const filesPerPkg = 50 // 5 * 50 = 250 files
	for p := 0; p < numPkgs; p++ {
		pkgName := fmt.Sprintf("pkg%d", p)
		pkgDir := filepath.Join(tmpMod, pkgName)
		if err := os.MkdirAll(pkgDir, 0o755); err != nil {
			t.Fatal(err)
		}
		var testCalls strings.Builder
		for f := 0; f < filesPerPkg; f++ {
			fnName := fmt.Sprintf("Fn%d", f)
			src := fmt.Sprintf(`package %s

func %s(x int) int {
	if x > 0 && x < 10 {
		return x + 1
	}
	return 0
}
`, pkgName, fnName)
			filePath := filepath.Join(pkgDir, fmt.Sprintf("file_%03d.go", f))
			if err := os.WriteFile(filePath, []byte(src), 0o644); err != nil {
				t.Fatal(err)
			}
			fmt.Fprintf(&testCalls, "\tif %s(5) != 6 { t.Fail() }\n", fnName)
		}
		testSrc := fmt.Sprintf("package %s\n\nimport \"testing\"\n\nfunc TestAll(t *testing.T) {\n%s}\n", pkgName, testCalls.String())
		if err := os.WriteFile(filepath.Join(pkgDir, "all_test.go"), []byte(testSrc), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	runtime.GC()
	var mBefore, mAfter runtime.MemStats
	runtime.ReadMemStats(&mBefore)

	rep1, code1, err1 := runner.Run(runner.Config{WorkDir: tmpMod})
	if err1 != nil || code1 != 0 {
		t.Fatalf("run 1 failed: code=%d err=%v", code1, err1)
	}
	json1, err := report.MarshalJSON(rep1)
	if err != nil {
		t.Fatalf("MarshalJSON run 1: %v", err)
	}

	runtime.GC()
	runtime.ReadMemStats(&mAfter)

	// Bounded live heap check: < 256 MiB retained after GC.
	const maxHeapBytes = 256 << 20
	if mAfter.HeapAlloc > maxHeapBytes {
		t.Fatalf("HeapAlloc = %d bytes, exceeds bound %d bytes", mAfter.HeapAlloc, maxHeapBytes)
	}

	if len(rep1.Files) != numPkgs*filesPerPkg {
		t.Fatalf("expected %d files in report, got %d", numPkgs*filesPerPkg, len(rep1.Files))
	}

	// Second consecutive run must be byte-for-byte identical.
	rep2, code2, err2 := runner.Run(runner.Config{WorkDir: tmpMod})
	if err2 != nil || code2 != 0 {
		t.Fatalf("run 2 failed: code=%d err=%v", code2, err2)
	}
	json2, err := report.MarshalJSON(rep2)
	if err != nil {
		t.Fatalf("MarshalJSON run 2: %v", err)
	}
	if !bytes.Equal(json1, json2) {
		t.Fatalf("reports across two consecutive 250-file runs are not byte-for-byte identical")
	}
}

func TestScaleHighBranchSingleFile(t *testing.T) {
	var b strings.Builder
	b.WriteString("package highbranch\n\nfunc Mega(x int, a, b bool) int {\n\tsum := 0\n")
	for i := 0; i < 100; i++ {
		fmt.Fprintf(&b, "\tif (x == %d && a) || b {\n\t\tsum += %d\n\t}\n", i, i)
	}
	b.WriteString("\treturn sum\n}\n")

	reg := instrument.NewRegistry()
	out, err := instrument.InstrumentFile(reg, "mega.go", []byte(b.String()))
	if err != nil {
		t.Fatalf("InstrumentFile(mega.go) error = %v", err)
	}
	if _, err := parser.ParseFile(token.NewFileSet(), "mega.go", out, 0); err != nil {
		t.Fatalf("instrumented mega.go is not valid Go: %v", err)
	}
	var branches int
	for _, p := range reg.Probes {
		if p.Kind == instrument.ProbeBranch {
			branches++
		}
	}
	// Each iteration has 1 if (2) + 1 && (2) + 1 || (2) = 6 branches -> 600 branches.
	if branches < 600 {
		t.Fatalf("expected >= 600 branch probes, got %d", branches)
	}
}

func TestScaleVendorAndGitPruning(t *testing.T) {
	tmpMod := t.TempDir()
	if err := os.WriteFile(filepath.Join(tmpMod, "go.mod"), []byte("module example.com/prune\n\ngo 1.22\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmpMod, "real.go"), []byte("package prune\n\nfunc Real() int { return 1 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmpMod, "real_test.go"), []byte("package prune\n\nimport \"testing\"\n\nfunc TestReal(t *testing.T) { if Real() != 1 { t.Fail() } }\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	for _, dir := range []string{"vendor/lib", ".git/objects"} {
		full := filepath.Join(tmpMod, dir)
		if err := os.MkdirAll(full, 0o755); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 25; i++ {
			p := filepath.Join(full, fmt.Sprintf("decoy_%02d.go", i))
			if err := os.WriteFile(p, []byte("package decoy\nfunc D() {}\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}

	rep, code, err := runner.Run(runner.Config{WorkDir: tmpMod})
	if err != nil || code != 0 {
		t.Fatalf("Run() code=%d err=%v", code, err)
	}
	if len(rep.Files) != 1 {
		t.Fatalf("expected exactly 1 file after vendor/.git pruning, got %d: %v", len(rep.Files), rep.Files)
	}
	if _, ok := rep.Files["real.go"]; !ok {
		t.Fatalf("expected real.go in report, got %v", rep.Files)
	}
}
