// Command perfcheck evaluates the hot chat-path p95 budgets (ci#1274).
//
// It reads a latency snapshot produced by the nightly perf run - either the
// `/metrics` body ("route_latency": [...]) or a bare array of RouteLatency -
// prints a markdown/JSON verdict and, with --fail-on-breach, exits non-zero when
// any budget is violated. No credentials, no cluster access: the workflow feeds
// the snapshot in, so the gate logic is testable offline.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"backend/obs"
)

func main() {
	input := flag.String("input", "", "path to the latency snapshot JSON (required; \"-\" for stdin)")
	failOnBreach := flag.Bool("fail-on-breach", false, "exit 1 when a p95 budget is breached")
	jsonOut := flag.String("json-out", "", "also write the machine-readable report to this path")
	simulate := flag.String("simulate-slowdown", "", "gate self-check only: multiply one route's p95, e.g. 'GET /chats/action-tasks=2'")
	flag.Parse()

	if *input == "" {
		fmt.Fprintln(os.Stderr, "perfcheck: --input is required")
		os.Exit(2)
	}

	reader := os.Stdin
	if *input != "-" {
		f, err := os.Open(*input)
		if err != nil {
			fmt.Fprintf(os.Stderr, "perfcheck: %v\n", err)
			os.Exit(2)
		}
		defer f.Close()
		reader = f
	}

	routes, err := obs.DecodeSnapshot(reader)
	if err != nil {
		fmt.Fprintf(os.Stderr, "perfcheck: %v\n", err)
		os.Exit(2)
	}
	if *simulate != "" {
		// Used by the workflow's gate self-check to prove a deliberate 2x
		// slowdown of a route fails the gate before merge.
		route, factor, err := splitSlowdown(*simulate)
		if err != nil {
			fmt.Fprintf(os.Stderr, "perfcheck: %v\n", err)
			os.Exit(2)
		}
		routes = applySlowdown(routes, route, factor)
	}

	report := obs.EvaluateBudgets(routes, obs.DefaultBudgets())
	fmt.Println(obs.FormatReport(report))
	if *jsonOut != "" {
		encoded, err := json.MarshalIndent(report, "", "  ")
		if err != nil {
			fmt.Fprintf(os.Stderr, "perfcheck: %v\n", err)
			os.Exit(2)
		}
		if err := os.WriteFile(*jsonOut, append(encoded, '\n'), 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "perfcheck: %v\n", err)
			os.Exit(2)
		}
	}
	if !report.Passed && *failOnBreach {
		os.Exit(1)
	}
}

func splitSlowdown(spec string) (string, float64, error) {
	for i := len(spec) - 1; i >= 0; i-- {
		if spec[i] != '=' {
			continue
		}
		var factor float64
		if _, err := fmt.Sscanf(spec[i+1:], "%g", &factor); err != nil || factor <= 0 {
			return "", 0, fmt.Errorf("invalid slowdown factor in %q", spec)
		}
		route := spec[:i]
		if route == "" {
			return "", 0, fmt.Errorf("invalid slowdown spec %q: route is empty", spec)
		}
		return route, factor, nil
	}
	return "", 0, fmt.Errorf("invalid slowdown spec %q: want '<route>=<factor>'", spec)
}

func applySlowdown(routes []obs.RouteLatency, route string, factor float64) []obs.RouteLatency {
	out := make([]obs.RouteLatency, len(routes))
	copy(out, routes)
	for i := range out {
		if out[i].Route != route {
			continue
		}
		out[i].P50Ms *= factor
		out[i].P95Ms *= factor
		out[i].P99Ms *= factor
		out[i].MaxMs *= factor
	}
	return out
}
