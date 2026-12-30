package main

import (
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/jigsmiths/baton/internal/queue"
)

func (s *sandbox) checkout(name string) *sandbox {
	s.t.Helper()
	other := *s
	other.repo = filepath.Join(s.dir, name)
	check(s.t, exec.Command("git", "init", "-q", other.repo).Run())
	return &other
}

func (s *sandbox) with(variables ...string) *sandbox {
	other := *s
	other.vars = append(append([]string{}, s.vars...), variables...)
	return &other
}

func (s *sandbox) hideOutsideDotnet() {
	s.t.Helper()
	s.script("own.awk", `/dotnet [a-z]|node[mM]ode|VBCSCompiler/ && !index($0, "`+s.dir+`") { next }
{ sub(/\/bin\/sh [^ ]*\/bin\/dotnet/, "dotnet"); print }
`)
	s.script("bin/ps", "#!/bin/sh\n/bin/ps \"$@\" | awk -f '"+s.dir+"/own.awk'\n")
}

func (b *background) end() {
	b.s.t.Helper()
	check(b.s.t, b.Process.Signal(syscall.SIGTERM))
	b.wait()
}

func limited(t *testing.T) *sandbox {
	t.Helper()
	s := newSandbox(t)
	s.hideOutsideDotnet()
	equal(t, "exit code", s.baton("limit", "dotnet", "2").code, 0)
	return s.with("FAKE_SLEEP=60")
}

func TestLimitLetsCheckoutsBuildTogether(t *testing.T) {
	s := limited(t)
	a := s.start("dotnet", "build")
	s.awaitState(a, queue.Running)
	b := s.checkout("b").start("dotnet", "build")
	s.awaitState(b, queue.Running)
	lacks(t, b.stderr(), "waiting")
	c := s.checkout("c").start("dotnet", "build")
	s.awaitState(c, queue.Waiting)

	a.end()
	s.awaitState(c, queue.Running)
	b.end()
	c.end()
	for _, r := range s.runs() {
		equal(t, "busy", r.Busy.V, "dotnet")
	}
}

func TestLimitKeepsRunsInOneCheckoutApart(t *testing.T) {
	s := limited(t)
	first := s.start("dotnet", "build")
	s.awaitState(first, queue.Running)
	second := s.start("dotnet", "test")
	s.awaitState(second, queue.Waiting)
	other := s.checkout("other").start("dotnet", "build")
	s.awaitState(other, queue.Running)
	s.awaitState(second, queue.Waiting)
	first.end()
	s.awaitState(second, queue.Running)
	second.end()
	other.end()
}

func TestACommandLeftByAKilledBatonUsesOneSlot(t *testing.T) {
	s := limited(t).with("FAKE_SLEEP=30")
	killed := s.start("dotnet", "build")
	s.awaitState(killed, queue.Running)
	check(t, killed.Process.Kill())
	killed.wait()
	contains(t, s.baton("queue").stdout, "leftover")
	other := s.checkout("other").start("dotnet", "build")
	s.awaitState(other, queue.Running)
	other.end()
}

func TestLimitVariableOverridesTheSavedLimit(t *testing.T) {
	s := limited(t)
	single := s.with("BATON_LIMIT=1")
	for name, order := range map[string][2]*sandbox{"runs": {single, s}, "waits": {s, single}} {
		first := order[0].start("dotnet", "build")
		s.awaitState(first, queue.Running)
		second := order[1].checkout("other-"+name).start("dotnet", "build")
		s.awaitState(second, queue.Waiting)
		first.end()
		s.awaitState(second, queue.Running)
		second.end()
	}
}

func TestStillWaitsForDotnetStartedWithoutBatonWithinTheLimit(t *testing.T) {
	s := newSandbox(t)
	equal(t, "exit code", s.baton("limit", "dotnet", "2").code, 0)
	s.processes("123 1 dotnet build other\n")
	p := s.start("dotnet", "build")
	s.eventually("it says what it waits for", func() bool { return strings.Contains(p.stderr(), "without baton") })
	s.processes("")
	equal(t, "exit code", p.wait(), 0)
}

func TestLimitCommand(t *testing.T) {
	s := newSandbox(t)
	equal(t, "default", s.baton("limit").stdout, "dotnet  1\nnpm     1\n")
	equal(t, "one queue", s.baton("limit", "dotnet", "2").stdout, "dotnet  2\nnpm     1\n")
	equal(t, "own queue", s.baton("limit", "web", "3").stdout, "dotnet  2\nnpm     1\nweb     3\n")
	for _, args := range [][]string{
		{"dotnet"}, {"dotnet", "0"}, {"dotnet", "two"}, {"alone", "2"}, {"Not a name", "2"}, {"dotnet", "2", "3"},
	} {
		got := s.baton(append([]string{"limit"}, args...)...)
		equal(t, strings.Join(args, " "), got.code, usageExit)
	}
	equal(t, "unchanged", s.baton("limit").stdout, "dotnet  2\nnpm     1\nweb     3\n")

	wrong := s.with("BATON_LIMIT=many").baton("dotnet", "build")
	equal(t, "exit code", wrong.code, usageExit)
	contains(t, wrong.stderr, "BATON_LIMIT")
}

func TestPrintQueueEstimatesWithinTheLimit(t *testing.T) {
	now := time.Now()
	ticket := func(state queue.State, checkout string, expected time.Duration) queue.Ticket {
		return queue.Ticket{State: state, Lane: queue.Dotnet, Command: checkout, Checkout: checkout, Limit: 2,
			Since: now, Expected: expected, Source: "x"}
	}
	late := ticket(queue.Running, "late", time.Minute)
	late.Since = now.Add(-time.Hour)
	for name, c := range map[string]struct {
		tickets []queue.Ticket
		want    []string
	}{
		"a free slot": {[]queue.Ticket{
			ticket(queue.Running, "a", time.Minute), ticket(queue.Waiting, "b", time.Minute),
		}, []string{"-", "~0.0s"}},
		"the first run to end frees a slot": {[]queue.Ticket{
			ticket(queue.Running, "a", 3*time.Minute), ticket(queue.Running, "b", time.Minute),
			ticket(queue.Waiting, "c", time.Minute), ticket(queue.Waiting, "d", time.Minute),
		}, []string{"-", "-", "~1m00s", "~2m00s"}},
		"the same checkout": {[]queue.Ticket{
			ticket(queue.Running, "a", 3*time.Minute), ticket(queue.Waiting, "a", time.Minute),
		}, []string{"-", "~3m00s"}},
		"a late run does not hide the other slot": {[]queue.Ticket{
			late, ticket(queue.Running, "b", time.Minute),
			ticket(queue.Waiting, "c", time.Minute), ticket(queue.Waiting, "late", time.Minute),
		}, []string{"-", "-", "~1m00s", "unknown"}},
	} {
		var out strings.Builder
		check(t, printQueue(&out, c.tickets, now))
		var starts []string
		for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n")[1:] {
			starts = append(starts, strings.Fields(line)[6])
		}
		equal(t, name, starts, c.want)
	}
}

func TestOnlyRunsThatCanOverlapStopReusingBuildNodes(t *testing.T) {
	s := newSandbox(t)
	s.script("bin/dotnet", "#!/bin/sh\necho \"disabled=$MSBUILDDISABLENODEREUSE\"\n")
	contains(t, s.baton("dotnet", "build").stdout, "disabled=\n")
	contains(t, s.with("BATON_LIMIT=2").baton("dotnet", "build").stdout, "disabled=1\n")
}

func TestABusyNeighbourDoesNotHideAStalledRun(t *testing.T) {
	s := limited(t).with(stalledAfterVariable + "=3s")
	s.script("VBCSCompiler", "#!/bin/sh\nwhile :; do :; done\n")
	server := exec.Command(filepath.Join(s.dir, "VBCSCompiler"))
	check(t, server.Start())
	t.Cleanup(func() {
		_ = server.Process.Kill()
		_ = server.Wait()
	})

	neighbour := s.checkout("neighbour").start("dotnet", "build")
	s.awaitState(neighbour, queue.Running)
	time.Sleep(4 * time.Second)
	lacks(t, neighbour.stderr(), "no progress")

	stuck := s.start("dotnet", "build")
	s.awaitState(stuck, queue.Stalled)
	stuck.end()
	neighbour.end()
}
