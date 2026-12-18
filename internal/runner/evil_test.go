package runner

import (
	"os"
	"path/filepath"
	"testing"
)

func TestEvilReadOnlyOverlayAndDecoyPruning(t *testing.T) {
	tmpMod := t.TempDir()

	if err := os.WriteFile(filepath.Join(tmpMod, "go.mod"), []byte("module example.com/evil\n\ngo 1.22\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Read-only source file (0o444) exercising nil range, else-if ladder, closures in defer/return, &&/||.
	src := `package evil

func Run(a, b bool, n int) (out int) {
	defer func() {
		if out > 10 {
			out = 10
		}
	}()
	var nilSlice []int
	for _, v := range nilSlice {
		out += v
	}
	if a && b {
		out = 1
	} else if a || b {
		out = 2
	} else {
		out = 3
	}
	if n > 0 {
		out += n
	}
	return func() int {
		if out > 0 {
			return out
		}
		return 0
	}()
}
`
	srcPath := filepath.Join(tmpMod, "evil.go")
	if err := os.WriteFile(srcPath, []byte(src), 0o444); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(srcPath, 0o644); err != nil {
			t.Errorf("restore chmod %s: %v", srcPath, err)
		}
	})

	// Unmatched build-tag file: must still be reported raw (zero masking).
	unmatched := `//go:build ignore_this_tag

package evil

func Unreached() int {
	if true {
		return 1
	}
	return 0
}
`
	unmatchedPath := filepath.Join(tmpMod, "unmatched.go")
	if err := os.WriteFile(unmatchedPath, []byte(unmatched), 0o444); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(unmatchedPath, 0o644); err != nil {
			t.Errorf("restore chmod %s: %v", unmatchedPath, err)
		}
	})

	testSrc := `package evil

import "testing"

func TestRun(t *testing.T) {
	if got := Run(true, false, 1); got != 3 {
		t.Fatalf("got %d, want 3", got)
	}
}
`
	if err := os.WriteFile(filepath.Join(tmpMod, "evil_test.go"), []byte(testSrc), 0o644); err != nil {
		t.Fatal(err)
	}

	// Decoy files inside .git/ and vendor/ with invalid Go syntax; must be ignored.
	for _, decoyDir := range []string{".git", "vendor/pkg"} {
		d := filepath.Join(tmpMod, decoyDir)
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "decoy.go"), []byte("INVALID GO SYNTAX {{{"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	rep, code, err := Run(Config{WorkDir: tmpMod})
	if err != nil || code != 0 {
		t.Fatalf("Run() code=%d err=%v", code, err)
	}

	// Verify read-only file was not modified.
	after, err := os.ReadFile(srcPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != src {
		t.Fatalf("read-only source file was modified")
	}

	// Verify decoy files were pruned.
	for k := range rep.Files {
		if k == ".git/decoy.go" || k == "vendor/pkg/decoy.go" {
			t.Fatalf("decoy file %q was not pruned", k)
		}
	}

	// Verify unmatched build-tag file is reported raw with missing lines & branches (zero masking).
	uf, ok := rep.Files["unmatched.go"]
	if !ok {
		t.Fatalf("expected unmatched.go in raw report, got %v", rep.Files)
	}
	if len(uf.MissingLines) == 0 || len(uf.MissingBranches) == 0 {
		t.Fatalf("expected raw missing lines & branches for unmatched.go, got %+v", uf)
	}
}
