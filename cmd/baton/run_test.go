package main

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/jigsmiths/baton/internal/queue"
)

func TestOutputExitCodeAndMetrics(t *testing.T) {
	s := newSandbox(t)
	s.vars = append(s.vars, "FAKE_EXIT=3")
	check(t, os.WriteFile(filepath.Join(s.repo, "new"), nil, 0o644))
	r := s.baton("dotnet", "test", "X.csproj", "--filter", "A|B")
	equal(t, "exit code", r.code, 3)
	contains(t, r.stdout, "fake 99.0 test X.csproj --filter A|B")
	contains(t, r.stderr, "run 1 took 0.")
	contains(t, r.stderr, "(2.0s of it running tests), compiled 2/31 projects, exit code 3")
	run := s.runs()[0]
	equal(t, "command", run.Command, "dotnet test X.csproj --filter 'A|B'")
	equal(t, "queue", run.Queue.V, "dotnet")
	equal(t, "changed files", run.Dirty, 1)
	equal(t, "interrupted", run.Interrupted, false)
	equal(t, "load is known", run.Load.Valid, true)
}

func TestShortNameRunsDotnet(t *testing.T) {
	s := newSandbox(t)
	contains(t, s.runAs("dn", "build", "X").stdout, "fake 99.0 build X")
	contains(t, s.runAs("dn", "--", "echo", "hi").stdout, "hi")
	contains(t, s.runAs("dn", "--version").stdout, "fake 99.0 --version")
	contains(t, s.runAs("dn", "history").stdout, "dotnet build X")
	contains(t, s.runAs("dn", "--help").stdout, "Called as 'dn'")
	equal(t, "commands", s.commands(), []string{"dotnet build X", "echo hi"})
}

func TestDoubleDashRunsACommandNamedLikeAReport(t *testing.T) {
	s := newSandbox(t)
	s.script("bin/show", "#!/bin/sh\necho \"shown $1\"\n")
	contains(t, s.baton("--", "show", "7").stdout, "shown 7")
	equal(t, "commands", s.commands(), []string{"show 7"})
}

func TestWrongUse(t *testing.T) {
	s := newSandbox(t)
	for _, args := range [][]string{
		{"--"}, {"--try"}, {"--times", "0", "true"}, {"--queue", "A B", "true"}, {"show"}, {"show", "x"}, {"diff", "1"},
		{"--a", "one=x", "true"}, {"--a", "one", "--b", "two", "true"}, {"--a", "x=", "--b", "x=", "true"},
		{"--a", "x=", "--b", "y=", "--try", "z", "true"}, {"--a", "x=", "--b", "y=", "--queue", "npm", "true"},
	} {
		equal(t, strings.Join(args, " "), s.baton(args...).code, usageExit)
	}
	equal(t, "a missing run", s.baton("show", "99").code, 1)
	missing := s.baton("no-such-command")
	equal(t, "a missing command", missing.code, notFoundExit)
	contains(t, missing.stderr, "command not found: no-such-command")
	equal(t, "saved runs", len(s.runs()), 0)
}

func TestInterruptedRunIsNotASuccess(t *testing.T) {
	for name, send := range map[string]func(pid int) error{
		"ctrl-c": func(pid int) error { return syscall.Kill(-pid, syscall.SIGINT) },
		"int":    func(pid int) error { return syscall.Kill(pid, syscall.SIGINT) },
		"term":   func(pid int) error { return syscall.Kill(pid, syscall.SIGTERM) },
		"hup":    func(pid int) error { return syscall.Kill(pid, syscall.SIGHUP) },
	} {
		t.Run(name, func(t *testing.T) {
			s := newSandbox(t)
			s.realProcesses()
			p := s.start("sh", "-c", "trap 'exit 0' INT TERM HUP; while :; do sleep 0.1; done")
			s.awaitState(p, queue.Running)
			begin := time.Now()
			check(t, send(p.Process.Pid))
			code := p.wait()
			if code <= 128 || time.Since(begin) > 10*time.Second {
				t.Errorf("exit code %d after %v", code, time.Since(begin))
			}
			run := s.runs()[0]
			equal(t, "saved exit code", run.ExitCode, code)
			equal(t, "interrupted", run.Interrupted, true)
			contains(t, s.baton("impact", "1").stdout, "no successful runs")
		})
	}
}

func TestIgnoredSignalsStayIgnored(t *testing.T) {
	s := newSandbox(t)
	cmd := s.command("baton")
	script := "trap '' HUP; '" + cmd.Path + "' sh -c 'echo $$ > started; sleep 1; echo done > finished'"
	cmd.Path, cmd.Args = "/bin/sh", []string{"sh", "-c", script}
	check(t, cmd.Start())
	s.eventually("the command started", func() bool {
		_, err := os.Stat(filepath.Join(s.repo, "started"))
		return err == nil
	})
	check(t, syscall.Kill(-cmd.Process.Pid, syscall.SIGHUP))
	check(t, cmd.Wait())
	equal(t, "output", s.read("repo/finished"), "done\n")
}

func TestKillReachesEveryProcessExceptBuildServers(t *testing.T) {
	s := newSandbox(t)
	s.realProcesses()
	s.script("VBCSCompiler", "#!/bin/sh\necho $$ > server; while :; do sleep 0.2; done\n")
	p := s.start("sh", "-c", s.dir+"/VBCSCompiler >/dev/null 2>&1 & sh -c 'echo $$ > deep; sleep 30; true'; true")
	pid := func(name string) (pid int) {
		s.eventually(name+" started", func() bool {
			text, _ := os.ReadFile(filepath.Join(s.repo, name))
			var err error
			pid, err = strconv.Atoi(strings.TrimSpace(string(text)))
			return err == nil
		})
		return pid
	}
	deep, server := pid("deep"), pid("server")
	defer func() { _ = syscall.Kill(server, syscall.SIGKILL) }()
	s.awaitState(p, queue.Running)
	check(t, p.Process.Signal(syscall.SIGTERM))
	equal(t, "exit code", p.wait(), 143)
	equal(t, "deep process is alive", alive(deep), false)
	equal(t, "build server is alive", alive(server), true)
}

func TestKillStopsTheBeforeCommand(t *testing.T) {
	s := newSandbox(t)
	s.realProcesses()
	p := s.start("--before", "echo $$ > pid; sleep 30; true", "true")
	s.awaitState(p, queue.Preparing)
	check(t, p.Process.Signal(syscall.SIGTERM))
	equal(t, "exit code", p.wait(), 143)
	pid, err := strconv.Atoi(strings.TrimSpace(s.read("repo/pid")))
	check(t, err)
	equal(t, "the --before command is alive", alive(pid), false)
	equal(t, "saved runs", len(s.runs()), 0)
}

func TestBeforeRunsEachTimeAndCanFail(t *testing.T) {
	s := newSandbox(t)
	s.baton("--before", "echo x >> n", "--times", "2", "dotnet", "build")
	equal(t, "output", s.read("repo/n"), "x\nx\n")
	equal(t, "exit code", s.baton("--before", "exit 4", "dotnet", "build").code, 4)
	equal(t, "saved runs", len(s.runs()), 2)
}

func TestNestedRuns(t *testing.T) {
	s := newSandbox(t)
	contains(t, s.baton("sh", "-c", "baton dotnet build inner").stdout, "build inner")
	equal(t, "commands", s.commands(), []string{"sh -c 'baton dotnet build inner'"})

	s.script("bin/npm", "#!/bin/sh\nexec baton \"$@\"\n")
	s.script("bin/npx", "#!/bin/sh\necho \"npx $1\"\n")
	contains(t, s.baton("npm", "npx", "inner").stdout, "npx inner")
	refused := s.baton("npm", "dotnet", "build")
	contains(t, refused.stderr, `inside the queue "npm" but needs "dotnet"`)
	equal(t, "exit code", refused.code, 1)
	equal(t, "in a queue that covers it", s.baton("--queue", "alone", "npm", "dotnet", "build").code, 0)
}

func TestRunsThatSkipTheQueueRefuseOptionsTheyWouldIgnore(t *testing.T) {
	s := newSandbox(t)
	outside := s.vars
	for _, given := range [][]string{
		{"--try", "x"}, {"--times", "2"}, {"--before", "true"}, {"--a", "x=", "--b", "y="},
	} {
		for _, c := range []struct {
			vars    []string
			command []string
		}{
			{append(slices.Clone(outside), activeLaneVariable+"=alone"), []string{"echo", "ran"}},
			{outside, []string{"dotnet", "run"}},
			{outside, []string{"dotnet", "watch"}},
		} {
			s.vars = c.vars
			args := slices.Concat(given, c.command)
			r := s.baton(args...)
			equal(t, strings.Join(args, " "), r.code, usageExit)
			equal(t, "output", r.stdout, "")
			contains(t, r.stderr, "takes no --try, --times, --before, --a or --b")
		}
	}
	s.vars = outside
	contains(t, s.baton("--queue", "dotnet", "dotnet", "run").stdout, "fake 99.0 run")
}

func TestSDKFromGlobalJSON(t *testing.T) {
	s := newSandbox(t)
	s.installSDK("98.0", ".dotnet")
	s.script("repo/global.json", `{ "sdk": { "version": "98.0.100" } }`)
	contains(t, s.baton("dotnet", "build").stdout, "fake 98.0")
	contains(t, s.baton("sh", "-c", "dotnet x").stdout, "fake 98.0")
	contains(t, s.baton("dotnet", "--version").stdout, "fake 98.0")
	s.script("repo/global.json", `{ "sdk": { "version": "97.0.100" } }`)
	contains(t, s.baton("dotnet", "build").stderr, "no .NET 97.0 SDK found")
}

func TestSDKIsChosenAfterTheVariantSwitch(t *testing.T) {
	s := newSandbox(t)
	s.installSDK("98.0", ".dotnet")
	s.script("98", `{ "sdk": { "version": "98.0.100" } }`)
	s.script("99", `{ "sdk": { "version": "99.0.100" } }`)
	s.script("repo/global.json", s.read("99"))
	r := s.baton("--a", "one=cp ../98 global.json", "--b", "two=cp ../99 global.json", "--times", "1", "dotnet", "build")
	equal(t, "SDKs", regexp.MustCompile(`fake \S+`).FindAllString(r.stdout, -1), []string{"fake 98.0", "fake 99.0"})
}

const fakeTestingPlatform = `#!/bin/sh
for a in "$@"; do case "$a" in
-flp9:*) f=${a#-flp9:LogFile=}; f=${f%%;*};;
-bl:*) echo "$a" >> options; [ -n "$BROKEN_LOG" ] || echo log > "${a#-bl:}";;
esac; done
case "$1" in
test) [ -z "$f" ] || { echo "Unknown option '--flp9'"; exit 5; };;
msbuild) [ "$(cat "$2")" = log ] || exit 1
	printf 'Target Performance Summary:\n  50 ms  CoreCompile  31 calls\nTask Performance Summary:\n  9 ms  Csc  2 calls\n' > "$f";;
esac
`

func TestTestingPlatformRunsKeepTheirBuildDetails(t *testing.T) {
	s := newSandbox(t)
	s.script("bin/dotnet", fakeTestingPlatform)
	s.script("repo/global.json", `{ "test": { "runner": "microsoft.testing.platform" } }`)
	r := s.baton("dotnet", "test", "--project", "X")
	equal(t, "exit code", r.code, 0)
	equal(t, "output", r.stdout, "")
	contains(t, r.stderr, "compiled 2/31 projects")
	contains(t, s.baton("show", "1").stdout, "CoreCompile")

	s.script("repo/options", "")
	lacks(t, s.baton("dotnet", "test", "-bl:mine.binlog").stderr, "cannot read")
	equal(t, "options", s.read("repo/options"), "-bl:mine.binlog\n")

	s.vars = append(s.vars, "BROKEN_LOG=1")
	lacks(t, s.baton("dotnet", "test").stderr, "cannot read")
	equal(t, "saved runs", len(s.runs()), 3)
}

func TestUnreadableBinaryLogIsReported(t *testing.T) {
	s := newSandbox(t)
	s.script("bin/dotnet", "#!/bin/sh\nfor a in \"$@\"; do case \"$a\" in -bl:*) echo x > \"${a#-bl:}\";; esac; done\n"+
		"[ \"$1\" != msbuild ] || { echo 'bad log'; exit 1; }\n")
	s.script("repo/global.json", `{ "test": { "runner": "Microsoft.Testing.Platform" } }`)
	r := s.baton("dotnet", "test")
	contains(t, r.stderr, "cannot read the build timings: convert the binary log: exit status 1: bad log")
	equal(t, "exit code", r.code, 0)
	equal(t, "saved runs", len(s.runs()), 1)
}

func TestUnreadableBuildTimingsAreReported(t *testing.T) {
	s := newSandbox(t)
	s.script("bin/dotnet", "#!/bin/sh\nfor a in \"$@\"; do case \"$a\" in -flp9:LogFile=*) "+
		"f=${a#-flp9:LogFile=}; mkdir \"${f%%;*}\";; esac; done\n")
	r := s.baton("dotnet", "build")
	contains(t, r.stderr, "cannot read the build timings")
	equal(t, "exit code", r.code, 0)
	equal(t, "saved runs", len(s.runs()), 1)
}

func TestUnreadableHistoryKeepsTheExitCode(t *testing.T) {
	s := newSandbox(t)
	s.vars = append(s.vars, "FAKE_EXIT=3")
	s.script("state/runs.db", strings.Repeat("not a database, but long enough to be rejected as one", 20))
	r := s.baton("dotnet", "build")
	equal(t, "exit code", r.code, 3)
	contains(t, r.stderr, "could not save this run")
}
