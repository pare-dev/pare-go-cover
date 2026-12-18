package report

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNormalizePathPOSIX(t *testing.T) {
	root := filepath.Join("/workspace", "repo")
	got := NormalizePath(root, filepath.Join(root, "internal", "foo", "bar.go"))
	if got != "internal/foo/bar.go" {
		t.Fatalf("NormalizePath() = %q, want %q", got, "internal/foo/bar.go")
	}

	gotRel := NormalizePath("", "./pkg/a.go")
	if gotRel != "pkg/a.go" {
		t.Fatalf("NormalizePath(rel) = %q, want %q", gotRel, "pkg/a.go")
	}
}

func TestNormalizeNilFilesAndInvalidLines(t *testing.T) {
	var rep Report
	Normalize(&rep)
	if rep.Files == nil {
		t.Fatalf("expected non-nil Files map")
	}

	rep.Files["a.go"] = FileCoverage{
		ExecutedLines: []int{0, -1, 3, 1, 3},
	}
	Normalize(&rep)
	got := rep.Files["a.go"].ExecutedLines
	if len(got) != 2 || got[0] != 1 || got[1] != 3 {
		t.Fatalf("ExecutedLines = %v, want [1 3]", got)
	}
}

func TestMarshalJSONDeterminismAndSchema(t *testing.T) {
	rep := Report{
		Meta: NewMeta(),
		Files: map[string]FileCoverage{
			"z/file.go": {
				ExecutedLines:    []int{10, 2, 10},
				MissingLines:     []int{10, 5, 3, 5},
				ExecutedBranches: [][2]int{{10, 12}, {2, -2}, {2, -2}},
				MissingBranches:  [][2]int{{10, 12}, {5, 6}, {5, -5}},
			},
			"a/file.go": {},
		},
	}

	b1, err := MarshalJSON(rep)
	if err != nil {
		t.Fatalf("MarshalJSON() error = %v", err)
	}
	b2, err := MarshalJSON(rep)
	if err != nil {
		t.Fatalf("MarshalJSON() second call error = %v", err)
	}
	if string(b1) != string(b2) {
		t.Fatalf("MarshalJSON() is not deterministic:\n%s\nvs\n%s", b1, b2)
	}

	// Verify dense single-line JSON (only a single trailing newline).
	s := string(b1)
	if strings.Count(s, "\n") != 1 || !strings.HasSuffix(s, "\n") {
		t.Fatalf("expected compact single-line JSON with trailing newline, got:\n%s", s)
	}
	// Verify map keys are sorted: "a/file.go" appears before "z/file.go".
	if strings.Index(s, `"a/file.go"`) > strings.Index(s, `"z/file.go"`) {
		t.Fatalf("expected sorted file keys in JSON output:\n%s", s)
	}
	// Verify empty slices marshal as [] rather than null.
	if strings.Contains(s, "null") {
		t.Fatalf("JSON output must not contain null:\n%s", s)
	}

	var decoded Report
	if err := json.Unmarshal(b1, &decoded); err != nil {
		t.Fatalf("json.Unmarshal() error = %v", err)
	}
	if decoded.Meta.Producer != ProducerName || decoded.Meta.Version == "" ||
		decoded.Meta.GoVersion == "" || decoded.Meta.GOOS == "" || decoded.Meta.GOARCH == "" {
		t.Fatalf("incomplete Meta: %+v", decoded.Meta)
	}

	z := decoded.Files["z/file.go"]
	wantExecLines := []int{2, 10}
	wantMissLines := []int{3, 5}
	if len(z.ExecutedLines) != len(wantExecLines) || z.ExecutedLines[0] != 2 || z.ExecutedLines[1] != 10 {
		t.Fatalf("ExecutedLines = %v, want %v", z.ExecutedLines, wantExecLines)
	}
	if len(z.MissingLines) != len(wantMissLines) || z.MissingLines[0] != 3 || z.MissingLines[1] != 5 {
		t.Fatalf("MissingLines = %v, want %v", z.MissingLines, wantMissLines)
	}
	if len(z.ExecutedBranches) != 2 || z.ExecutedBranches[0] != [2]int{2, -2} || z.ExecutedBranches[1] != [2]int{10, 12} {
		t.Fatalf("ExecutedBranches = %v", z.ExecutedBranches)
	}
	if len(z.MissingBranches) != 2 || z.MissingBranches[0] != [2]int{5, -5} || z.MissingBranches[1] != [2]int{5, 6} {
		t.Fatalf("MissingBranches = %v", z.MissingBranches)
	}
}

func TestMarshalJSONAndWriteFileErrors(t *testing.T) {
	tmpDir := t.TempDir()
	outPath := filepath.Join(tmpDir, "nested", "cov.json")
	if err := WriteFile(outPath, Report{Meta: NewMeta()}); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	if _, err := os.Stat(outPath); err != nil {
		t.Fatalf("expected artifact at %s: %v", outPath, err)
	}

	// WriteFile with bare filename in current directory (filepath.Dir == ".").
	t.Chdir(tmpDir)
	if err := WriteFile("bare.json", Report{Meta: NewMeta()}); err != nil {
		t.Fatalf("WriteFile(bare.json) error = %v", err)
	}

	// MkdirAll error: parent is an existing file.
	blocker := filepath.Join(tmpDir, "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := WriteFile(filepath.Join(blocker, "cov.json"), Report{Meta: NewMeta()}); err == nil {
		t.Fatalf("expected MkdirAll error when parent is a file")
	}

	// MarshalJSON error via hook.
	orig := jsonMarshal
	defer func() { jsonMarshal = orig }()
	jsonMarshal = func(any) ([]byte, error) {
		return nil, errors.New("marshal boom")
	}
	if _, err := MarshalJSON(Report{}); err == nil {
		t.Fatalf("expected MarshalJSON error")
	}
	if err := WriteFile(filepath.Join(tmpDir, "err.json"), Report{}); err == nil {
		t.Fatalf("expected WriteFile error when MarshalJSON fails")
	}
}

func TestNewMetaPlatformEnvAndFormatSummary(t *testing.T) {
	t.Setenv("GOOS", "darwin")
	t.Setenv("GOARCH", "arm64")
	m := NewMeta()
	if m.GOOS != "darwin" || m.GOARCH != "arm64" {
		t.Fatalf("NewMeta() = %+v, want darwin/arm64", m)
	}

	passOut := FormatSummary(Report{
		Meta: m,
		Files: map[string]FileCoverage{
			"a.go": {ExecutedLines: []int{1}},
		},
	})
	if !strings.Contains(passOut, "[PASS]") || !strings.Contains(passOut, "a.go") {
		t.Fatalf("expected [PASS] summary, got:\n%s", passOut)
	}

	failLinesOut := FormatSummary(Report{
		Meta: m,
		Files: map[string]FileCoverage{
			"b.go": {MissingLines: []int{2}},
		},
	})
	if !strings.Contains(failLinesOut, "[FAIL]") {
		t.Fatalf("expected [FAIL] summary for missing lines, got:\n%s", failLinesOut)
	}

	failBranchesOut := FormatSummary(Report{
		Meta: m,
		Files: map[string]FileCoverage{
			"c.go": {MissingBranches: [][2]int{{3, -3}}},
		},
	})
	if !strings.Contains(failBranchesOut, "[FAIL]") {
		t.Fatalf("expected [FAIL] summary for missing branches, got:\n%s", failBranchesOut)
	}
}
