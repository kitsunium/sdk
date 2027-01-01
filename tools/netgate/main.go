// Package main — netgate, the network plan's merge gates (plan P8, R7).
//
// The bench of the net-kernel-gate workflow runs engine A against engine B on
// one load, ten times each, interleaved, on one GitHub-hosted runner, and
// writes `go test -bench` output. netgate reads it, judges every gate of its
// table (gates.go) on the bound of benchstat's confidence interval, and writes
// a report tied to the commit measured. An active gate that fails or finds too
// few samples fails the run; an inactive gate is reported with what it found,
// so its harness is seen working before its step turns it on.
//
// Usage:
//
//	netgate -in bench.txt -sha <commit> [-again bench-2.txt]... [-out report.json] [-only step,step]
//	netgate -list
//
// -only judges the named steps alone: a lane that measures some loads only —
// the macOS runner's L1 on kqueue — is judged on its own rows, the others'
// being absent there by design, not missing.
//
// -again gives the samples of a further attempt, in order: the loads whose
// calibration alone failed, measured again. Each attempt is judged on its own
// samples (attempts.go), and the report shows them all.
//
// Exit 0 when every active gate passes, 1 when a step's does not, 2 on bad
// usage or an unreadable input, 3 when the calibration rows alone fail: the
// runner is too noisy, and the report's noisy_loads may be measured again.
// `go run` turns every status but 0 into 1, so what reads 3 builds the binary.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
)

const (
	// exitGateFailed is the status when an active gate did not pass.
	exitGateFailed int = 1
	// exitUsage is the status on bad usage or an unreadable input.
	exitUsage int = 2
	// exitNoisy is the status when the calibration rows alone failed.
	exitNoisy int = 3
	// reportMode is the report's file mode: world-readable, like any
	// artefact.
	reportMode os.FileMode = 0o644
)

var (
	// errNoSHA reports a run given no commit to tie its report to.
	errNoSHA = errors.New("-sha is required: a report names the commit it measured")
	// errNoInput reports a run given no bench output.
	errNoInput = errors.New("-in is required")
	// errUnknownStep reports an -only naming no step of the table.
	errUnknownStep = errors.New("-only names a step the table does not have")
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run is main with its arguments and streams, returning the exit status.
func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("netgate", flag.ContinueOnError)
	fs.SetOutput(stderr)
	in := fs.String("in", "", "go test -bench output to judge")
	sha := fs.String("sha", "", "the commit the samples were measured on")
	out := fs.String("out", "", "where to write the JSON report (optional)")
	list := fs.Bool("list", false, "print the gate table and exit")
	var again []string
	fs.Func("again", "the samples of a further attempt on the noisy loads; repeatable, in order", func(path string) error {
		again = append(again, path)
		//: read later, with -in.
		return nil
	})
	only := fs.String("only", "", "comma-separated steps to judge alone; empty judges the whole table")
	//: a flag error is printed by the set.
	if err := fs.Parse(args); err != nil {
		//: bad usage.
		return exitUsage
	}
	//: the table alone.
	if *list {
		//: nothing judged.
		return printJSON(stdout, stderr, gates)
	}
	table, err := selectGates(gates, *only)
	//: a step the table does not have.
	if err != nil {
		fmt.Fprintln(stderr, "netgate:", err)
		return exitUsage
	}
	rep, err := judgeFiles(table, append([]string{*in}, again...), *sha)
	//: no input, no commit, or an unreadable file.
	if err != nil {
		fmt.Fprintln(stderr, "netgate:", err)
		return exitUsage
	}
	printSummary(stdout, rep)
	//: the report beside the summary.
	if *out != "" {
		//: the artefact the workflow uploads.
		if werr := writeReport(*out, rep); werr != nil {
			fmt.Fprintln(stderr, "netgate:", werr)
			return exitUsage
		}
	}
	//: only an active gate fails the run.
	switch rep.Outcome {
	//: every active gate passed.
	case outcomePass:
		return 0
	//: the runner cannot be judged on.
	case outcomeNoisy:
		return exitNoisy
	//: the merge is refused.
	default:
		return exitGateFailed
	}
}

// selectGates returns the rows of table that only names, comma-separated,
// in the table's order; all of them when only is empty.
func selectGates(table []gateEntity, only string) ([]gateEntity, error) {
	//: the whole table.
	if only == "" {
		//: unchanged.
		return table, nil
	}
	want := map[string]bool{}
	//: each name given.
	for name := range strings.SplitSeq(only, ",") {
		want[strings.TrimSpace(name)] = true
	}
	var out []gateEntity
	//: the table's order kept.
	for _, g := range table {
		//: named.
		if want[g.Step] {
			out = append(out, g)
			delete(want, g.Step)
		}
	}
	//: a name matched no row.
	if len(want) > 0 {
		//: refused, never judged on fewer rows than asked.
		return nil, errUnknownStep
	}
	//: the rows named.
	return out, nil
}

// judgeFiles reads the bench output of each attempt, the first one's first,
// and judges table on them.
func judgeFiles(table []gateEntity, paths []string, sha string) (*runEntity, error) {
	//: the report is tied to a commit or not written.
	if sha == "" {
		//: refused.
		return nil, errNoSHA
	}
	attempts := make([]samplesEntity, 0, len(paths))
	//: one file an attempt, never merged.
	for _, path := range paths {
		s, err := readSamples(path)
		//: no input, or an unreadable one.
		if err != nil {
			//: no verdict.
			return nil, err
		}
		attempts = append(attempts, s)
	}
	//: judged.
	return judgeRun(table, attempts, sha)
}

// readSamples parses the bench output at path.
func readSamples(path string) (samplesEntity, error) {
	//: nothing to read.
	if path == "" {
		//: refused.
		return nil, errNoInput
	}
	b, err := os.ReadFile(path)
	//: unreadable input.
	if err != nil {
		//: the read's error.
		return nil, err
	}
	//: a read error is no verdict.
	return parseBench(bytes.NewReader(b))
}

// printSummary writes every attempt, then the run's outcome.
func printSummary(w io.Writer, rep *runEntity) {
	//: each attempt with its own figures.
	for i := range rep.Attempts {
		printAttempt(w, &rep.Attempts[i])
	}
	fmt.Fprintf(w, "netgate: 0-alloc exclusions: %s\n", strings.Join(allocExclusions, ", "))
	fmt.Fprintf(w, "netgate: %s\n", rep.conclusion())
	fmt.Fprintf(w, "netgate: passed=%t\n", rep.Passed)
}

// printAttempt writes one line per gate and per criterion.
func printAttempt(w io.Writer, rep *attemptEntity) {
	fmt.Fprintf(w, "netgate: attempt %d: commit %s, %.0f %% interval, n >= %d\n", rep.Attempt, rep.SHA, rep.Confidence*100, rep.MinSamples)
	//: one block per gate.
	for _, g := range rep.Gates {
		fmt.Fprintf(w, "%-4s %-8s %s: %s vs %s on %s\n", g.Step, g.Verdict, activeWord(g.Active), g.B, g.A, g.Load)
		//: the pending step of an inactive gate.
		if !g.Active && g.Pending != "" {
			fmt.Fprintf(w, "     pending: %s\n", g.Pending)
		}
		//: the allocation budget held outside the bench.
		if g.AllocBudget != "" {
			fmt.Fprintf(w, "     allocs: %s\n", g.AllocBudget)
		}
		//: each criterion's line.
		for _, m := range g.Measured {
			fmt.Fprintf(w, "     %-8s %s", m.Verdict, m.Reason)
			//: measured, never failing.
			if m.Reported {
				fmt.Fprint(w, " (reported, not gated)")
			}
			fmt.Fprintln(w)
		}
	}
}

// activeWord names a gate's state.
func activeWord(active bool) string {
	//: required.
	if active {
		//: fails the merge.
		return "required"
	}
	//: reported only.
	return "not required"
}

// writeReport writes rep as indented JSON at path.
func writeReport(path string, rep *runEntity) error {
	b, err := json.MarshalIndent(rep, "", "  ")
	//: the report types always marshal; kept for the contract.
	if err != nil {
		//: the encoder's error.
		return err
	}
	//: the artefact.
	return os.WriteFile(path, append(b, '\n'), reportMode)
}

// printJSON writes v as indented JSON, returning the exit status.
func printJSON(stdout, stderr io.Writer, v any) int {
	b, err := json.MarshalIndent(v, "", "  ")
	//: the table always marshals; kept for the contract.
	if err != nil {
		fmt.Fprintln(stderr, "netgate:", err)
		return exitUsage
	}
	fmt.Fprintln(stdout, string(b))
	//: printed.
	return 0
}
