package dotnet

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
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

func WithPerformanceLog(command []string, file string) []string {
	runsDLL := slices.ContainsFunc(command, func(arg string) bool { return strings.HasSuffix(arg, ".dll") })
	if len(command) < 2 || command[0] != Name || !slices.Contains(msbuildVerbs, command[1]) || runsDLL {
		return command
	}
	end := len(command)
	if i := slices.Index(command, "--"); i >= 0 {
		end = i
	}
	return slices.Insert(slices.Clone(command), end,
		fmt.Sprintf("-flp9:LogFile=%s;Verbosity=quiet;PerformanceSummary", file))
}

func ReadPerformance(file string) (Performance, error) {
	text, err := os.ReadFile(file)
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
