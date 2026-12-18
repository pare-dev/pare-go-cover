package runner

import (
	"bytes"
	"errors"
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
	// Create ignored directories to verify discoverGoFiles skips them.
	for _, skip := range []string{".hidden", "vendor", "testdata"} {
		dir := filepath.Join(tmpMod, skip)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "ignored.go"), []byte("package ignored\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	var outBuf, errBuf bytes.Buffer
	rep, code, err := Run(Config{
		WorkDir: tmpMod,
		Stdout:  &outBuf,
		Stderr:  &errBuf,
	})
	if err != nil || code != 0 {
		t.Fatalf("Run() code=%d err=%v stderr=%s", code, err, errBuf.String())
	}

	// Verify non-destructiveness: demo.go is byte-for-byte unchanged and no extra files exist.
	afterSrc, err := os.ReadFile(demoPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(afterSrc) != demoSrc {
		t.Fatalf("working tree file was modified by overlay runner")
	}
	if _, ok := rep.Files["vendor/ignored.go"]; ok {
		t.Fatalf("vendor/ignored.go should have been skipped")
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

func TestOverlaySymlinkedWorkDir(t *testing.T) {
	realDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(realDir, "go.mod"), []byte("module example.com/sym\n\ngo 1.22\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(realDir, "sym.go"), []byte("package sym\n\nfunc Check(ok bool) int {\n\tif ok {\n\t\treturn 1\n\t}\n\treturn 0\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(realDir, "sym_test.go"), []byte("package sym\n\nimport \"testing\"\n\nfunc TestCheck(t *testing.T) { if Check(true) != 1 { t.Fail() } }\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	linkParent := t.TempDir()
	linkDir := filepath.Join(linkParent, "mod-link")
	if err := os.Symlink(realDir, linkDir); err != nil {
		t.Skipf("symlinks not supported in this environment: %v", err)
	}

	rep, code, err := Run(Config{WorkDir: linkDir, Tags: "beta,alpha"})
	if err != nil || code != 0 {
		t.Fatalf("Run(symlink) code=%d err=%v", code, err)
	}
	if len(rep.Meta.BuildTags) != 2 || rep.Meta.BuildTags[0] != "alpha" || rep.Meta.BuildTags[1] != "beta" {
		t.Fatalf("BuildTags = %v, want [alpha beta]", rep.Meta.BuildTags)
	}
	if got := parseBuildTags("beta,alpha alpha\tbeta"); len(got) != 2 || got[0] != "alpha" || got[1] != "beta" {
		t.Fatalf("parseBuildTags() = %v, want [alpha beta]", got)
	}
	fc, ok := rep.Files["sym.go"]
	if !ok {
		t.Fatalf("expected sym.go in report, got %v", rep.Files)
	}
	if len(fc.ExecutedLines) == 0 || len(fc.ExecutedBranches) == 0 {
		t.Fatalf("expected executed lines and branches through symlinked workdir, got %+v", fc)
	}
}

func TestParseCoverProfileAndErrors(t *testing.T) {
	tmpDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(tmpDir, "go.mod"), []byte("module example.com/cp\n\ngo 1.22\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	profile := `mode: set

example.com/cp/pkg/a.go:10.1,12.2 2 1
example.com/cp/pkg/a.go:13.1,15.2 2 0
other/b.go:1.1,2.2 1 1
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
	if _, ok := rep.Files["other/b.go"]; !ok {
		t.Fatalf("expected other/b.go in report, got %v", rep.Files)
	}
	if got := normalizeCoverFile("example.com/cp", tmpDir, filepath.Join(tmpDir, "abs", "c.go")); got != "abs/c.go" {
		t.Fatalf("normalizeCoverFile(abs) = %q, want %q", got, "abs/c.go")
	}

	// readModulePath without go.mod and without module line.
	noModDir := t.TempDir()
	if got := readModulePath(noModDir); got != "" {
		t.Fatalf("readModulePath(no go.mod) = %q, want empty", got)
	}
	if err := os.WriteFile(filepath.Join(noModDir, "go.mod"), []byte("go 1.22\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := readModulePath(noModDir); got != "" {
		t.Fatalf("readModulePath(no module line) = %q, want empty", got)
	}

	// Malformed coverprofile lines.
	badLines := []string{
		"only_two fields",
		"nocolon 1 1",
		"file.go:1.1 1 1",
		"file.go:1,2.2 1 1",
		"file.go:x.1,2.2 1 1",
		"file.go:1.1,y.2 1 1",
		"file.go:1.1,2.2 1 notint",
	}
	for _, bl := range badLines {
		badPath := filepath.Join(tmpDir, "bad.out")
		if err := os.WriteFile(badPath, []byte("mode: set\n"+bl+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := ParseCoverProfile(tmpDir, badPath); err == nil {
			t.Fatalf("expected error for malformed coverprofile line %q", bl)
		}
	}

	// Missing coverprofile file error.
	if _, code, err := Run(Config{WorkDir: tmpDir, CoverProfile: filepath.Join(tmpDir, "missing.out")}); code != 2 || err == nil {
		t.Fatalf("expected code 2 for missing coverprofile")
	}

	// Scanner error: reading a directory as a coverprofile.
	if _, err := ParseCoverProfile(tmpDir, tmpDir); err == nil {
		t.Fatalf("expected scanner error when coverprofile path is a directory")
	}
}

func TestReadTraceFileEdgeCases(t *testing.T) {
	tmpDir := t.TempDir()

	// Missing trace file returns empty map, nil error.
	hits, err := readTraceFile(filepath.Join(tmpDir, "missing.log"))
	if err != nil || len(hits) != 0 {
		t.Fatalf("readTraceFile(missing) = (%v, %v)", hits, err)
	}

	// Blank lines and invalid numbers are skipped.
	tracePath := filepath.Join(tmpDir, "trace.log")
	if err := os.WriteFile(tracePath, []byte("\n42\nnotanumber\n7\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	hits, err = readTraceFile(tracePath)
	if err != nil || !hits[42] || !hits[7] || len(hits) != 2 {
		t.Fatalf("readTraceFile() = (%v, %v)", hits, err)
	}

	// Open error (permission or directory scanner error).
	if _, err := readTraceFile(tmpDir); err == nil {
		t.Fatalf("expected error reading directory as trace file")
	}
	// Non-IsNotExist open error: path with NUL byte.
	if _, err := readTraceFile("bad\x00path"); err == nil {
		t.Fatalf("expected error for invalid trace path")
	}
}

func TestRunErrorPaths(t *testing.T) {
	// Default WorkDir (empty) with coverprofile.
	tmpDir := t.TempDir()
	profPath := filepath.Join(tmpDir, "c.out")
	if err := os.WriteFile(profPath, []byte("mode: set\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, code, err := Run(Config{CoverProfile: profPath}); err != nil || code != 0 {
		t.Fatalf("Run(empty WorkDir) code=%d err=%v", code, err)
	}

	// osGetwd error.
	origGetwd := osGetwd
	osGetwd = func() (string, error) { return "", errors.New("getwd boom") }
	if _, code, err := Run(Config{}); code != 2 || err == nil {
		t.Fatalf("expected code 2 on osGetwd error, got %d %v", code, err)
	}
	osGetwd = origGetwd

	// filepathAbs error.
	origAbs := filepathAbs
	filepathAbs = func(string) (string, error) { return "", errors.New("abs boom") }
	if _, code, err := Run(Config{WorkDir: tmpDir}); code != 2 || err == nil {
		t.Fatalf("expected code 2 on filepathAbs error, got %d %v", code, err)
	}
	filepathAbs = origAbs

	// discoverGoFiles error (nonexistent dir).
	if _, code, err := Run(Config{WorkDir: filepath.Join(tmpDir, "does-not-exist")}); code != 2 || err == nil {
		t.Fatalf("expected code 2 on nonexistent WorkDir, got %d %v", code, err)
	}

	// Setup a valid minimal module for remaining hook tests.
	modDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(modDir, "go.mod"), []byte("module example.com/m\n\ngo 1.22\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	goFile := filepath.Join(modDir, "m.go")
	if err := os.WriteFile(goFile, []byte("package m\n\nfunc F() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// osMkdirTemp error.
	origMkdirTemp := osMkdirTemp
	osMkdirTemp = func(string, string) (string, error) { return "", errors.New("mkdirtemp boom") }
	if _, code, err := Run(Config{WorkDir: modDir}); code != 2 || err == nil {
		t.Fatalf("expected code 2 on osMkdirTemp error")
	}
	osMkdirTemp = origMkdirTemp

	// osReadFile error.
	origReadFile := osReadFile
	osReadFile = func(string) ([]byte, error) { return nil, errors.New("read boom") }
	if _, code, err := Run(Config{WorkDir: modDir}); code != 2 || err == nil {
		t.Fatalf("expected code 2 on osReadFile error")
	}
	osReadFile = origReadFile

	// PackageName error (invalid package clause).
	badPkgDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(badPkgDir, "bad.go"), []byte("not a package"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, code, err := Run(Config{WorkDir: badPkgDir}); code != 2 || err == nil {
		t.Fatalf("expected code 2 on PackageName error")
	}

	// InstrumentFile error (valid package clause, invalid body).
	badBodyDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(badBodyDir, "bad.go"), []byte("package bad\nfunc ("), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, code, err := Run(Config{WorkDir: badBodyDir}); code != 2 || err == nil {
		t.Fatalf("expected code 2 on InstrumentFile error")
	}

	// osMkdirAll error on 1st call (src) and 2nd call (rt).
	for failOn := 1; failOn <= 2; failOn++ {
		calls := 0
		origMkdirAll := osMkdirAll
		osMkdirAll = func(p string, perm os.FileMode) error {
			calls++
			if calls == failOn {
				return errors.New("mkdirall boom")
			}
			return origMkdirAll(p, perm)
		}
		if _, code, err := Run(Config{WorkDir: modDir}); code != 2 || err == nil {
			t.Fatalf("expected code 2 on osMkdirAll failOn=%d", failOn)
		}
		osMkdirAll = origMkdirAll
	}

	// osWriteFile error on 1st (src), 2nd (rt), and 3rd (overlay.json) calls.
	for failOn := 1; failOn <= 3; failOn++ {
		calls := 0
		origWriteFile := osWriteFile
		osWriteFile = func(p string, b []byte, perm os.FileMode) error {
			calls++
			if calls == failOn {
				return errors.New("writefile boom")
			}
			return origWriteFile(p, b, perm)
		}
		if _, code, err := Run(Config{WorkDir: modDir}); code != 2 || err == nil {
			t.Fatalf("expected code 2 on osWriteFile failOn=%d", failOn)
		}
		osWriteFile = origWriteFile
	}

	// jsonMarshal error.
	origMarshal := jsonMarshal
	jsonMarshal = func(any, string, string) ([]byte, error) { return nil, errors.New("marshal boom") }
	if _, code, err := Run(Config{WorkDir: modDir}); code != 2 || err == nil {
		t.Fatalf("expected code 2 on jsonMarshal error")
	}
	jsonMarshal = origMarshal

	// Failing go test returns exit code 1.
	failDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(failDir, "go.mod"), []byte("module example.com/f\n\ngo 1.22\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(failDir, "f.go"), []byte("package f\n\nfunc F() int { return 1 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(failDir, "f_test.go"), []byte("package f\n\nimport \"testing\"\n\nfunc TestF(t *testing.T) { if F() != 2 { t.Fatal(\"fail\") } }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, code, err := Run(Config{WorkDir: failDir}); code != 1 || err == nil {
		t.Fatalf("expected code 1 on failing go test, got %d %v", code, err)
	}

	// readTraceFile error inside Run: pre-create trace.log as a directory inside tmpDir.
	origMkdirTemp2 := osMkdirTemp
	osMkdirTemp = func(dir, pattern string) (string, error) {
		d, err := origMkdirTemp2(dir, pattern)
		if err == nil {
			if mkErr := os.MkdirAll(filepath.Join(d, "trace.log"), 0o755); mkErr != nil {
				t.Errorf("mkdir trace.log: %v", mkErr)
			}
		}
		return d, err
	}
	if _, code, err := Run(Config{WorkDir: modDir}); code != 2 || err == nil {
		t.Fatalf("expected code 2 on readTraceFile error inside Run")
	}
	osMkdirTemp = origMkdirTemp2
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
