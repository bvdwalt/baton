package main

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/jigsmiths/baton/internal/process"
	"github.com/jigsmiths/baton/internal/queue"
)

func TestStalledRunIsMarkedUntilItMakesProgress(t *testing.T) {
	s := newSandbox(t)
	s.realProcesses()
	// ps on Linux counts CPU time in whole seconds, so a busy command can look idle for one second.
	const limit = 3 * time.Second
	s.vars = append(s.vars, stalledAfterVariable+"="+limit.String())
	gate := filepath.Join(s.repo, "gate")
	check(t, syscall.Mkfifo(gate, 0o600))

	stuck := s.start("sh", "-c", "read line < gate; while [ ! -e done ]; do :; done")
	s.awaitState(stuck, queue.Running)
	waiting := s.start("true")
	s.eventually("the queue shows the stalled run", func() bool {
		return strings.Contains(s.baton("queue").stdout, "stalled ")
	})
	s.eventually("the waiting run says so", func() bool { return strings.Contains(waiting.stderr(), "no progress") })
	contains(t, waiting.stderr(), s.repo)
	contains(t, stuck.stderr(), "no progress for ")

	check(t, os.WriteFile(gate, []byte("go\n"), 0o600))
	s.awaitState(stuck, queue.Running)
	time.Sleep(limit + limit/2)
	lacks(t, s.baton("queue").stdout, "stalled")
	s.script("repo/done", "")
	equal(t, "exit code", stuck.wait(), 0)
	equal(t, "exit code", waiting.wait(), 0)
	equal(t, "warnings", strings.Count(stuck.stderr(), "no progress"), 1)

	if quiet := s.runs()[0].LongestQuiet; !quiet.Valid || quiet.V < limit {
		t.Errorf("saved quiet time: %+v", quiet)
	}
	lacks(t, s.baton("show", "1").stdout, "quiet     -")
}

func TestStallIsFoundAfterMeasurementsFail(t *testing.T) {
	s := newSandbox(t)
	s.script("bin/ps", `#!/bin/sh
case "$*" in *time=,*)
	[ -e ../broken ] && { : > ../failed; exit 1; }
	: > ../measured
esac
/bin/ps "$@" | grep -vE 'dotnet [a-z]|node[mM]ode|VBCSCompiler'
`)
	s.vars = append(s.vars, stalledAfterVariable+"=3s")
	gate := filepath.Join(s.repo, "gate")
	check(t, syscall.Mkfifo(gate, 0o600))
	appears := func(name string) {
		t.Helper()
		s.eventually(name, func() bool {
			_, err := os.Stat(filepath.Join(s.dir, name))
			return err == nil
		})
		check(t, os.Remove(filepath.Join(s.dir, name)))
	}

	s.script("broken", "")
	stuck := s.start("sh", "-c", "read line < gate")
	appears("failed")
	check(t, os.Remove(filepath.Join(s.dir, "broken")))
	appears("measured")
	s.script("broken", "")
	appears("failed")
	check(t, os.Remove(filepath.Join(s.dir, "broken")))

	s.awaitState(stuck, queue.Stalled)
	check(t, os.WriteFile(gate, []byte("go\n"), 0o600))
	equal(t, "exit code", stuck.wait(), 0)
	equal(t, "warnings", strings.Count(stuck.stderr(), "cannot watch this run"), 1)
	equal(t, "other processes are known", s.runs()[0].OtherCores.Valid, true)
}

func TestStallIsMarkedOnceTheQueueCanBeWritten(t *testing.T) {
	s := newSandbox(t)
	s.realProcesses()
	s.vars = append(s.vars, stalledAfterVariable+"=3s")
	gate := filepath.Join(s.repo, "gate")
	check(t, syscall.Mkfifo(gate, 0o600))

	stuck := s.start("sh", "-c", "read line < gate")
	s.awaitState(stuck, queue.Running)
	lock := filepath.Join(s.state, "queue", "lock")
	check(t, os.Chmod(lock, 0))
	s.eventually("a warning", func() bool { return strings.Contains(stuck.stderr(), "permission denied") })
	check(t, os.Chmod(lock, 0o644))

	s.awaitState(stuck, queue.Stalled)
	check(t, os.WriteFile(gate, []byte("go\n"), 0o600))
	equal(t, "exit code", stuck.wait(), 0)
	equal(t, "warnings", strings.Count(stuck.stderr(), "no progress"), 1)
}

func TestStartingShortCommandsIsProgress(t *testing.T) {
	now := time.Now()
	p := startProgress(now)
	for pid := range 5 {
		now = now.Add(time.Minute)
		if quiet := p.check(now, process.CPUTimes{100 + pid: 50 * time.Millisecond}, 0); quiet > 0 {
			t.Errorf("command %d: quiet for %v", pid, quiet)
		}
	}
}

func TestIdleDotnetIsQuiet(t *testing.T) {
	// A dotnet test that only slept used up to 1.2% of a core.
	const used = 360 * time.Millisecond
	begin := time.Now()
	p := startProgress(begin)
	p.check(begin.Add(30*time.Second), process.CPUTimes{1: time.Minute}, 0)
	quiet := p.check(begin.Add(time.Minute), process.CPUTimes{1: time.Minute + used}, 0)
	equal(t, "quiet time", quiet, 30*time.Second)
}

func TestShortBurstOfAnIdleProcessIsQuiet(t *testing.T) {
	const burst = 500 * time.Millisecond
	now := time.Now()
	p := startProgress(now)
	checks := 0
	var quiet time.Duration
	for i, cpu := range []time.Duration{0, 0, 0, burst, burst, burst} {
		now = now.Add(10 * time.Second)
		got, checked := p.measured(now, process.CPUTimes{1: time.Minute + cpu}, 0)
		if checked {
			checks++
			quiet = got
		}
		equal(t, "checked", checked, i == 2 || i == 5)
	}
	equal(t, "checks", checks, 2)
	equal(t, "quiet time", quiet, 30*time.Second)
}

func TestProgress(t *testing.T) {
	const interval = 30 * time.Second
	const tooLittle = time.Duration(quietShare * float64(interval) / 2)
	now := time.Now()
	p := startProgress(now)
	var cpu time.Duration
	size := int64(0)
	for i, step := range []struct {
		cpu   time.Duration
		log   int64
		quiet time.Duration
	}{
		{cpu: time.Second, quiet: 0},
		{cpu: tooLittle, quiet: interval},
		{quiet: 2 * interval},
		{log: 10, quiet: 0},
		{quiet: interval},
		{cpu: time.Second, quiet: 0},
	} {
		now = now.Add(interval)
		cpu += step.cpu
		size += step.log
		if got := p.check(now, process.CPUTimes{1: cpu}, size); got != step.quiet {
			t.Errorf("step %d: quiet for %v, want %v", i, got, step.quiet)
		}
	}
	equal(t, "longest quiet time", p.longest, 2*interval)
}
