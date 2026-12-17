// Command tokenwastecheck renders the coder token/tool-call waste baseline
// (ci#1669) from a baseline document.
//
// Usage:
//
//	tokenwastecheck -in baseline.json [-out report.md] [-fail-on-alert]
//
// The baseline document is the flat JSON produced by the extraction query
// documented in docs/token-waste-budget.md: one row per coding interaction with
// its token envelope, tool-call counters and duration. The command is
// read-only, prints a markdown report and never touches the network, so it can
// run in CI or as a scheduled summary job.
package main

import (
	"flag"
	"fmt"
	"os"

	"backend/tokenwaste"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "tokenwastecheck: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	in := flag.String("in", "-", "baseline document path (- for stdin)")
	out := flag.String("out", "-", "markdown report path (- for stdout)")
	failOnAlert := flag.Bool("fail-on-alert", false, "exit non-zero when a budget alert fires")
	flag.Parse()

	reader := os.Stdin
	if *in != "-" {
		f, err := os.Open(*in)
		if err != nil {
			return fmt.Errorf("open baseline document: %w", err)
		}
		defer f.Close()
		reader = f
	}

	doc, err := tokenwaste.DecodeDocument(reader)
	if err != nil {
		return err
	}
	report := doc.Report()
	markdown := report.Markdown(doc.Title())

	if *out == "-" {
		fmt.Print(markdown)
	} else {
		if err := os.WriteFile(*out, []byte(markdown), 0o644); err != nil {
			return fmt.Errorf("write report: %w", err)
		}
	}

	if *failOnAlert && len(report.Alerts) > 0 {
		return fmt.Errorf("%d budget alert(s) fired", len(report.Alerts))
	}
	return nil
}
