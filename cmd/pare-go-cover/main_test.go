package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/pare-dev/pare-go-cover/internal/report"
)

func TestCLIExitCodes(t *testing.T) {
	t.Run("exit 2 on invalid flag", func(t *testing.T) {
		var out, errBuf bytes.Buffer
		code := run([]string{"-unknown-flag"}, &out, &errBuf)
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
		code := run([]string{"-C", tmpMod, "-o", outFile}, &out, &errBuf)
		if code != 0 {
			t.Fatalf("code = %d, want 0; stderr=%s", code, errBuf.String())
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
		code := run([]string{"-C", tmpMod, "-o", outFile}, &out, &errBuf)
		if code != 1 {
			t.Fatalf("code = %d, want 1; stderr=%s", code, errBuf.String())
		}
	})
}
