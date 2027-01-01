// Package main — the attempts of one run: what the first samples settle, and
// when the bench may measure again. A calibration row holds one engine
// against itself, so its failure is the runner's, not an engine's: when the
// calibrations alone fail, the loads they calibrate are measured again on the
// same runner and judged on the new samples alone. A failing step row settles
// the run at once. No attempt reads another's samples.
package main

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

const (
	// outcomePass: every active gate judged passed.
	outcomePass string = "pass"
	// outcomeFail: an active step row did not pass, or a row has no verdict.
	outcomeFail string = "fail"
	// outcomeNoisy: calibration rows alone failed: the runner was too noisy to
	// judge the loads they calibrate.
	outcomeNoisy string = "noisy"
)

// errNothingToMeasureAgain reports samples of a further attempt after one that
// was not noisy: a second try never follows a pass or a failing step.
var errNothingToMeasureAgain = errors.New("-again follows an attempt whose calibrations alone failed, and this one did not")

// attemptEntity is one attempt judged on its own samples.
type attemptEntity struct {
	// Attempt counts from 1.
	Attempt int `json:"attempt"`
	// Outcome is outcomePass, outcomeFail or outcomeNoisy.
	Outcome string `json:"outcome"`
	// Failed names the active rows that did not pass, in the table's order.
	Failed []string `json:"failed,omitempty"`
	// NoisyLoads names the loads to measure again, when Outcome is
	// outcomeNoisy.
	NoisyLoads []string `json:"noisy_loads,omitempty"`
	reportEntity
}

// runEntity is the report of one run: its last attempt's outcome, and every
// attempt with its own figures.
type runEntity struct {
	// SHA is the commit every attempt measured.
	SHA string `json:"sha"`
	// Passed is true when the last attempt passed.
	Passed bool `json:"passed"`
	// Outcome is the last attempt's.
	Outcome string `json:"outcome"`
	// NoisyLoads is the last attempt's.
	NoisyLoads []string `json:"noisy_loads,omitempty"`
	// Attempts holds each attempt, the first one first.
	Attempts []attemptEntity `json:"attempts"`
}

// calibrates reports whether g holds one engine against itself.
func (g *gateEntity) calibrates() bool {
	//: the same engine on both sides.
	return g.A == g.B
}

// judgeRun judges the attempts of one run: the first on the whole table, each
// further one on the active rows of the loads the attempt before it found
// noisy. Those loads' step rows are judged again with their calibration: a
// verdict taken on a noisy runner is not kept.
func judgeRun(table []gateEntity, attempts []samplesEntity, sha string) (*runEntity, error) {
	res := &runEntity{SHA: sha}
	rows := table
	//: each attempt on its own samples.
	for i, s := range attempts {
		//: a further attempt needs a noisy one before it.
		if i > 0 {
			//: a pass or a failing step is final.
			if res.Outcome != outcomeNoisy {
				//: refused.
				return nil, errNothingToMeasureAgain
			}
			rows = activeOn(table, res.NoisyLoads)
		}
		a := settle(i+1, evaluate(rows, s, sha))
		res.Attempts = append(res.Attempts, a)
		res.Passed, res.Outcome, res.NoisyLoads = a.Passed, a.Outcome, a.NoisyLoads
	}
	//: the last attempt's outcome is the run's.
	return res, nil
}

// activeOn returns table's active rows on the loads named, in its order.
func activeOn(table []gateEntity, loads []string) []gateEntity {
	var out []gateEntity
	//: the table's order kept.
	for _, g := range table {
		//: a reported row fails nothing, so it is not judged twice.
		if g.Active && slices.Contains(loads, g.Load) {
			out = append(out, g)
		}
	}
	//: the rows to judge again.
	return out
}

// settle derives an attempt's outcome from its judged rows.
func settle(attempt int, rep *reportEntity) attemptEntity {
	a := attemptEntity{Attempt: attempt, Outcome: outcomePass, reportEntity: *rep}
	//: every active row that did not pass.
	for i := range rep.Gates {
		g := &rep.Gates[i]
		//: passed, or reported only.
		if g.Verdict == verdictPass || g.Verdict == verdictInactive {
			continue
		}
		a.Failed = append(a.Failed, g.Step)
		//: a step that fails, or a row without its samples, is no noise.
		if !g.calibrates() || g.lacksSamples() {
			a.Outcome = outcomeFail
			continue
		}
		//: a load with two calibrations is measured again once.
		if !slices.Contains(a.NoisyLoads, g.Load) {
			a.NoisyLoads = append(a.NoisyLoads, g.Load)
		}
	}
	//: one real failure settles the run, whatever the calibrations found.
	if a.Outcome == outcomeFail {
		a.NoisyLoads = nil
		//: no second try.
		return a
	}
	//: the calibrations alone.
	if len(a.NoisyLoads) > 0 {
		a.Outcome = outcomeNoisy
	}
	//: settled.
	return a
}

// lacksSamples reports whether a gated criterion of g found no verdict.
func (g *gateResult) lacksSamples() bool {
	//: a Reported criterion settles nothing.
	return slices.ContainsFunc(g.Measured, func(m criterionResult) bool {
		return !m.Reported && m.Verdict == verdictMissing
	})
}

// conclusion is the run's outcome in a line.
func (r *runEntity) conclusion() string {
	last := r.Attempts[len(r.Attempts)-1]
	//: one sentence per outcome.
	switch r.Outcome {
	//: nothing failed.
	case outcomePass:
		return fmt.Sprintf("every required row passed at attempt %d", last.Attempt)
	//: the runner, not the code.
	case outcomeNoisy:
		return fmt.Sprintf("the machine is too noisy to judge load %s at attempt %d: %s failed, one engine against itself, and no other required row did; this says nothing about the speed of the code",
			strings.Join(r.NoisyLoads, ", "), last.Attempt, strings.Join(last.Failed, ", "))
	//: a real failure.
	default:
		return fmt.Sprintf("required rows failed at attempt %d: %s", last.Attempt, strings.Join(last.Failed, ", "))
	}
}
