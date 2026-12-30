package process

import (
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

type Process struct {
	PID    int
	Parent int
	Args   string
}

// Identity tells a process apart from a later one that got the same PID.
type Identity struct {
	PID     int    `json:"pid"`
	Started string `json:"started"`
}

// These stay alive between builds on purpose, so they are neither waited for nor stopped.
var buildServer = regexp.MustCompile(`(?i)nodemode|VBCSCompiler`)

func ListWithoutBuildServers() ([]Process, error) {
	out, err := exec.Command("ps", "-Ao", "pid=,ppid=,args=").Output()
	if err != nil {
		return nil, fmt.Errorf("list processes: %w", err)
	}
	return parse(string(out)), nil
}

func parse(listing string) []Process {
	var processes []Process
	for line := range strings.Lines(listing) {
		pid, rest, _ := strings.Cut(strings.TrimSpace(line), " ")
		parent, args, found := strings.Cut(strings.TrimSpace(rest), " ")
		p, err := strconv.Atoi(pid)
		pp, parentErr := strconv.Atoi(parent)
		if !found || err != nil || parentErr != nil || buildServer.MatchString(args) {
			continue
		}
		processes = append(processes, Process{PID: p, Parent: pp, Args: strings.TrimSpace(args)})
	}
	return processes
}

func tree(processes []Process, root int) []int {
	pids := []int{root}
	for i := 0; i < len(pids); i++ {
		for _, p := range processes {
			if p.Parent == pids[i] {
				pids = append(pids, p.PID)
			}
		}
	}
	return pids
}

func WithoutTrees(processes []Process, roots []int) []Process {
	var started []int
	for _, root := range roots {
		started = append(started, tree(processes, root)...)
	}
	return slices.DeleteFunc(slices.Clone(processes), func(p Process) bool { return slices.Contains(started, p.PID) })
}

var ErrEnded = errors.New("the process has ended")

func Identify(pid int) (Identity, error) {
	cmd := exec.Command("ps", "-o", "lstart=", "-p", strconv.Itoa(pid))
	// The start time is compared as text, so it must not depend on the caller's language or time zone.
	cmd.Env = append(cmd.Environ(), "LC_ALL=C", "TZ=UTC")
	out, err := cmd.Output()
	if err != nil {
		if !exists(pid) {
			err = ErrEnded
		}
		return Identity{}, fmt.Errorf("find process %d: %w", pid, err)
	}
	return Identity{PID: pid, Started: strings.TrimSpace(string(out))}, nil
}

func (id Identity) Alive() bool {
	if !exists(id.PID) {
		return false
	}
	now, err := Identify(id.PID)
	return err == nil && now == id
}

func exists(pid int) bool {
	return !errors.Is(syscall.Kill(pid, 0), syscall.ESRCH)
}

func waitUntilGone(pids []int, limit time.Duration) {
	deadline := time.Now().Add(limit)
	for _, pid := range pids {
		for exists(pid) && time.Now().Before(deadline) {
			time.Sleep(50 * time.Millisecond)
		}
	}
}
