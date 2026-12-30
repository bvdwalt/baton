package dotnet

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

type Target struct {
	Name  string
	Took  time.Duration
	Calls int
}

// Its times are summed over projects that build in parallel.
type Performance struct {
	targets map[string]Target
	tasks   map[string]Target
}

var (
	summaryHeader = regexp.MustCompile(`^\s*(\w+) Performance Summary:`)
	summaryRow    = regexp.MustCompile(`^\s*(\d+) ms\s+(\S+)\s+(\d+) calls`)
)

type PerformanceLog struct {
	Command    []string
	usesBinary bool
	binary     string
	summary    string
}

func LogPerformance(command []string, folder, temporary string) PerformanceLog {
	log := PerformanceLog{
		Command: command,
		binary:  filepath.Join(temporary, "performance.binlog"),
		summary: filepath.Join(temporary, "performance.log"),
	}
	runsDLL := slices.ContainsFunc(command, func(arg string) bool { return strings.HasSuffix(arg, ".dll") })
	if len(command) < 2 || !Is(command) || !slices.Contains(msbuildVerbs, command[1]) || runsDLL {
		return log
	}
	option := writeSummary(log.summary)
	if command[1] == "test" && usesTestingPlatform(folder) {
		if writesBinaryLog(command) {
			return log
		}
		log.usesBinary = true
		// Adding ProjectImports=None makes .NET SDK 10.0.405 leave the build out of the log.
		option = "-bl:" + log.binary
	}
	end := len(command)
	if i := slices.Index(command, "--"); i >= 0 {
		end = i
	}
	log.Command = slices.Insert(slices.Clone(command), end, option)
	return log
}

func writeSummary(file string) string {
	return fmt.Sprintf("-flp9:LogFile=%s;Verbosity=quiet;PerformanceSummary", file)
}

func writesBinaryLog(command []string) bool {
	_, tuning := splitTuning(command)
	return slices.ContainsFunc(tuning, func(o option) bool { return o.name == "bl" || o.name == "binarylogger" })
}

func (l PerformanceLog) WrittenByBuild() string {
	if l.usesBinary {
		return l.binary
	}
	return l.summary
}

func (l PerformanceLog) SummarizeBinaryLog(dotnetPath string, env []string) error {
	if !l.usesBinary {
		return nil
	}
	if _, err := os.Stat(l.binary); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	cmd := exec.Command(dotnetPath, "msbuild", l.binary, "-noConsoleLogger", "-nologo", writeSummary(l.summary))
	cmd.Env = env
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("convert the binary log: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (l PerformanceLog) Read() (Performance, error) {
	text, err := os.ReadFile(l.summary)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return Performance{}, err
	}
	return parsePerformance(string(text)), nil
}

func parsePerformance(text string) Performance {
	result := Performance{targets: map[string]Target{}, tasks: map[string]Target{}}
	sections := map[string]map[string]Target{"Target": result.targets, "Task": result.tasks}
	var section map[string]Target
	for line := range strings.Lines(text) {
		if header := summaryHeader.FindStringSubmatch(line); header != nil {
			section = sections[header[1]]
			continue
		}
		row := summaryRow.FindStringSubmatch(line)
		if section == nil || row == nil {
			continue
		}
		ms, msErr := strconv.Atoi(row[1])
		calls, callsErr := strconv.Atoi(row[3])
		if msErr != nil || callsErr != nil {
			continue
		}
		t := section[row[2]]
		section[row[2]] = Target{row[2], t.Took + time.Duration(ms)*time.Millisecond, t.Calls + calls}
	}
	return result
}

// MSBuild counts a CoreCompile call for every project, but a Csc call only for those not up to date.
func (p Performance) Projects() (count int, known bool) {
	t, known := p.targets["CoreCompile"]
	return t.Calls, known
}

func (p Performance) Compiled() int { return p.tasks["Csc"].Calls }

func (p Performance) Testing() (took time.Duration, known bool) {
	t, known := p.targets["VSTest"]
	return t.Took, known
}

func (p Performance) Slowest(limit int) []Target {
	var slowest []Target
	for _, t := range p.targets {
		// This one only waits for other projects, so its time says nothing.
		if t.Name != "ResolveProjectReferences" {
			slowest = append(slowest, t)
		}
	}
	slices.SortFunc(slowest, func(a, b Target) int {
		return cmp.Or(cmp.Compare(b.Took, a.Took), cmp.Compare(a.Name, b.Name))
	})
	return slowest[:min(limit, len(slowest))]
}
