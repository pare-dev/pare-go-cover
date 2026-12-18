package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/pare-dev/pare-go-cover/internal/report"
)

func TestMainEntrypoint(t *testing.T) {
	origArgs := os.Args
	origExit := exitFunc
	defer func() {
		os.Args = origArgs
		exitFunc = origExit
	}()

	var gotCode int
	exitFunc = func(code int) { gotCode = code }
	os.Args = []string{"pare-go-cover", "-unknown-flag"}

	main()
	if gotCode != 2 {
		t.Fatalf("main() exit code = %d, want 2", gotCode)
	}
}

func TestCLIExitCodes(t *testing.T) {
	t.Run("exit 2 on invalid flag", func(t *testing.T) {
		var out, errBuf bytes.Buffer
		code := run([]string{"-unknown-flag"}, &out, &errBuf)
		if code != 2 {
			t.Fatalf("code = %d, want 2", code)
		}
	})

	t.Run("exit 2 on empty -o flag", func(t *testing.T) {
		var out, errBuf bytes.Buffer
		code := run([]string{"-o", ""}, &out, &errBuf)
		if code != 2 {
			t.Fatalf("code = %d, want 2", code)
		}
	})

	t.Run("exit 2 on missing coverprofile", func(t *testing.T) {
		var out, errBuf bytes.Buffer
		code := run([]string{"-coverprofile", "/nonexistent/profile.out"}, &out, &errBuf)
		if code != 2 {
			t.Fatalf("code = %d, want 2", code)
		}
	})

	t.Run("exit 2 on unwritable output path", func(t *testing.T) {
		tmpDir := t.TempDir()
		profPath := filepath.Join(tmpDir, "cover.out")
		if err := os.WriteFile(profPath, []byte("mode: set\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		// Writing to a directory path fails os.WriteFile.
		var out, errBuf bytes.Buffer
		code := run([]string{"-C", tmpDir, "-coverprofile", profPath, "-o", tmpDir}, &out, &errBuf)
		if code != 2 {
			t.Fatalf("code = %d, want 2", code)
		}
	})

	t.Run("exit 0 on passing tests and artifact written", func(t *testing.T) {
		tmpMod := t.TempDir()
		if err := os.WriteFile(filepath.Join(tmpMod, "go.mod"), []byte("module example.com/ok\n\ngo 1.22\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmpMod, "ok.go"), []byte("package ok\n\nfunc Add(a, b int) int { return a + b }\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmpMod, "ok_test.go"), []byte("package ok\n\nimport \"testing\"\n\nfunc TestAdd(t *testing.T) { if Add(1, 2) != 3 { t.Fail() } }\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		outFile := filepath.Join(tmpMod, "coverage.json")
		var out, errBuf bytes.Buffer
		code := run([]string{"-C", tmpMod, "-o", outFile, "-tags", "custom", "./..."}, &out, &errBuf)
		if code != 0 {
			t.Fatalf("code = %d, want 0; stderr=%s", code, errBuf.String())
		}
		if !bytes.Contains(out.Bytes(), []byte("[PASS]")) {
			t.Fatalf("expected summary output on stdout, got: %s", out.String())
		}
		data, err := os.ReadFile(outFile)
		if err != nil {
			t.Fatalf("read artifact: %v", err)
		}
		var rep report.Report
		if err := json.Unmarshal(data, &rep); err != nil {
			t.Fatalf("unmarshal artifact: %v", err)
		}
		if rep.Meta.Producer != report.ProducerName {
			t.Fatalf("producer = %q, want %q", rep.Meta.Producer, report.ProducerName)
		}
		if len(rep.Meta.BuildTags) != 1 || rep.Meta.BuildTags[0] != "custom" {
			t.Fatalf("BuildTags = %v, want [custom]", rep.Meta.BuildTags)
		}

		// Verify -q suppresses summary output.
		var quietOut, quietErr bytes.Buffer
		qCode := run([]string{"-C", tmpMod, "-o", outFile, "-q", "./..."}, &quietOut, &quietErr)
		if qCode != 0 {
			t.Fatalf("quiet code = %d, want 0", qCode)
		}
		if bytes.Contains(quietOut.Bytes(), []byte("Missing Lines")) {
			t.Fatalf("expected -q to suppress summary table, got: %s", quietOut.String())
		}
	})

	t.Run("exit 1 on failing instrumented go test", func(t *testing.T) {
		tmpMod := t.TempDir()
		if err := os.WriteFile(filepath.Join(tmpMod, "go.mod"), []byte("module example.com/fail\n\ngo 1.22\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmpMod, "fail.go"), []byte("package fail\n\nfunc Val() int { return 1 }\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmpMod, "fail_test.go"), []byte("package fail\n\nimport \"testing\"\n\nfunc TestVal(t *testing.T) { if Val() != 2 { t.Fatal(\"boom\") } }\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		outFile := filepath.Join(tmpMod, "coverage.json")
		var out, errBuf bytes.Buffer
		code := run([]string{"-C", tmpMod, "-o", outFile, "./..."}, &out, &errBuf)
		if code != 1 {
			t.Fatalf("code = %d, want 1; stderr=%s", code, errBuf.String())
		}
	})
}
