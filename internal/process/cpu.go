package process

import (
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"
)

type CPUTimes map[int]time.Duration

type Measurement struct {
	Started      CPUTimes
	Own          CPUTimes
	Others       CPUTimes
	ProgramNames map[int]string
}

// A build server can belong to an earlier build, so allBuildServers adds to Own those that root did not start.
func MeasureCPU(root int, allBuildServers bool) (Measurement, error) {
	listing, err := ps("pid=,ppid=,time=,args=")
	if err != nil {
		return Measurement{}, err
	}
	names, err := ps("pid=,comm=")
	if err != nil {
		return Measurement{}, err
	}
	started, _ := cpuOf(listing, root, false)
	own, others := cpuOf(listing, root, allBuildServers)
	delete(others, os.Getpid())
	return Measurement{Started: started, Own: own, Others: others, ProgramNames: parseNames(names)}, nil
}

func ps(columns string) (string, error) {
	cmd := exec.Command("ps", "-Ao", columns)
	cmd.Env = append(cmd.Environ(), "LC_ALL=C")
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("measure CPU time: %w", err)
	}
	return string(out), nil
}

func parseNames(listing string) map[int]string {
	names := map[int]string{}
	for line := range strings.Lines(listing) {
		id, program, found := strings.Cut(strings.TrimSpace(line), " ")
		pid, err := strconv.Atoi(id)
		if !found || err != nil {
			continue
		}
		names[pid] = strings.TrimSpace(program[strings.LastIndex(program, "/")+1:])
	}
	return names
}

func cpuOf(listing string, root int, allBuildServers bool) (own, others CPUTimes) {
	var processes []Process
	others = CPUTimes{}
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
		others[pid] = used
	}

	pids := tree(processes, root)
	if allBuildServers {
		for _, p := range processes {
			if buildServer.MatchString(p.Args) {
				pids = append(pids, p.PID)
			}
		}
	}
	own = CPUTimes{}
	for pid, used := range others {
		if slices.Contains(pids, pid) {
			own[pid] = used
			delete(others, pid)
		}
	}
	return own, others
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
