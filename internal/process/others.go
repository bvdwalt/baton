package process

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
)

const (
	// ps on macOS counts CPU time in hundredths of a second, so a shorter time says little.
	shortestWindow    = time.Second
	unnamed           = "unnamed"
	roundsToZeroBelow = 0.05
)

type Others struct {
	started time.Time
	checked time.Time
	cpu     CPUTimes
	own     map[int]bool
	used    map[string]time.Duration
	peak    float64
}

func StartOthers(now time.Time, m Measurement) *Others {
	o := &Others{started: now, checked: now, cpu: m.Others, own: map[int]bool{}, used: map[string]time.Duration{}}
	o.remember(m.Own)
	return o
}

func (o *Others) remember(own CPUTimes) {
	for pid := range own {
		o.own[pid] = true
	}
}

func (o *Others) Add(now time.Time, m Measurement) { o.add(now, m, true) }

// Finish is Add for when the command has ended. A process it left behind then looks like any other new process, so
// new ones do not count.
func (o *Others) Finish(now time.Time, m Measurement) { o.add(now, m, false) }

func (o *Others) add(now time.Time, m Measurement, countNew bool) {
	o.remember(m.Own)
	var sum time.Duration
	for pid, total := range m.Others {
		before, known := o.cpu[pid]
		if total < before {
			before, known = 0, false
		}
		if o.own[pid] || !known && !countNew {
			continue
		}
		sum += total - before
		o.used[cmp.Or(m.ProgramNames[pid], unnamed)] += total - before
	}
	if window := now.Sub(o.checked); window >= shortestWindow {
		o.peak = max(o.peak, cores(sum, window))
	}
	o.checked, o.cpu = now, m.Others
}

func cores(used, window time.Duration) float64 { return used.Seconds() / window.Seconds() }

func (o *Others) Cores() (average, peak float64, known bool) {
	window := o.checked.Sub(o.started)
	if window < shortestWindow {
		return 0, 0, false
	}
	var sum time.Duration
	for _, used := range o.used {
		sum += used
	}
	average = cores(sum, window)
	return average, max(average, o.peak), true
}

func (o *Others) Top(limit int) string {
	window := o.checked.Sub(o.started)
	names := slices.SortedFunc(maps.Keys(o.used), func(a, b string) int {
		return cmp.Or(cmp.Compare(o.used[b], o.used[a]), cmp.Compare(a, b))
	})
	var top []string
	for _, name := range names[:min(limit, len(names))] {
		if average := cores(o.used[name], window); average >= roundsToZeroBelow {
			top = append(top, fmt.Sprintf("%s %.1f", name, average))
		}
	}
	return strings.Join(top, ", ")
}
