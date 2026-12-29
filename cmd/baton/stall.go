package main

import (
	"database/sql"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/jigsmiths/baton/internal/process"
	"github.com/jigsmiths/baton/internal/queue"
)

// An idle dotnet build still uses a little CPU time, so a run below this share of one core counts as quiet.
const quietShare = 0.03

var (
	stalledAfter  = 5 * time.Minute
	stallInterval = 30 * time.Second
)

type progress struct {
	checked time.Time
	last    time.Time
	cpu     process.CPUTimes
	logSize int64
	longest time.Duration
}

func startProgress(now time.Time) *progress { return &progress{checked: now, last: now} }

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

type stallWatch struct {
	place   *queue.Place
	lane    queue.Lane
	log     string
	folder  string
	ended   chan struct{}
	running sync.WaitGroup
	quiet   sql.Null[time.Duration]
}

func newStallWatch(place *queue.Place, lane queue.Lane, log, folder string) *stallWatch {
	return &stallWatch{place: place, lane: lane, log: log, folder: folder, ended: make(chan struct{})}
}

func (w *stallWatch) start(pid int) {
	w.running.Go(func() {
		if err := w.check(pid); err != nil {
			say("cannot check whether this run makes progress: %v", err)
		}
	})
}

func (w *stallWatch) stop() (longestQuiet sql.Null[time.Duration]) {
	close(w.ended)
	w.running.Wait()
	return w.quiet
}

func (w *stallWatch) check(pid int) error {
	interval := time.NewTicker(stallInterval)
	defer interval.Stop()
	mayStartDotnet := w.lane.Conflicts(queue.Dotnet)
	p := startProgress(time.Now())
	stalled := false
	for {
		select {
		case <-w.ended:
			return nil
		case <-interval.C:
		}
		cpu, err := process.MeasureCPU(pid, mayStartDotnet)
		if err != nil {
			return err
		}
		quiet := p.check(time.Now(), cpu, fileSize(w.log))
		w.quiet = sql.Null[time.Duration]{V: p.longest, Valid: true}

		switch {
		case quiet >= stalledAfter && !stalled:
			stalled = true
			say("no progress for %s. %s", duration(quiet), stalledAdvice(os.Getpid(), w.folder))
			err = w.place.Stall(p.last)
		case quiet < stalledAfter && stalled:
			stalled = false
			err = w.place.Resume()
		}
		if err != nil {
			return err
		}
	}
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
