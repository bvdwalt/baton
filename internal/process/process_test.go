package process

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
	"time"
)

func TestParseSkipsBuildServersAndBrokenLines(t *testing.T) {
	got := parse("  123     1 dotnet build a b\n 9 1 /sdk/dotnet MSBuild.dll /nodemode:1\n8 1 VBCSCompiler.dll\nx y z\n7 1\n")
	if want := []Process{{123, 1, "dotnet build a b"}}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestTreeFindsDeepDescendants(t *testing.T) {
	got := tree([]Process{{4, 3, ""}, {3, 2, ""}, {2, 1, ""}, {5, 1, ""}}, 2)
	if want := []int{2, 3, 4}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestIdentityOfAnotherProcessWithTheSamePID(t *testing.T) {
	me, err := Identify(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	if !me.Alive() {
		t.Error("this process is reported as gone")
	}
	me.Started = "Thu Jan  1 00:00:00 1970"
	if me.Alive() {
		t.Error("a reused PID is reported as the same process")
	}
}

func TestRunReportsExitCodesAndSignals(t *testing.T) {
	for script, want := range map[string]Result{
		"exit 3":        {ExitCode: 3},
		"kill -KILL $$": {ExitCode: 137, Interrupted: true},
	} {
		got, err := Run(exec.Command("sh", "-c", script), nil, func(int) {})
		got.Took, got.CPU = 0, 0
		if err != nil || got != want {
			t.Errorf("%s: got %+v, %v, want %+v", script, got, err, want)
		}
	}
}

func TestRunReportsAFailedWait(t *testing.T) {
	output, closed := io.Pipe()
	if err := output.Close(); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("echo", "x")
	cmd.Stdout = closed
	if got, err := Run(cmd, nil, func(int) {}); !errors.Is(err, io.ErrClosedPipe) {
		t.Errorf("got %+v, %v, want %v", got, err, io.ErrClosedPipe)
	}
}

func TestRunSendsNoSignalToACommandThatEnded(t *testing.T) {
	folder := t.TempDir()
	looked := filepath.Join(folder, "looked")
	if err := os.WriteFile(filepath.Join(folder, "ps"), []byte("#!/bin/sh\ntouch '"+looked+"'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", folder+string(os.PathListSeparator)+os.Getenv("PATH"))
	for range 10 {
		signals := make(chan os.Signal, 1)
		got, err := Run(exec.Command("true"), signals, func(pid int) {
			for exists(pid) {
				time.Sleep(time.Millisecond)
			}
			time.Sleep(20 * time.Millisecond)
			signals <- syscall.SIGTERM
		})
		if err != nil || !got.Interrupted {
			t.Fatalf("got %+v, %v", got, err)
		}
	}
	if _, err := os.Stat(looked); err == nil {
		t.Error("looked for processes to stop after the command ended")
	}
}

func TestRunSeesASignalThatArrivesAfterTheCommandEnded(t *testing.T) {
	signals := make(chan os.Signal, 1)
	got, err := Run(exec.Command("true"), signals, func(pid int) {
		go func() {
			for syscall.Kill(pid, 0) == nil {
				time.Sleep(time.Millisecond)
			}
			time.Sleep(10 * time.Millisecond)
			signals <- syscall.SIGINT
		}()
	})
	if err != nil || got.ExitCode != 130 || !got.Interrupted {
		t.Errorf("got %+v, %v", got, err)
	}
}

func TestRunDoesNotCountTheWaitForALateSignal(t *testing.T) {
	begin := time.Now()
	got, err := Run(exec.Command("true"), nil, func(int) {})
	total := time.Since(begin)
	if err != nil || got.Took <= 0 || total-got.Took < lateSignalLimit {
		t.Errorf("took %v of %v, %v", got.Took, total, err)
	}
}

func TestRunStopsOnASignalEvenIfTheCommandExitsWithZero(t *testing.T) {
	signals := make(chan os.Signal, 1)
	time.AfterFunc(300*time.Millisecond, func() { signals <- syscall.SIGTERM })
	begin := time.Now()
	got, err := Run(exec.Command("sh", "-c", "trap 'exit 0' TERM; sleep 20 & wait"), signals, func(int) {})
	if err != nil || got.ExitCode != 143 || !got.Interrupted {
		t.Errorf("got %+v, %v", got, err)
	}
	if took := time.Since(begin); took > 5*time.Second {
		t.Errorf("stopping took %v", took)
	}
}
