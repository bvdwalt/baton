package main

import (
	"database/sql"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/jigsmiths/baton/internal/process"
	"github.com/jigsmiths/baton/internal/queue"
	"github.com/jigsmiths/baton/internal/store"
)

// An idle dotnet build still uses a little CPU time, so a run below this share of one core counts as quiet.
const quietShare = 0.03

// Over a single measurement, a short burst of an idle dotnet would look like progress.
const measurementsPerCheck = 3

var (
	stalledAfter    = 5 * time.Minute
	measureInterval = 10 * time.Second
)

type progress struct {
	measurements int
	checked      time.Time
	last         time.Time
	cpu          process.CPUTimes
	logSize      int64
	longest      time.Duration
}

func startProgress(now time.Time) *progress { return &progress{checked: now, last: now} }

func (p *progress) measured(now time.Time, cpu process.CPUTimes, logSize int64) (quiet time.Duration, checked bool) {
	p.measurements++
	if p.measurements%measurementsPerCheck != 0 {
		return 0, false
	}
	return p.check(now, cpu, logSize), true
}

func (p *progress) check(now time.Time, cpu process.CPUTimes, logSize int64) (quiet time.Duration) {
	enough := time.Duration(quietShare * float64(now.Sub(p.checked)))
	if used, started := cpu.Since(p.cpu); used > enough || started || logSize != p.logSize {
		p.last = now
	}
	p.checked, p.cpu, p.logSize = now, cpu, logSize
	quiet = now.Sub(p.last)
	p.longest = max(p.longest, quiet)
	return quiet
}

type runWatch struct {
	place   *queue.Place
	lane    queue.Lane
	log     string
	folder  string
	ended   chan struct{}
	running sync.WaitGroup
	quiet   sql.Null[time.Duration]
	others  *process.Others
	load    sql.Null[float64]
	swap    sql.Null[float64]
}

func newRunWatch(place *queue.Place, lane queue.Lane, log, folder string) *runWatch {
	return &runWatch{place: place, lane: lane, log: log, folder: folder, ended: make(chan struct{})}
}

func (w *runWatch) start(pid int) {
	w.running.Go(func() { w.check(pid) })
}

func (w *runWatch) stop(r *store.Run) {
	close(w.ended)
	w.running.Wait()
	r.LongestQuiet, r.LoadPeak, r.SwapPeakMB = w.quiet, w.load, w.swap
	if w.others == nil {
		return
	}
	average, peak, known := w.others.Cores()
	if !known {
		return
	}
	r.OtherCores = sql.Null[float64]{V: average, Valid: true}
	r.OtherCoresPeak = sql.Null[float64]{V: peak, Valid: true}
	r.OtherPrograms = sql.Null[string]{V: w.others.Top(shownPrograms), Valid: true}
}

func (w *runWatch) measurePressure() {
	w.load = higher(w.load, load())
	w.swap = higher(w.swap, swapMB())
}

func higher(a, b sql.Null[float64]) sql.Null[float64] {
	if !a.Valid || b.Valid && b.V > a.V {
		return b
	}
	return a
}

func (w *runWatch) check(pid int) {
	interval := time.NewTicker(measureInterval)
	defer interval.Stop()
	mayStartDotnet := w.lane.Conflicts(queue.Dotnet)
	p := startProgress(time.Now())
	stalled, marked, warned := false, false, false
	warnOnce := func(err error) {
		if !warned {
			warned = true
			say("cannot watch this run, will keep trying: %v", err)
		}
	}
	if measured, err := process.MeasureCPU(pid, mayStartDotnet); err != nil {
		warnOnce(err)
	} else {
		w.others = process.StartOthers(time.Now(), measured)
	}
	w.measurePressure()
	for {
		ended := false
		select {
		case <-w.ended:
			ended = true
		case <-interval.C:
		}
		measured, err := process.MeasureCPU(pid, mayStartDotnet)
		w.measurePressure()
		switch {
		case err != nil:
			warnOnce(err)
		case w.others == nil:
			w.others = process.StartOthers(time.Now(), measured)
		case ended:
			w.others.Finish(time.Now(), measured)
		default:
			w.others.Add(time.Now(), measured)
		}
		if ended {
			return
		}
		if err != nil {
			continue
		}
		overlapped, err := w.place.OverlappedInLane()
		if err != nil {
			warnOnce(err)
			continue
		}
		cpu := measured.Own
		if overlapped {
			cpu = measured.Started
		}
		quiet, checked := p.measured(time.Now(), cpu, fileSize(w.log))
		if !checked {
			continue
		}
		w.quiet = sql.Null[time.Duration]{V: p.longest, Valid: true}

		if quiet >= stalledAfter && !stalled {
			say("no progress for %s. %s", duration(quiet), stalledAdvice(os.Getpid(), w.folder))
		}
		stalled = quiet >= stalledAfter
		if stalled == marked {
			continue
		}
		if err := w.mark(stalled, p.last); err != nil {
			warnOnce(err)
			continue
		}
		marked = stalled
	}
}

func (w *runWatch) mark(stalled bool, quietSince time.Time) error {
	if stalled {
		return w.place.Stall(quietSince)
	}
	return w.place.Resume()
}

func stalledAdvice(pid int, folder string) string {
	return fmt.Sprintf("Process %d in %s uses almost no CPU time. It may be stuck or waiting for a download, a "+
		"container or input. To stop it: kill %d", pid, folder, pid)
}

func fileSize(path string) int64 {
	info, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return info.Size()
}
