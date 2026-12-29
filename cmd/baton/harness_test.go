package main

import (
	"bytes"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/jigsmiths/baton/internal/db"
	"github.com/jigsmiths/baton/internal/queue"
	"github.com/jigsmiths/baton/internal/store"
)

const (
	actAsBaton           = "BATON_TEST_MAIN"
	stalledAfterVariable = "BATON_TEST_STALLED_AFTER"
	patience             = 20 * time.Second
)

// The tests start this test binary as baton, so the race detector also sees what the commands do.
func TestMain(m *testing.M) {
	if os.Getenv(actAsBaton) != "" {
		if limit, err := time.ParseDuration(os.Getenv(stalledAfterVariable)); err == nil {
			stalledAfter, measureInterval = limit, limit/10
		}
		main()
		return
	}
	if signal.Ignored(syscall.SIGINT) {
		// A shell starts background jobs that way, and baton would inherit it.
		signal.Notify(make(chan os.Signal, 1), syscall.SIGINT)
	}
	os.Exit(m.Run())
}

const fakeDotnet = `#!/bin/sh
for a in "$@"; do case "$a" in -flp9:LogFile=*) f=${a#-flp9:LogFile=}; f=${f%%;*};; esac; done
echo "fake VERSION $*"
[ -n "$FAKE_SLEEP" ] && { trap 'exit 0' INT TERM; sleep "$FAKE_SLEEP" & wait $!; }
[ -n "$f" ] && cat > "$f" <<END
Target Performance Summary:
  2000 ms  VSTest  1 calls
  50 ms  CoreCompile  31 calls

Task Performance Summary:
  9 ms  Csc  2 calls
END
exit ${FAKE_EXIT:-0}
`

type sandbox struct {
	t     *testing.T
	dir   string
	repo  string
	state string
	vars  []string
}

func newSandbox(t *testing.T) *sandbox {
	t.Helper()
	t.Parallel()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	check(t, err)
	s := &sandbox{t: t, dir: dir, repo: filepath.Join(dir, "repo"), state: filepath.Join(dir, "state")}
	check(t, exec.Command("git", "init", "-q", s.repo).Run())

	self, err := os.Executable()
	check(t, err)
	bin := filepath.Join(dir, "bin")
	check(t, os.Mkdir(bin, 0o755))
	for _, name := range []string{"baton", shortName} {
		check(t, os.Symlink(self, filepath.Join(bin, name)))
	}
	s.installSDK("99.0", "bin")
	s.processes("")
	s.power("AC")
	s.vars = []string{actAsBaton + "=1", "HOME=" + dir, "BATON_HOME=" + s.state,
		"PATH=" + bin + string(os.PathListSeparator) + os.Getenv("PATH")}
	return s
}

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func (s *sandbox) script(path, text string) {
	s.t.Helper()
	check(s.t, os.MkdirAll(filepath.Dir(filepath.Join(s.dir, path)), 0o755))
	check(s.t, os.WriteFile(filepath.Join(s.dir, path), []byte(text), 0o755))
}

func (s *sandbox) read(path string) string {
	s.t.Helper()
	text, err := os.ReadFile(filepath.Join(s.dir, path))
	check(s.t, err)
	return string(text)
}

func (s *sandbox) installSDK(version, folder string) {
	s.t.Helper()
	check(s.t, os.MkdirAll(filepath.Join(s.dir, folder, "sdk", version+".100"), 0o755))
	s.script(filepath.Join(folder, "dotnet"), strings.ReplaceAll(fakeDotnet, "VERSION", version))
}

func (s *sandbox) processes(listing string) {
	s.t.Helper()
	s.script("processes", listing)
	s.script("bin/ps", "#!/bin/sh\ncat '"+s.dir+"/processes'\n")
}

func (s *sandbox) realProcesses() {
	s.t.Helper()
	s.script("bin/ps", "#!/bin/sh\n/bin/ps \"$@\" | grep -vE 'dotnet [a-z]|node[mM]ode|VBCSCompiler'\n")
}

func (s *sandbox) power(source string) {
	s.t.Helper()
	s.script("power", source)
	s.script("bin/pmset", "#!/bin/sh\necho \"Now drawing from '$(cat '"+s.dir+"/power') Power'\"\n")
}

func (s *sandbox) command(name string, args ...string) *exec.Cmd {
	cmd := exec.Command(filepath.Join(s.dir, "bin", name), args...)
	cmd.Dir = s.repo
	cmd.Env = append(cmd.Environ(), s.vars...)
	// Without a terminal, baton cannot mistake a test's SIGINT for Ctrl-C.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return cmd
}

type outcome struct {
	stdout string
	stderr string
	code   int
}

func (s *sandbox) runAs(name string, args ...string) outcome {
	s.t.Helper()
	cmd := s.command(name, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		s.t.Fatal(err)
	}
	return outcome{stdout.String(), stderr.String(), cmd.ProcessState.ExitCode()}
}

func (s *sandbox) baton(args ...string) outcome {
	s.t.Helper()
	return s.runAs("baton", args...)
}

type background struct {
	*exec.Cmd
	s     *sandbox
	log   *os.File
	ended chan struct{}
}

func (b *background) stderr() string {
	b.s.t.Helper()
	text, err := os.ReadFile(b.log.Name())
	check(b.s.t, err)
	return string(text)
}

func (s *sandbox) start(args ...string) *background {
	s.t.Helper()
	// Not a pipe: Wait would then also wait for a command that outlives baton.
	log, err := os.CreateTemp(s.dir, "stderr-")
	check(s.t, err)
	b := &background{Cmd: s.command("baton", args...), s: s, log: log, ended: make(chan struct{})}
	b.Stderr = log
	check(s.t, b.Start())
	check(s.t, log.Close())
	go func() {
		_ = b.Wait()
		close(b.ended)
	}()
	s.t.Cleanup(func() {
		_ = b.Process.Kill()
		<-b.ended
	})
	return b
}

func (b *background) wait() int {
	b.s.t.Helper()
	select {
	case <-b.ended:
		return b.ProcessState.ExitCode()
	case <-time.After(patience):
		b.s.t.Fatalf("%v did not end", b.Args)
		return 0
	}
}

func (s *sandbox) eventually(what string, done func() bool) {
	s.t.Helper()
	for deadline := time.Now().Add(patience); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if done() {
			return
		}
	}
	s.t.Fatalf("never happened: %s", what)
}

func (s *sandbox) awaitState(b *background, state queue.State) {
	s.t.Helper()
	s.eventually(fmt.Sprintf("%v is %s", b.Args[1:], state), func() bool {
		q, err := queue.Open(s.state)
		check(s.t, err)
		tickets, err := q.Tickets()
		check(s.t, err)
		for _, ticket := range tickets {
			if ticket.PID == b.Process.Pid && ticket.State == state {
				return state == queue.Waiting || state == queue.Next || len(ticket.Started) > 0
			}
		}
		return false
	})
}

func (s *sandbox) history(use func(*store.Store)) {
	s.t.Helper()
	conn, err := db.Connect(filepath.Join(s.state, "runs.db"))
	check(s.t, err)
	defer func() { check(s.t, conn.Close()) }()
	use(store.New(conn))
}

func (s *sandbox) runs() []store.Run {
	s.t.Helper()
	var runs []store.Run
	s.history(func(h *store.Store) {
		latest, err := h.Latest(1000)
		check(s.t, err)
		for _, r := range latest {
			runs = append([]store.Run{r}, runs...)
		}
	})
	return runs
}

func (s *sandbox) commands() []string {
	s.t.Helper()
	var commands []string
	for _, r := range s.runs() {
		commands = append(commands, r.Command)
	}
	return commands
}

func (s *sandbox) earlierRun(command string, took time.Duration) {
	s.t.Helper()
	s.earlierRunOn("mains", command, took)
}

func (s *sandbox) earlierRunOn(power, command string, took time.Duration) {
	s.t.Helper()
	s.history(func(h *store.Store) {
		_, err := h.Save(store.Run{ProjectFolder: s.repo, Key: command, Command: command, Took: took,
			Waited: time.Hour, Power: sql.Null[string]{V: power, Valid: true}}, nil)
		check(s.t, err)
	})
}

func alive(pid int) bool { return syscall.Kill(pid, 0) == nil }

func contains(t *testing.T, text, want string) {
	t.Helper()
	if !strings.Contains(text, want) {
		t.Errorf("%q is not in:\n%s", want, text)
	}
}

func lacks(t *testing.T, text, unwanted string) {
	t.Helper()
	if strings.Contains(text, unwanted) {
		t.Errorf("%q is in:\n%s", unwanted, text)
	}
}

func equal[T any](t *testing.T, what string, got, want T) {
	t.Helper()
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("%s: got %v, want %v", what, got, want)
	}
}
