package runner

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/pare-dev/pare-go-cover/internal/report"
)

// ParseCoverProfile parses a standard Go -coverprofile file into a normalized Report.
func ParseCoverProfile(workDir, profilePath string) (report.Report, error) {
	f, err := os.Open(profilePath)
	if err != nil {
		return report.Report{}, fmt.Errorf("open coverprofile %s: %w", profilePath, err)
	}
	defer f.Close()

	modPath := readModulePath(workDir)
	rep := report.Report{
		Meta:  report.NewMeta(),
		Files: make(map[string]report.FileCoverage),
	}

	scanner := bufio.NewScanner(f)
	lineNum := 0
	for scanner.Scan() {
		lineNum++
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		if lineNum == 1 && strings.HasPrefix(line, "mode:") {
			continue
		}
		fileName, startLine, endLine, count, err := parseCoverLine(line)
		if err != nil {
			return report.Report{}, fmt.Errorf("coverprofile %s:%d: %w", profilePath, lineNum, err)
		}
		rel := normalizeCoverFile(modPath, workDir, fileName)
		fc := rep.Files[rel]
		for l := startLine; l <= endLine; l++ {
			if count > 0 {
				fc.ExecutedLines = append(fc.ExecutedLines, l)
			} else {
				fc.MissingLines = append(fc.MissingLines, l)
			}
		}
		rep.Files[rel] = fc
	}
	if err := scanner.Err(); err != nil {
		return report.Report{}, fmt.Errorf("read coverprofile %s: %w", profilePath, err)
	}
	report.Normalize(&rep)
	return rep, nil
}

func parseCoverLine(line string) (string, int, int, int, error) {
	fields := strings.Fields(line)
	if len(fields) != 3 {
		return "", 0, 0, 0, fmt.Errorf("expected 3 fields, got %d", len(fields))
	}
	colonIdx := strings.LastIndex(fields[0], ":")
	if colonIdx < 0 {
		return "", 0, 0, 0, fmt.Errorf("missing ':' in %q", fields[0])
	}
	fileName := fields[0][:colonIdx]
	span := fields[0][colonIdx+1:]
	parts := strings.Split(span, ",")
	if len(parts) != 2 {
		return "", 0, 0, 0, fmt.Errorf("invalid span %q", span)
	}
	startLine, err := parseLineCol(parts[0])
	if err != nil {
		return "", 0, 0, 0, err
	}
	endLine, err := parseLineCol(parts[1])
	if err != nil {
		return "", 0, 0, 0, err
	}
	count, err := strconv.Atoi(fields[2])
	if err != nil {
		return "", 0, 0, 0, fmt.Errorf("invalid count %q: %w", fields[2], err)
	}
	return fileName, startLine, endLine, count, nil
}

func parseLineCol(s string) (int, error) {
	dot := strings.Index(s, ".")
	if dot < 0 {
		return 0, fmt.Errorf("missing '.' in %q", s)
	}
	v, err := strconv.Atoi(s[:dot])
	if err != nil {
		return 0, fmt.Errorf("invalid line %q: %w", s[:dot], err)
	}
	return v, nil
}

func readModulePath(workDir string) string {
	data, err := os.ReadFile(filepath.Join(workDir, "go.mod"))
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "module ") {
			return strings.TrimSpace(strings.TrimPrefix(line, "module "))
		}
	}
	return ""
}

func normalizeCoverFile(modPath, workDir, fileName string) string {
	p := filepath.ToSlash(fileName)
	if modPath != "" && strings.HasPrefix(p, modPath+"/") {
		p = strings.TrimPrefix(p, modPath+"/")
		return report.NormalizePath("", p)
	}
	return report.NormalizePath(workDir, fileName)
}
