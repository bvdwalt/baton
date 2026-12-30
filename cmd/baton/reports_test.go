package main

import (
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/jigsmiths/baton/internal/queue"
)

func matches(t *testing.T, text, pattern string) {
	t.Helper()
	if !regexp.MustCompile(pattern).MatchString(text) {
		t.Errorf("%s does not match:\n%s", pattern, text)
	}
}

func TestDuration(t *testing.T) {
	for d, want := range map[time.Duration]string{
		0: "0.0s", 1250 * time.Millisecond: "1.2s", time.Minute: "1m00s", 3599 * time.Second: "59m59s", 2 * time.Hour: "120m00s",
	} {
		equal(t, d.String(), duration(d), want)
	}
}

func TestImpactComparesLabelsAndIgnoresTuningOptions(t *testing.T) {
	s := newSandbox(t)
	contains(t, s.baton("impact").stdout, "Nothing to compare yet")
	s.vars = append(s.vars, "FAKE_SLEEP=0.6")
	s.baton("--try", "before", "--times", "3", "dotnet", "build", "X")
	s.vars = append(s.vars, "FAKE_SLEEP=")
	contains(t, s.baton("try", "faster", "nodes").stdout, "labelled: faster nodes")
	s.baton("--times", "3", "dotnet", "build", "X", "-p:A=1", "-v", "q")
	contains(t, s.baton("try", "--off").stdout, "have no label")
	matches(t, s.baton("impact").stdout, `faster nodes -p:A=1 +3 .* -\d+%\n`)
	s.baton("dotnet", "build", "X")
	runs := s.runs()
	for _, r := range runs {
		equal(t, "key", r.Key, "dotnet build X")
	}
	equal(t, "the last run has a label", runs[len(runs)-1].Label.Valid, false)
}

func TestTryRefusesUnknownOptions(t *testing.T) {
	s := newSandbox(t)
	s.baton("try", "faster", "-m:4")
	for _, args := range [][]string{{"--help"}, {"-h"}, {"--of"}, {"--off", "now"}} {
		r := s.baton(append([]string{"try"}, args...)...)
		equal(t, strings.Join(args, " "), r.code, usageExit)
		contains(t, r.stderr, "'try' takes a label or --off")
		contains(t, s.baton("try").stdout, "labelled: faster -m:4\n")
	}
}

func TestRunsWithOtherBuildOptionsAreNotMixed(t *testing.T) {
	s := newSandbox(t)
	s.baton("dotnet", "build", "X")
	lacks(t, s.baton("dotnet", "build", "X", "-p:Configuration=Release").stderr, "last time")
	contains(t, s.baton("dotnet", "build", "X", "-v", "q", "--property", "Configuration=Release").stderr, "(run 2,")
	s.baton("--try", "x", "dotnet", "build", "X", "-p:Configuration=Release")
	out := s.baton("impact").stdout
	matches(t, out, `\(no label\) +1 `)
	matches(t, out, `\(no label\) -p:Configuration=Release +2 `)
	matches(t, out, `x -p:Configuration=Release +1 `)
}

func TestComparisonAlternatesAndCountsOnlyItsOwnRounds(t *testing.T) {
	s := newSandbox(t)
	args := []string{"--a", "one=echo 1 > v", "--b", "two=", "--times", "2", "dotnet", "build", "X"}
	s.baton(args...)
	out := s.baton(args...).stdout
	matches(t, out, `one +2 `)
	matches(t, out, `two +2 .*too few runs`)
	matches(t, s.baton("impact").stdout, `one +4 `)

	var labels []string
	comparisons := map[string]int{}
	for _, r := range s.runs() {
		labels = append(labels, r.Label.V)
		comparisons[r.Comparison.V]++
		equal(t, "queue", r.Queue.V, "alone")
		matches(t, r.Comparison.V, `^[0-9a-f]{8}-[0-9a-f]{4}-4`)
	}
	equal(t, "labels", labels, []string{"one", "two", "one", "two", "one", "two", "one", "two"})
	equal(t, "comparisons", len(comparisons), 2)
}

func TestFailedComparisonShowsTheCompletedRounds(t *testing.T) {
	s := newSandbox(t)
	s.script("repo/work", "echo x >> n; [ $(wc -l < n) -lt 4 ] || exit 7")
	r := s.baton("--a", "one=", "--b", "two=", "--times", "3", "sh", "work")
	equal(t, "exit code", r.code, 7)
	contains(t, r.stderr, `comparison stopped in round 2 of 3 at "two"`)
	matches(t, r.stdout, `one +2 `)
	matches(t, r.stdout, `two +1 .*too few runs`)
	equal(t, "saved runs", len(s.runs()), 4)
}

func TestInterruptedComparisonStops(t *testing.T) {
	s := newSandbox(t)
	s.realProcesses()
	p := s.start("--a", "one=", "--b", "two=", "sleep", "30")
	s.awaitState(p, queue.Running)
	check(t, p.Process.Signal(syscall.SIGTERM))
	equal(t, "exit code", p.wait(), 143)
	contains(t, p.stderr(), `comparison stopped in round 1 of 5 at "one"`)
	lacks(t, p.stderr(), "no saved runs")
	equal(t, "saved runs", len(s.runs()), 1)
	contains(t, s.baton("queue").stdout, "the queue is empty")
}

func TestPowerSource(t *testing.T) {
	s := newSandbox(t)
	s.script("repo/work", "")
	s.baton("--try", "a", "sh", "work")
	s.script("repo/work", "echo Battery > ../power")
	s.baton("--try", "b", "sh", "work")
	s.script("repo/work", "")
	s.power("AC")
	s.baton("--try", "c", "sh", "work")

	contains(t, s.baton("history").stdout, "mains to battery")
	contains(t, s.baton("show", "2").stdout, "mains to battery")
	out := s.baton("impact").stdout
	matches(t, out, `(?m)^  b .*\(different power source: not comparable\)$`)
	matches(t, out, `(?m)^  c .*need 3 of each\)$`)
}

func TestLastTimePrefersTheSamePowerSource(t *testing.T) {
	s := newSandbox(t)
	s.baton("dotnet", "build", "X")
	s.power("Battery")
	onBattery := s.baton("dotnet", "build", "X").stderr
	contains(t, onBattery, "(run 1,")
	contains(t, onBattery, "(different power source: not comparable)")
	s.power("AC")
	onMains := s.baton("dotnet", "build", "X").stderr
	contains(t, onMains, "(run 1,")
	contains(t, onMains, "median of 1 earlier")
	lacks(t, onMains, "different power source")
}

func TestReports(t *testing.T) {
	s := newSandbox(t)
	s.baton("dotnet", "build", "X")
	s.baton("dotnet", "build", "X")
	for command, want := range map[string]string{
		"history": "dotnet build X", "show": "VSTest", "diff": "CoreCompile", "impact": "(no label)",
	} {
		args := map[string][]string{"history": {"1"}, "show": {"1"}, "diff": {"1", "2"}, "impact": {"1"}}[command]
		r := s.baton(append([]string{command}, args...)...)
		equal(t, command+" exit code", r.code, 0)
		equal(t, command+" stderr", r.stderr, "")
		contains(t, r.stdout, want)
	}
	contains(t, s.baton("drop", "1").stdout, "deleted run 1")
	equal(t, "saved runs", len(s.runs()), 1)
	contains(t, s.baton().stdout, "Queue")
	contains(t, s.baton("version").stdout, "baton dev")
}
