package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// noisyL1 is cal-L1's ten ratios on run 53173599966 (2027-01-01), which turned
// a promotion red: the 2nd sorted is 0.9501 for a floor of 1/1.05, the median
// 1.0035.
var noisyL1 = []float64{1.036, 1.024, 0.9773, 1.013, 1.007, 1.004, 0.9971, 1.003, 0.9501, 0.9407}

// slowP6 is the loop at 0.8 of the goroutine engine's CPU, past P6's 0.70.
var slowP6 = scaled(tightRatios, 0.8)

// benchOf is the required rows' rounds, P6's and the three calibrations' given.
func benchOf(p6, calL1, calL2, calL3 []float64) string {
	return pairLines("L2", "handwritten", "chain", "cpu-ns/req", tightRatios) +
		p4aPassing() + benchL1(p6, calL1) +
		pairLines("L2", "handwritten", "handwritten", "cpu-ns/req", calL2) +
		pairLines("L3", "recvmmsg", "recvmmsg", "cpu-ns/datagram", calL3) +
		pairLines("L3", "recvmmsg", "recvmmsg", "datagrams/syscall", tightRatios)
}

// benchL1 is L1's rounds alone, as a further attempt measures them.
func benchL1(p6, calL1 []float64) string {
	return pairLines("L1", "goroutine", "loop", "cpu-ns/req", p6) +
		pairLines("L1", "loop", "loop", "cpu-ns/req", calL1)
}

// TestJudgeRun pins the decision: calibrations alone are measured again, a
// step's failure never is, and the last attempt is judged on its own samples.
func TestJudgeRun(t *testing.T) {
	passP6 := scaled(tightRatios, 0.4)
	noisyL3 := scaled(tightRatios, 1.3)
	noisy := benchOf(passP6, noisyL1, tightRatios, tightRatios)
	nineRounds := tightRatios[:9]
	for _, c := range []struct {
		name     string
		attempts []string
		outcome  string
		loads    []string
		failed   []string
	}{
		{"all pass", []string{benchOf(passP6, tightRatios, tightRatios, tightRatios)}, outcomePass, nil, nil},
		{"a calibration alone", []string{noisy}, outcomeNoisy, []string{"L1"}, []string{"cal-L1"}},
		{"two calibrations", []string{benchOf(passP6, noisyL1, tightRatios, noisyL3)}, outcomeNoisy, []string{"L1", "L3"}, []string{"cal-L1", "cal-L3"}},
		{"a step alone", []string{benchOf(slowP6, tightRatios, tightRatios, tightRatios)}, outcomeFail, nil, []string{"P6"}},
		{"a step and its calibration", []string{benchOf(slowP6, noisyL1, tightRatios, tightRatios)}, outcomeFail, nil, []string{"P6", "cal-L1"}},
		{"a step and another load's calibration", []string{benchOf(slowP6, tightRatios, noisyL1, tightRatios)}, outcomeFail, nil, []string{"P6", "cal-L2"}},
		{"a calibration short of rounds", []string{benchOf(passP6, nineRounds, tightRatios, tightRatios)}, outcomeFail, nil, []string{"cal-L1"}},
		{"noisy, then calm", []string{noisy, benchL1(passP6, tightRatios)}, outcomePass, nil, nil},
		{"noisy twice", []string{noisy, benchL1(passP6, noisyL1)}, outcomeNoisy, []string{"L1"}, []string{"cal-L1"}},
		{"noisy twice, then calm", []string{noisy, benchL1(passP6, noisyL1), benchL1(passP6, tightRatios)}, outcomePass, nil, nil},
		{"noisy, then a slower step", []string{noisy, benchL1(slowP6, tightRatios)}, outcomeFail, nil, []string{"P6"}},
		{"noisy, then no samples", []string{noisy, ""}, outcomeFail, nil, []string{"P6", "cal-L1"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			var in []samplesEntity
			for _, a := range c.attempts {
				in = append(in, mustParse(t, a))
			}
			rep, err := judgeRun(gates, in, "abc")
			if err != nil {
				t.Fatal(err)
			}
			last := rep.Attempts[len(rep.Attempts)-1]
			if rep.Outcome != c.outcome || rep.Passed != (c.outcome == outcomePass) ||
				!slices.Equal(rep.NoisyLoads, c.loads) || !slices.Equal(last.Failed, c.failed) || len(rep.Attempts) != len(c.attempts) {
				t.Fatalf("outcome %s passed=%t loads %v failed %v after %d attempts, want %s %v %v",
					rep.Outcome, rep.Passed, rep.NoisyLoads, last.Failed, len(rep.Attempts), c.outcome, c.loads, c.failed)
			}
		})
	}
}

// TestJudgeRun_ownSamples pins that no attempt reads another's: the second
// judges L1's required rows alone, each on its ten rounds.
func TestJudgeRun_ownSamples(t *testing.T) {
	passP6 := scaled(tightRatios, 0.4)
	rep, err := judgeRun(gates, []samplesEntity{
		mustParse(t, benchOf(passP6, noisyL1, tightRatios, tightRatios)), mustParse(t, benchL1(passP6, tightRatios)),
	}, "abc")
	if err != nil {
		t.Fatal(err)
	}
	var steps []string
	for _, g := range rep.Attempts[1].Gates {
		steps = append(steps, g.Step)
		if n := g.Measured[0].RatioSummary.N; n != 10 {
			t.Errorf("%s judged on %d rounds at the second attempt, want its own 10", g.Step, n)
		}
	}
	if !slices.Equal(steps, []string{"P6", "cal-L1"}) {
		t.Fatalf("second attempt judged %v, want L1's required rows", steps)
	}
	if got := gateNamed(t, &rep.Attempts[0].reportEntity, "cal-L1").Measured[1].Bound; got != 0.9501 {
		t.Fatalf("first attempt's cal-L1 bound %v, want 0.9501 kept in the report", got)
	}
}

// TestJudgeRun_refusesASecondTry pins that a pass or a failing step is final,
// whatever samples follow it.
func TestJudgeRun_refusesASecondTry(t *testing.T) {
	calm := benchOf(scaled(tightRatios, 0.4), tightRatios, tightRatios, tightRatios)
	for _, first := range []string{calm, benchOf(slowP6, noisyL1, tightRatios, tightRatios)} {
		if _, err := judgeRun(gates, []samplesEntity{mustParse(t, first), mustParse(t, calm)}, "abc"); !errors.Is(err, errNothingToMeasureAgain) {
			t.Fatalf("err = %v, want errNothingToMeasureAgain", err)
		}
	}
}

// TestRun_again pins the command: exit 3 and the noisy loads in the report,
// exit 0 once the second attempt is calm with both attempts shown, and a
// message that names the machine, never the code.
func TestRun_again(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) string {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	passP6 := scaled(tightRatios, 0.4)
	first := write("bench.txt", benchOf(passP6, noisyL1, tightRatios, tightRatios))
	calm := write("bench-2.txt", benchL1(passP6, tightRatios))
	report := filepath.Join(dir, "report.json")
	var out, errb bytes.Buffer
	if code := run([]string{"-sha", "abc", "-in", first, "-out", report}, &out, &errb); code != exitNoisy {
		t.Fatalf("calibration alone: exit %d, want %d\n%s", code, exitNoisy, out.String())
	}
	if !strings.Contains(out.String(), "the machine is too noisy") || strings.Contains(out.String(), "slower") {
		t.Fatalf("summary:\n%s", out.String())
	}
	b, err := os.ReadFile(report)
	if err != nil {
		t.Fatal(err)
	}
	var rep struct {
		NoisyLoads []string `json:"noisy_loads"`
	}
	if err := json.Unmarshal(b, &rep); err != nil || !slices.Equal(rep.NoisyLoads, []string{"L1"}) {
		t.Fatalf("noisy_loads = %v (%v), want [L1]", rep.NoisyLoads, err)
	}
	out.Reset()
	if code := run([]string{"-sha", "abc", "-in", first, "-again", calm, "-out", report}, &out, &errb); code != 0 {
		t.Fatalf("calm second attempt: exit %d\n%s", code, out.String())
	}
	if !strings.Contains(out.String(), "attempt 1:") || !strings.Contains(out.String(), "attempt 2:") || !strings.Contains(out.String(), "0.9501") {
		t.Fatalf("both attempts are not shown:\n%s", out.String())
	}
	if code := run([]string{"-sha", "abc", "-in", calm, "-again", first}, &out, &errb); code != exitUsage {
		t.Fatalf("-again after an attempt that is not noisy: exit %d, want %d", code, exitUsage)
	}
}
