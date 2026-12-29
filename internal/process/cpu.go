package process

import (
	"fmt"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"
)

type CPUTimes map[int]time.Duration

// A build server can belong to an earlier build, so allBuildServers adds those that root did not start.
func MeasureCPU(root int, allBuildServers bool) (CPUTimes, error) {
	cmd := exec.Command("ps", "-Ao", "pid=,ppid=,time=,args=")
	cmd.Env = append(cmd.Environ(), "LC_ALL=C")
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("measure CPU time: %w", err)
	}
	return cpuOf(string(out), root, allBuildServers), nil
}

func cpuOf(listing string, root int, allBuildServers bool) CPUTimes {
	var processes []Process
	all := CPUTimes{}
	for line := range strings.Lines(listing) {
		fields := strings.Fields(line)
		if len(fields) < 4 {
			continue
		}
		pid, err := strconv.Atoi(fields[0])
		parent, parentErr := strconv.Atoi(fields[1])
		used, valid := parseCPUTime(fields[2])
		if err != nil || parentErr != nil || !valid {
			continue
		}
		processes = append(processes, Process{PID: pid, Parent: parent, Args: strings.Join(fields[3:], " ")})
		all[pid] = used
	}

	pids := tree(processes, root)
	if allBuildServers {
		for _, p := range processes {
			if buildServer.MatchString(p.Args) {
				pids = append(pids, p.PID)
			}
		}
	}
	for pid := range all {
		if !slices.Contains(pids, pid) {
			delete(all, pid)
		}
	}
	return all
}

// parseCPUTime reads minutes:seconds.hundredths from macOS and [days-]hours:minutes:seconds from Linux.
func parseCPUTime(text string) (used time.Duration, valid bool) {
	days, clock, found := strings.Cut(text, "-")
	if !found {
		days, clock = "0", text
	}
	d, err := strconv.Atoi(days)
	if err != nil {
		return 0, false
	}
	var seconds float64
	for part := range strings.SplitSeq(clock, ":") {
		value, err := strconv.ParseFloat(part, 64)
		if err != nil {
			return 0, false
		}
		seconds = seconds*60 + value
	}
	return time.Duration(d)*24*time.Hour + time.Duration(seconds*float64(time.Second)), true
}

func (now CPUTimes) Since(earlier CPUTimes) (used time.Duration, started bool) {
	for pid, total := range now {
		before, known := earlier[pid]
		// A process that has used less than before is another one with the same PID.
		if !known || total < before {
			started = true
			before = 0
		}
		used += total - before
	}
	return used, started
}
