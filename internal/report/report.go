package report

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

const (
	// ProducerName is the canonical producer identifier for pare-go-cover.
	ProducerName = "pare-go-cover"
	// Version is the current producer version.
	Version = "0.1.0"
)

// Meta holds producer and environment metadata matching pare-coverage.schema.json.
type Meta struct {
	Producer  string `json:"producer"`
	Version   string `json:"version"`
	GoVersion string `json:"go_version"`
	GOOS      string `json:"goos"`
	GOARCH    string `json:"goarch"`
}

// FileCoverage holds raw executed and missing lines and branches for a single file.
type FileCoverage struct {
	ExecutedLines    []int    `json:"executed_lines"`
	MissingLines     []int    `json:"missing_lines"`
	ExecutedBranches [][2]int `json:"executed_branches"`
	MissingBranches  [][2]int `json:"missing_branches"`
}

// Report is the top-level pare coverage artifact matching pare-coverage.schema.json.
type Report struct {
	Meta  Meta                    `json:"meta"`
	Files map[string]FileCoverage `json:"files"`
}

// NewMeta returns Meta populated with the current Go runtime environment.
func NewMeta() Meta {
	return Meta{
		Producer:  ProducerName,
		Version:   Version,
		GoVersion: runtime.Version(),
		GOOS:      runtime.GOOS,
		GOARCH:    runtime.GOARCH,
	}
}

// NormalizePath converts filePath to a deterministic POSIX relative path
// relative to root (if root is non-empty).
func NormalizePath(root, filePath string) string {
	p := filePath
	if root != "" {
		if rel, err := filepath.Rel(root, filePath); err == nil {
			p = rel
		}
	}
	p = filepath.ToSlash(filepath.Clean(p))
	p = strings.TrimPrefix(p, "./")
	return p
}

// Normalize sorts and deduplicates all line and branch slices, removes any
// executed items from missing slices, and guarantees non-nil empty slices.
func Normalize(r *Report) {
	if r.Files == nil {
		r.Files = make(map[string]FileCoverage)
	}
	for k, fc := range r.Files {
		fc.ExecutedLines = dedupSortInts(fc.ExecutedLines)
		fc.MissingLines = subtractInts(dedupSortInts(fc.MissingLines), fc.ExecutedLines)
		fc.ExecutedBranches = dedupSortBranches(fc.ExecutedBranches)
		fc.MissingBranches = subtractBranches(dedupSortBranches(fc.MissingBranches), fc.ExecutedBranches)
		r.Files[k] = fc
	}
}

var jsonMarshalIndent = json.MarshalIndent

// MarshalJSON normalizes r and returns deterministic, indented JSON with a trailing newline.
func MarshalJSON(r Report) ([]byte, error) {
	Normalize(&r)
	data, err := jsonMarshalIndent(r, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

// WriteFile writes the normalized JSON report to path, creating parent directories if needed.
func WriteFile(path string, r Report) error {
	data, err := MarshalJSON(r)
	if err != nil {
		return err
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	return os.WriteFile(path, data, 0o644)
}

func dedupSortInts(in []int) []int {
	if len(in) == 0 {
		return []int{}
	}
	cp := make([]int, len(in))
	copy(cp, in)
	sort.Ints(cp)
	out := make([]int, 0, len(cp))
	for _, v := range cp {
		if v < 1 {
			continue
		}
		if len(out) == 0 || out[len(out)-1] != v {
			out = append(out, v)
		}
	}
	return out
}

func subtractInts(all, executed []int) []int {
	if len(all) == 0 {
		return []int{}
	}
	execSet := make(map[int]struct{}, len(executed))
	for _, v := range executed {
		execSet[v] = struct{}{}
	}
	out := make([]int, 0, len(all))
	for _, v := range all {
		if _, ok := execSet[v]; !ok {
			out = append(out, v)
		}
	}
	return out
}

func dedupSortBranches(in [][2]int) [][2]int {
	if len(in) == 0 {
		return [][2]int{}
	}
	cp := make([][2]int, len(in))
	copy(cp, in)
	sort.Slice(cp, func(i, j int) bool {
		if cp[i][0] != cp[j][0] {
			return cp[i][0] < cp[j][0]
		}
		return cp[i][1] < cp[j][1]
	})
	out := make([][2]int, 0, len(cp))
	for _, b := range cp {
		if len(out) == 0 || out[len(out)-1] != b {
			out = append(out, b)
		}
	}
	return out
}

func subtractBranches(all, executed [][2]int) [][2]int {
	if len(all) == 0 {
		return [][2]int{}
	}
	execSet := make(map[[2]int]struct{}, len(executed))
	for _, b := range executed {
		execSet[b] = struct{}{}
	}
	out := make([][2]int, 0, len(all))
	for _, b := range all {
		if _, ok := execSet[b]; !ok {
			out = append(out, b)
		}
	}
	return out
}
