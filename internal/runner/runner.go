package runner

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/pare-dev/pare-go-cover/internal/instrument"
	"github.com/pare-dev/pare-go-cover/internal/report"
)

// Config configures a coverage run.
type Config struct {
	WorkDir      string
	Targets      []string
	CoverProfile string
	Tags         string
	Stdout       io.Writer
	Stderr       io.Writer
}

type overlayConfig struct {
	Replace map[string]string `json:"Replace"`
}

var (
	osGetwd     = os.Getwd
	filepathAbs = filepath.Abs
	osMkdirTemp = os.MkdirTemp
	osMkdirAll  = os.MkdirAll
	osReadFile  = os.ReadFile
	osWriteFile = os.WriteFile
	jsonMarshal = json.MarshalIndent
)

// Run executes coverage collection and returns the normalized Report,
// a CLI exit code (0 = success, 1 = go test failed, 2 = usage/parse/setup error),
// and any error encountered.
func Run(cfg Config) (report.Report, int, error) {
	workDir := cfg.WorkDir
	if workDir == "" {
		wd, err := osGetwd()
		if err != nil {
			return report.Report{}, 2, fmt.Errorf("getwd: %w", err)
		}
		workDir = wd
	}
	absWorkDir, err := filepathAbs(workDir)
	if err != nil {
		return report.Report{}, 2, fmt.Errorf("abs workdir: %w", err)
	}
	absWorkDir = resolvePath(absWorkDir)

	if cfg.CoverProfile != "" {
		rep, err := ParseCoverProfile(absWorkDir, cfg.CoverProfile)
		if err != nil {
			return report.Report{}, 2, err
		}
		rep.Meta.BuildTags = parseBuildTags(cfg.Tags)
		return rep, 0, nil
	}

	files, err := discoverGoFiles(absWorkDir)
	if err != nil {
		return report.Report{}, 2, fmt.Errorf("discover go files: %w", err)
	}

	tmpDir, err := osMkdirTemp("", "pare-go-cover-*")
	if err != nil {
		return report.Report{}, 2, fmt.Errorf("create temp dir: %w", err)
	}
	defer os.RemoveAll(tmpDir)
	tmpDir = resolvePath(tmpDir)

	overlayPath, trackedFiles, reg, err := prepareOverlay(absWorkDir, tmpDir, files)
	if err != nil {
		return report.Report{}, 2, err
	}

	tracePath := filepath.Join(tmpDir, "trace.log")
	testErr := runGoTest(absWorkDir, overlayPath, tracePath, cfg)

	hits, err := readTraceFile(tracePath)
	if err != nil {
		return report.Report{}, 2, fmt.Errorf("read trace: %w", err)
	}

	rep := buildReport(trackedFiles, reg, hits)
	rep.Meta.BuildTags = parseBuildTags(cfg.Tags)
	if testErr != nil {
		return rep, 1, testErr
	}
	return rep, 0, nil
}

func prepareOverlay(absWorkDir, tmpDir string, files []string) (string, []string, *instrument.Registry, error) {
	reg := instrument.NewRegistry()
	overlay := overlayConfig{Replace: make(map[string]string)}
	pkgDirs := make(map[string]string)
	trackedFiles := make([]string, 0, len(files))

	for _, absPath := range files {
		relPath, pkgName, dstPath, err := instrumentToTemp(absWorkDir, tmpDir, absPath, reg)
		if err != nil {
			return "", nil, nil, err
		}
		overlay.Replace[absPath] = dstPath
		pkgDirs[filepath.Dir(absPath)] = pkgName
		trackedFiles = append(trackedFiles, relPath)
	}

	if err := writeRuntimeOverlays(absWorkDir, tmpDir, pkgDirs, reg.MaxID(), &overlay); err != nil {
		return "", nil, nil, err
	}

	overlayPath := filepath.Join(tmpDir, "overlay.json")
	overlayBytes, err := jsonMarshal(overlay, "", "  ")
	if err != nil {
		return "", nil, nil, fmt.Errorf("marshal overlay: %w", err)
	}
	if err := osWriteFile(overlayPath, overlayBytes, 0o644); err != nil {
		return "", nil, nil, fmt.Errorf("write overlay: %w", err)
	}
	return overlayPath, trackedFiles, reg, nil
}

func instrumentToTemp(absWorkDir, tmpDir, absPath string, reg *instrument.Registry) (string, string, string, error) {
	src, err := osReadFile(absPath)
	if err != nil {
		return "", "", "", fmt.Errorf("read %s: %w", absPath, err)
	}
	pkgName, err := instrument.PackageName(absPath, src)
	if err != nil {
		return "", "", "", fmt.Errorf("parse package %s: %w", absPath, err)
	}
	relPath := report.NormalizePath(absWorkDir, absPath)
	instSrc, err := instrument.InstrumentFile(reg, relPath, src)
	if err != nil {
		return "", "", "", err
	}
	dstPath := filepath.Join(tmpDir, "src", filepath.FromSlash(relPath))
	if err := osMkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
		return "", "", "", fmt.Errorf("mkdir temp src: %w", err)
	}
	if err := osWriteFile(dstPath, instSrc, 0o644); err != nil {
		return "", "", "", fmt.Errorf("write instrumented %s: %w", relPath, err)
	}
	return relPath, pkgName, dstPath, nil
}

func writeRuntimeOverlays(absWorkDir, tmpDir string, pkgDirs map[string]string, maxID uint32, overlay *overlayConfig) error {
	for dir, pkgName := range pkgDirs {
		rtSrc := instrument.RuntimeSource(pkgName, maxID)
		relDir := report.NormalizePath(absWorkDir, dir)
		rtDst := filepath.Join(tmpDir, "rt", filepath.FromSlash(relDir), "pare_cover_rt.go")
		if err := osMkdirAll(filepath.Dir(rtDst), 0o755); err != nil {
			return fmt.Errorf("mkdir temp rt: %w", err)
		}
		if err := osWriteFile(rtDst, rtSrc, 0o644); err != nil {
			return fmt.Errorf("write runtime for %s: %w", dir, err)
		}
		overlay.Replace[filepath.Join(dir, "pare_cover_rt.go")] = rtDst
	}
	return nil
}

func runGoTest(absWorkDir, overlayPath, tracePath string, cfg Config) error {
	targets := cfg.Targets
	if len(targets) == 0 {
		targets = []string{"./..."}
	}
	args := make([]string, 0, 6+len(targets))
	args = append(args, "test", "-count=1", "-overlay", overlayPath)
	if cfg.Tags != "" {
		args = append(args, "-tags", cfg.Tags)
	}
	args = append(args, targets...)

	cmd := exec.Command("go", args...)
	cmd.Dir = absWorkDir
	cmd.Env = append(os.Environ(), "PARE_GO_COVER_TRACE="+tracePath)
	if cfg.Stdout != nil {
		cmd.Stdout = cfg.Stdout
	}
	if cfg.Stderr != nil {
		cmd.Stderr = cfg.Stderr
	}
	return cmd.Run()
}

func parseBuildTags(raw string) []string {
	if raw == "" {
		return nil
	}
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ' ' || r == '\t'
	})
	sort.Strings(parts)
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if len(out) == 0 || out[len(out)-1] != p {
			out = append(out, p)
		}
	}
	return out
}

func resolvePath(p string) string {
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		return resolved
	}
	return p
}

func discoverGoFiles(root string) ([]string, error) {
	var files []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			name := d.Name()
			if path != root && (strings.HasPrefix(name, ".") || name == "vendor" || name == "testdata") {
				return filepath.SkipDir
			}
			return nil
		}
		name := d.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			return nil
		}
		files = append(files, path)
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(files)
	return files, nil
}

func readTraceFile(path string) (map[uint32]bool, error) {
	hits := make(map[uint32]bool)
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return hits, nil
		}
		return nil, err
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		v, err := strconv.ParseUint(line, 10, 32)
		if err != nil {
			continue
		}
		hits[uint32(v)] = true
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return hits, nil
}

func buildReport(trackedFiles []string, reg *instrument.Registry, hits map[uint32]bool) report.Report {
	rep := report.Report{
		Meta:  report.NewMeta(),
		Files: make(map[string]report.FileCoverage, len(trackedFiles)),
	}
	for _, f := range trackedFiles {
		rep.Files[f] = report.FileCoverage{}
	}
	for _, p := range reg.Probes {
		fc := rep.Files[p.File]
		if p.Kind == instrument.ProbeLine {
			if hits[p.ID] {
				fc.ExecutedLines = append(fc.ExecutedLines, p.Line)
			} else {
				fc.MissingLines = append(fc.MissingLines, p.Line)
			}
		} else {
			br := [2]int{p.From, p.To}
			if hits[p.ID] {
				fc.ExecutedBranches = append(fc.ExecutedBranches, br)
			} else {
				fc.MissingBranches = append(fc.MissingBranches, br)
			}
		}
		rep.Files[p.File] = fc
	}
	report.Normalize(&rep)
	return rep
}
