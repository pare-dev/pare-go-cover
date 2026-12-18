package report

import (
	"encoding/json"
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

	// Verify map keys are sorted: "a/file.go" appears before "z/file.go".
	s := string(b1)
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
