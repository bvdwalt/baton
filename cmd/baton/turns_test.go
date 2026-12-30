package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/jigsmiths/baton/internal/queue"
)

func TestRunsNeverOverlap(t *testing.T) {
	s := newSandbox(t)
	var all []*background
	for range 6 {
		all = append(all, s.start("sh", "-c", "echo s >> log; sleep 0.1; echo e >> log"))
	}
	for _, p := range all {
		equal(t, "exit code", p.wait(), 0)
	}
	equal(t, "log", strings.ReplaceAll(s.read("repo/log"), "\n", ""), strings.Repeat("se", 6))
	equal(t, "saved runs", len(s.runs()), 6)
}

func TestShorterRunGoesFirst(t *testing.T) {
	s := newSandbox(t)
	s.earlierRun("sleep 0.2", time.Minute)
	s.earlierRun("sleep 0.1", time.Second)
	holder := s.start("sleep", "1.5")
	s.awaitState(holder, queue.Running)
	long := s.start("sleep", "0.2")
	s.awaitState(long, queue.Waiting)
	short := s.start("sleep", "0.1")
	s.awaitState(short, queue.Waiting)

	lines := strings.Split(s.baton("queue").stdout, "\n")
	for i, want := range []string{"sleep 1.5", "sleep 0.1", "sleep 0.2"} {
		contains(t, lines[i+1], "  "+want+"  ")
	}
	contains(t, lines[2], "~1.0s (earlier runs)")
	for _, p := range []*background{holder, long, short} {
		equal(t, "exit code", p.wait(), 0)
	}
	equal(t, "order", s.commands()[2:], []string{"sleep 1.5", "sleep 0.1", "sleep 0.2"})
	contains(t, s.baton("queue").stdout, "the queue is empty")
}

func TestOnlyAComparisonKeepsItsTurnBetweenRounds(t *testing.T) {
	for name, c := range map[string]struct {
		options []string
		want    []string
	}{
		"comparison": {[]string{"--a", "one=", "--b", "two=", "--times", "2"}, []string{"sh work", "sh work", "sh work", "sh work", "true"}},
		"times":      {[]string{"--times", "2"}, []string{"sh work", "true", "sh work"}},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSandbox(t)
			s.earlierRun("sh work", time.Minute)
			s.earlierRun("true", time.Millisecond)
			s.script("repo/work", "sleep 1")
			rounds := s.start(append(c.options, "sh", "work")...)
			s.awaitState(rounds, queue.Running)
			short := s.start("true")
			equal(t, "exit code", rounds.wait(), 0)
			equal(t, "exit code", short.wait(), 0)
			equal(t, "order", s.commands()[2:], c.want)
		})
	}
}

func TestQueueShowsTheTimeForTheRemainingRounds(t *testing.T) {
	s := newSandbox(t)
	s.earlierRun("sh work", 10*time.Second)
	s.script("repo/work", "read line < gate")
	gate := filepath.Join(s.repo, "gate")
	check(t, syscall.Mkfifo(gate, 0o600))
	p := s.start("--a", "one=", "--b", "two=", "--times", "2", "sh", "work")
	for _, want := range []string{"~40.0s", "~30.0s", "~20.0s", "~10.0s"} {
		s.eventually(want, func() bool { return strings.Contains(s.baton("queue").stdout, want+" (earlier runs)") })
		check(t, os.WriteFile(gate, []byte("go\n"), 0o600))
	}
	equal(t, "exit code", p.wait(), 0)
}

func TestComparisonWaitsForDotnetStartedBetweenRounds(t *testing.T) {
	s := newSandbox(t)
	s.script("repo/work", "echo '123 1 dotnet build other' > ../processes")
	p := s.start("--a", "one=", "--b", "two=", "--times", "1", "sh", "work")
	s.eventually("it says what it waits for", func() bool { return strings.Contains(p.stderr(), "without baton") })
	equal(t, "saved runs", len(s.runs()), 1)
	contains(t, s.baton("queue").stdout, "preparing")
	s.script("repo/work", "")
	s.processes("")
	equal(t, "exit code", p.wait(), 0)
	equal(t, "saved runs", len(s.runs()), 2)
}

func TestWaitingIsInNoTiming(t *testing.T) {
	s := newSandbox(t)
	holder := s.start("sleep", "2.5")
	s.awaitState(holder, queue.Running)
	waiting := s.start("sleep", "0.1")
	equal(t, "exit code", waiting.wait(), 0)
	contains(t, waiting.stderr(), "waiting for sleep 2.5")
	contains(t, waiting.stderr(), "after waiting")

	run := s.runs()[1]
	if run.Took > time.Second || run.Waited < time.Second {
		t.Errorf("took %v and waited %v", run.Took, run.Waited)
	}
	next := s.baton("sleep", "0.1").stderr
	contains(t, next, "last time 0.")
	contains(t, next, "median of 1 earlier: 0.")
	contains(t, s.baton("impact", "2").stdout, "0.1s")
}

func TestDifferentQueuesRunTogetherAndSaySo(t *testing.T) {
	s := newSandbox(t)
	s.script("bin/npm", "#!/bin/sh\nread line < gate\n")
	gate := filepath.Join(s.repo, "gate")
	check(t, syscall.Mkfifo(gate, 0o600))
	web := s.start("npm", "run", "build")
	s.awaitState(web, queue.Running)
	build := s.baton("dotnet", "build")
	lacks(t, build.stderr, "waiting")
	recipe := s.start("true")
	s.awaitState(recipe, queue.Waiting)
	check(t, os.WriteFile(gate, []byte("go\n"), 0o600))
	equal(t, "exit code", web.wait(), 0)
	equal(t, "exit code", recipe.wait(), 0)

	busy := map[string]string{}
	for _, r := range s.runs() {
		busy[r.Command] = r.Busy.V
	}
	equal(t, "busy queues", busy, map[string]string{"dotnet build": "npm", "npm run build": "dotnet", "true": ""})
	contains(t, s.baton("dotnet", "build").stderr, "(another run was busy: not comparable)")
	contains(t, s.baton("history").stdout, "BUSY")
}

func TestQueueOption(t *testing.T) {
	s := newSandbox(t)
	recipe := s.start("--queue", "npm", "sleep", "2")
	s.awaitState(recipe, queue.Running)
	lacks(t, s.baton("dotnet", "build").stderr, "waiting")
}

func TestKilledBaton(t *testing.T) {
	s := newSandbox(t)
	s.realProcesses()
	first := s.start("sh", "-c", "sleep 2; echo first >> log")
	s.awaitState(first, queue.Running)
	check(t, first.Process.Kill())
	first.wait()
	contains(t, s.baton("queue").stdout, "leftover")
	second := s.baton("sh", "-c", "echo second >> log")
	contains(t, second.stderr, "left behind by a killed baton: sh -c 'sleep 2; echo first >> log'")
	equal(t, "log", s.read("repo/log"), "first\nsecond\n")
}

func TestABackgroundCommandQueuesAfterItsRunEnds(t *testing.T) {
	s := newSandbox(t)
	equal(t, "exit code", s.baton("sh", "-c", "(sleep 1; baton echo late) >/dev/null 2>&1 &").code, 0)
	s.eventually("the late command has its own run", func() bool { return slices.Contains(s.commands(), "echo late") })
}

func TestACommandLeftByAKilledBatonKeepsItsTurn(t *testing.T) {
	s := newSandbox(t)
	s.realProcesses()
	p := s.start("sh", "-c", "sleep 1; baton echo inner > inner; echo done > done")
	s.awaitState(p, queue.Running)
	check(t, p.Process.Kill())
	p.wait()
	s.eventually("the command ended", func() bool {
		_, err := os.Stat(filepath.Join(s.repo, "done"))
		return err == nil
	})
	equal(t, "output", s.read("repo/inner"), "inner\n")
	equal(t, "saved runs", len(s.runs()), 0)
}

func TestWaitsForDotnetStartedWithoutBaton(t *testing.T) {
	s := newSandbox(t)
	s.processes("123 1 dotnet build other\n")
	p := s.start("dotnet", "build")
	s.awaitState(p, queue.Next)
	s.eventually("it says what it waits for", func() bool { return strings.Contains(p.stderr(), "without baton") })
	equal(t, "saved runs", len(s.runs()), 0)
	s.processes("")
	equal(t, "exit code", p.wait(), 0)
	contains(t, p.stderr(), "waiting for dotnet started without baton, pid 123: dotnet build other")

	s.processes("123 1 dotnet build other\n")
	s.script("bin/npm", "#!/bin/sh\n")
	lacks(t, s.baton("npm", "test").stderr, "waiting")
}

func TestEstimatePrefersTheSamePowerSource(t *testing.T) {
	s := newSandbox(t)
	s.realProcesses()
	s.earlierRunOn("mains", "sleep 9", 100*time.Second)
	s.earlierRunOn("battery", "sleep 9", 500*time.Second)
	for source, want := range map[string]string{"AC": "~1m40s (earlier runs)", "Battery": "~8m20s (earlier runs)"} {
		s.power(source)
		p := s.start("sleep", "9")
		s.awaitState(p, queue.Running)
		contains(t, s.baton("queue").stdout, want)
		check(t, p.Process.Signal(syscall.SIGTERM))
		p.wait()
	}
}

func TestPrintQueueEstimatesPerQueue(t *testing.T) {
	for _, c := range []struct {
		runningFor time.Duration
		want       []string
	}{
		{0, []string{"a -", "b ~1m00s", "c ~0.0s", "d ~2m00s"}},
		{2 * time.Minute, []string{"a -", "b unknown", "c ~0.0s", "d unknown"}},
	} {
		now := time.Now()
		ticket := func(state queue.State, lane queue.Lane, command string) queue.Ticket {
			return queue.Ticket{State: state, Lane: lane, Command: command, Limit: queue.DefaultLimit, Since: now,
				Expected: time.Minute, Source: "x"}
		}
		running := ticket(queue.Running, queue.Dotnet, "a")
		running.Since = now.Add(-c.runningFor)
		var out strings.Builder
		check(t, printQueue(&out, []queue.Ticket{
			running, ticket(queue.Waiting, queue.Dotnet, "b"),
			ticket(queue.Waiting, queue.NPM, "c"), ticket(queue.Waiting, queue.Alone, "d"),
		}, now))
		var starts []string
		for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n")[1:] {
			fields := strings.Fields(line)
			starts = append(starts, fmt.Sprint(fields[7], " ", fields[6]))
		}
		if !slices.Equal(starts, c.want) {
			t.Errorf("running for %v: got %q, want %q in:\n%s", c.runningFor, starts, c.want, out.String())
		}
	}
}
