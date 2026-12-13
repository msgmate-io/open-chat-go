// Command coderefficiencycheck gates msgmate coder token efficiency (ci#1357).
//
// It reads a coder efficiency report written by the sandbox matrix (ci#1364)
// and exits non-zero when any tracked metric misses its target, so a
// prompt-prefix instability (ci#1359) that silently drops the provider cache
// hit ratio below the floor fails the run instead of only showing up in a log.
//
// Usage:
//
//	coderefficiencycheck -report path/to/coder-efficiency.json
//
// Exit codes: 0 all targets met, 1 a metric regressed, 2 the report could not be
// read or parsed.
package main

import (
	"flag"
	"fmt"
	"io"
	"os"

	"backend/coderperf"
)

// Exit codes of the gate.
const (
	exitOK        = 0
	exitRegressed = 1
	exitUsage     = 2
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run executes the gate and returns its exit code. It is separated from main so
// the pass/fail behaviour is testable without spawning a process.
func run(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("coderefficiencycheck", flag.ContinueOnError)
	flags.SetOutput(stderr)
	reportPath := flags.String("report", "", "path to a coder efficiency report (JSON)")
	strict := flags.Bool("strict", false, "fail when the report contains no comparable metric at all")
	if err := flags.Parse(args); err != nil {
		return exitUsage
	}
	if *reportPath == "" {
		fmt.Fprintln(stderr, "coderefficiencycheck: -report is required")
		flags.Usage()
		return exitUsage
	}

	report, err := coderperf.LoadReport(*reportPath)
	if err != nil {
		fmt.Fprintf(stderr, "coderefficiencycheck: %v\n", err)
		return exitUsage
	}

	chat := report.Chat()
	fmt.Fprintf(stdout, "coder efficiency report %s\n", *reportPath)
	fmt.Fprintf(stdout, "  turns=%d tasks=%d prompt_tokens=%d cached_tokens=%d cache_hit_ratio=%.4f total_tokens=%d\n",
		chat.Turns, report.CompletedTasks, chat.PromptTokens, chat.CachedTokens,
		chat.CacheHitRatio(), chat.TotalTokens())

	verdicts := report.Evaluate()
	if len(verdicts) == 0 {
		fmt.Fprintln(stdout, "  no comparable metric: the report carries no baseline/target pair")
		if *strict {
			fmt.Fprintln(stderr, "coderefficiencycheck: -strict and no comparable metric")
			return exitRegressed
		}
		return exitOK
	}

	for _, verdict := range verdicts {
		fmt.Fprintf(stdout, "  %s\n", verdict)
	}

	if failed, bad := coderperf.Failed(verdicts); failed {
		fmt.Fprintf(stderr, "coderefficiencycheck: %d metric(s) regressed\n", len(bad))
		for _, verdict := range bad {
			fmt.Fprintf(stderr, "  %s\n", verdict)
		}
		return exitRegressed
	}
	fmt.Fprintln(stdout, "  all token-efficiency targets met")
	return exitOK
}
