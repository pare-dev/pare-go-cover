package main

import (
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/pare-dev/pare-go-cover/internal/report"
	"github.com/pare-dev/pare-go-cover/internal/runner"
)

var exitFunc = os.Exit

func main() {
	exitFunc(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("pare-go-cover", flag.ContinueOnError)
	fs.SetOutput(stderr)

	outPath := fs.String("o", "coverage.json", "output path for pare coverage JSON artifact")
	coverProfile := fs.String("coverprofile", "", "optional Go coverprofile input path")
	workDir := fs.String("C", "", "working directory (defaults to current directory)")
	tags := fs.String("tags", "", "comma- or space-separated Go build tags")
	var quiet bool
	fs.BoolVar(&quiet, "q", false, "suppress terminal coverage summary")
	fs.BoolVar(&quiet, "quiet", false, "suppress terminal coverage summary")

	fs.Usage = func() {
		fmt.Fprintf(stderr, "Usage: pare-go-cover [-o coverage.json] [-coverprofile path] [-tags tags] [-q] [packages...]\n")
		fs.PrintDefaults()
	}

	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *outPath == "" {
		fmt.Fprintln(stderr, "error: -o output path must not be empty")
		return 2
	}

	targets := fs.Args()
	if len(targets) == 0 {
		targets = []string{"./..."}
	}

	rep, code, err := runner.Run(runner.Config{
		WorkDir:      *workDir,
		Targets:      targets,
		CoverProfile: *coverProfile,
		Tags:         *tags,
		Stdout:       stdout,
		Stderr:       stderr,
	})
	if code == 2 {
		fmt.Fprintf(stderr, "pare-go-cover: %v\n", err)
		return 2
	}

	if writeErr := report.WriteFile(*outPath, rep); writeErr != nil {
		fmt.Fprintf(stderr, "pare-go-cover: write %s: %v\n", *outPath, writeErr)
		return 2
	}
	if !quiet {
		fmt.Fprint(stdout, report.FormatSummary(rep))
	}

	if code != 0 {
		return code
	}
	return 0
}
