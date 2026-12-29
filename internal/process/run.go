package process

import (
	"os"
	"os/exec"
	"os/signal"
	"slices"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const (
	signalExitBase = 128
	stopLimit      = 10 * time.Second
)

type Result struct {
	ExitCode    int
	Interrupted bool
	CPU         time.Duration
}

func InterruptedBy(s os.Signal) Result {
	return Result{ExitCode: signalExitBase + int(s.(syscall.Signal)), Interrupted: true}
}

// A signal that the caller ignores stays ignored, as nohup expects.
func StopSignals() (signals <-chan os.Signal, stop func()) {
	c := make(chan os.Signal, 4)
	for _, s := range []os.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP} {
		if !signal.Ignored(s) {
			signal.Notify(c, s)
		}
	}
	return c, func() { signal.Stop(c) }
}

func Run(cmd *exec.Cmd, signals <-chan os.Signal, started func(pid int)) (Result, error) {
	select {
	case s := <-signals:
		return InterruptedBy(s), nil
	default:
	}
	if err := cmd.Start(); err != nil {
		return Result{}, err
	}
	started(cmd.Process.Pid)
	ended := make(chan struct{})
	go func() {
		// The exit status is read from ProcessState below.
		_ = cmd.Wait()
		close(ended)
	}()

	var received []os.Signal
	var signalled []int
	for running := true; running; {
		select {
		case s := <-signals:
			received = append(received, s)
			signalled = append(signalled, passOn(s, cmd.Process.Pid)...)
		case <-ended:
			running = false
		}
	}
	select {
	case s := <-signals:
		received = append(received, s)
	default:
	}
	waitUntilGone(slices.DeleteFunc(signalled, func(pid int) bool { return pid == cmd.Process.Pid }), stopLimit)

	result := resultOf(cmd.ProcessState)
	if len(received) > 0 {
		// dotnet exits with 0 when it is interrupted, so its own exit code cannot be trusted.
		stopped := InterruptedBy(received[0])
		stopped.CPU = result.CPU
		return stopped, nil
	}
	return result, nil
}

func resultOf(state *os.ProcessState) Result {
	result := Result{ExitCode: state.ExitCode(), CPU: state.UserTime() + state.SystemTime()}
	if status, ok := state.Sys().(syscall.WaitStatus); ok && status.Signaled() {
		result.ExitCode = signalExitBase + int(status.Signal())
		result.Interrupted = true
	}
	return result
}

func passOn(s os.Signal, root int) []int {
	if s == syscall.SIGINT && inTerminalForeground() {
		// Ctrl-C already reached the whole process group, and a second one makes some tools quit without cleaning up.
		return nil
	}
	pids := []int{root}
	if processes, err := ListWithoutBuildServers(); err == nil {
		pids = tree(processes, root)
	}
	for _, pid := range pids {
		_ = syscall.Kill(pid, s.(syscall.Signal))
	}
	return pids
}

func inTerminalForeground() bool {
	terminal, err := os.Open("/dev/tty")
	if err != nil {
		return false
	}
	defer func() { _ = terminal.Close() }()
	group, err := unix.IoctlGetInt(int(terminal.Fd()), unix.TIOCGPGRP)
	return err == nil && group == syscall.Getpgrp()
}
