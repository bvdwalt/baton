// Package queue lets baton processes take turns. Each holds a lock on its ticket file, which the OS drops if baton is
// killed.
package queue

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"github.com/jigsmiths/baton/internal/process"
)

type State string

const (
	Waiting State = "waiting"
	// Next has its turn, but may still wait for a dotnet command started without baton.
	Next      State = "next"
	Preparing State = "preparing"
	Running   State = "running"
	Stalled   State = "stalled"
	// Leftover is a command that outlived the baton that started it.
	Leftover State = "leftover"
)

type Ticket struct {
	PID        int                `json:"pid"`
	State      State              `json:"state"`
	Lane       Lane               `json:"lane"`
	Command    string             `json:"command"`
	Folder     string             `json:"folder"`
	Checkout   string             `json:"checkout"`
	Limit      int                `json:"limit"`
	Joined     time.Time          `json:"joined"`
	Since      time.Time          `json:"since"`
	QuietSince time.Time          `json:"quiet_since"`
	Expected   time.Duration      `json:"expected"`
	Source     string             `json:"source"`
	Started    []process.Identity `json:"started"`
	Busy       []Lane             `json:"busy"`
}

// before puts the shortest run first, but not ahead of one that has waited longer than the difference.
func (t Ticket) before(other Ticket) bool {
	turn, otherTurn := t.Joined.Add(t.Expected), other.Joined.Add(other.Expected)
	return cmp.Or(turn.Compare(otherTurn), cmp.Compare(t.PID, other.PID)) < 0
}

func (t Ticket) hasTurn() bool { return t.State != Waiting }

func (t Ticket) Excludes(other Ticket) bool {
	if t.Lane != other.Lane || t.Lane == Alone {
		return t.Lane.Conflicts(other.Lane)
	}
	return t.sharesBuildOutput(other)
}

func (t Ticket) sharesBuildOutput(other Ticket) bool {
	return t.Lane == other.Lane && t.Checkout == other.Checkout
}

func (t Ticket) blockers(others []found) []Ticket {
	var blockers, sharing []Ticket
	slots := t.Limit
	for _, other := range others {
		switch {
		case !t.Lane.Conflicts(other.Lane), !other.hasTurn() && !other.before(t):
		case t.Excludes(other.Ticket):
			blockers = append(blockers, other.Ticket)
		case !other.hasTurn() && other.waitsForItsCheckout(others):
		default:
			sharing = append(sharing, other.Ticket)
			slots = min(slots, other.Limit)
		}
	}
	if len(sharing) >= slots {
		blockers = append(blockers, sharing...)
	}
	return blockers
}

func (t Ticket) waitsForItsCheckout(others []found) bool {
	return slices.ContainsFunc(others, func(other found) bool {
		return other.hasTurn() && t.sharesBuildOutput(other.Ticket)
	})
}

type Queue struct{ folder string }

func Open(home string) (*Queue, error) {
	folder, err := filepath.Abs(filepath.Join(home, "queue"))
	if err != nil {
		return nil, fmt.Errorf("open queue: %w", err)
	}
	if err := os.MkdirAll(folder, 0o755); err != nil {
		return nil, fmt.Errorf("open queue: %w", err)
	}
	return &Queue{folder}, nil
}

type Place struct {
	queue *Queue
	file  *os.File
}

func (q *Queue) Join(t Ticket) (place *Place, err error) {
	err = q.locked(func() error {
		file, err := os.CreateTemp(q.folder, "*.json")
		if err != nil {
			return err
		}
		if err := errors.Join(flock(file, syscall.LOCK_EX), write(file, t)); err != nil {
			return errors.Join(err, os.Remove(file.Name()), file.Close())
		}
		place = &Place{q, file}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("join queue: %w", err)
	}
	return place, nil
}

func (p *Place) TicketPath() string { return p.file.Name() }

// HasTurn is also true for a command that outlived its killed baton, because the next run waits for that command.
func HasTurn(ticketPath string) (has bool, err error) {
	q := &Queue{filepath.Dir(ticketPath)}
	err = q.locked(func() error {
		all, err := q.tickets()
		has = slices.ContainsFunc(all, func(f found) bool { return f.path == ticketPath && f.hasTurn() })
		return err
	})
	return has, err
}

// TryTurn reports what is in the way when it is not this run's turn yet.
func (p *Place) TryTurn() (blockers []Ticket, err error) {
	err = p.queue.locked(func() error {
		mine, err := read(p.file)
		if err != nil {
			return err
		}
		others, err := p.others()
		if err != nil {
			return err
		}
		if blockers = mine.blockers(others); len(blockers) > 0 {
			return nil
		}
		mine.State, mine.Since = Next, time.Now()
		return write(p.file, mine)
	})
	return blockers, err
}

func (p *Place) Prepare(expected time.Duration) error {
	return p.update(func(t *Ticket) { t.State, t.Since, t.Expected = Preparing, time.Now(), expected })
}

func (p *Place) Run() error {
	return p.queue.locked(func() error {
		mine, err := read(p.file)
		if err != nil {
			return err
		}
		others, err := p.others()
		if err != nil {
			return err
		}
		mine.State, mine.Since = Running, time.Now()
		for _, other := range others {
			running := other.State == Running || other.State == Stalled
			if !running && other.State != Leftover {
				continue
			}
			mine.addBusy(other.Lane)
			if running {
				other.addBusy(mine.Lane)
				if err := overwrite(other.path, other.Ticket); err != nil {
					return err
				}
			}
		}
		return write(p.file, mine)
	})
}

func (t *Ticket) addBusy(lane Lane) {
	if !slices.Contains(t.Busy, lane) {
		t.Busy = append(t.Busy, lane)
	}
}

func (p *Place) NeighbourPIDs() (pids []int, err error) {
	err = p.queue.locked(func() error {
		mine, err := read(p.file)
		if err != nil {
			return err
		}
		others, err := p.others()
		for _, other := range others {
			if other.Lane != mine.Lane || !other.hasTurn() {
				continue
			}
			pids = append(pids, other.PID)
			for _, command := range other.Started {
				pids = append(pids, command.PID)
			}
		}
		return err
	})
	return pids, err
}

func (p *Place) OverlappedInLane() (overlapped bool, err error) {
	err = p.queue.locked(func() error {
		mine, err := read(p.file)
		overlapped = slices.Contains(mine.Busy, mine.Lane)
		return err
	})
	return overlapped, err
}

// Started saves which command to wait for if this baton is killed.
func (p *Place) Started(command process.Identity) error {
	return p.update(func(t *Ticket) { t.Started = []process.Identity{command} })
}

func (p *Place) Stall(quietSince time.Time) error {
	return p.update(func(t *Ticket) { t.State, t.QuietSince = Stalled, quietSince })
}

func (p *Place) Resume() error {
	return p.update(func(t *Ticket) { t.State = Running })
}

func (p *Place) Leave() (busy []Lane, err error) {
	err = p.queue.locked(func() error {
		mine, err := read(p.file)
		busy = mine.Busy
		return errors.Join(err, os.Remove(p.file.Name()), p.file.Close())
	})
	return busy, err
}

func (p *Place) update(change func(*Ticket)) error {
	return p.queue.locked(func() error {
		t, err := read(p.file)
		if err != nil {
			return err
		}
		change(&t)
		return write(p.file, t)
	})
}

type found struct {
	Ticket
	path string
}

func (p *Place) others() ([]found, error) {
	all, err := p.queue.tickets()
	return slices.DeleteFunc(all, func(f found) bool { return f.path == p.file.Name() }), err
}

// Tickets returns the runs that have their turn, and then the waiting ones in order.
func (q *Queue) Tickets() ([]Ticket, error) {
	var tickets []Ticket
	err := q.locked(func() error {
		all, err := q.tickets()
		for _, f := range all {
			tickets = append(tickets, f.Ticket)
		}
		return err
	})
	return tickets, err
}

func inOrder(a, b found) int {
	switch {
	case a.hasTurn() && !b.hasTurn():
		return -1
	case b.hasTurn() && !a.hasTurn():
		return 1
	case a.before(b.Ticket):
		return -1
	case b.before(a.Ticket):
		return 1
	}
	return 0
}

func (q *Queue) tickets() ([]found, error) {
	paths, err := filepath.Glob(filepath.Join(q.folder, "*.json"))
	if err != nil {
		return nil, err
	}
	var all []found
	for _, path := range paths {
		ticket, valid, err := inspect(path)
		if err != nil {
			return nil, err
		}
		if valid {
			all = append(all, found{ticket, path})
		}
	}
	slices.SortFunc(all, inOrder)
	return all, nil
}

// inspect removes the ticket of a baton that was killed, unless the command it started is still running.
func inspect(path string) (t Ticket, valid bool, err error) {
	file, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return Ticket{}, false, nil
	}
	if err != nil {
		return Ticket{}, false, err
	}
	defer func() { err = errors.Join(err, file.Close()) }()

	t, readErr := read(file)
	switch err := flock(file, syscall.LOCK_SH|syscall.LOCK_NB); {
	case errors.Is(err, syscall.EWOULDBLOCK):
		return t, readErr == nil, readErr
	case err != nil:
		return Ticket{}, false, err
	}
	if readErr == nil && slices.ContainsFunc(t.Started, process.Identity.Alive) {
		t.State = Leftover
		return t, true, nil
	}
	return Ticket{}, false, os.Remove(path)
}

func (q *Queue) locked(do func() error) (err error) {
	lock, err := os.OpenFile(filepath.Join(q.folder, "lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, lock.Close()) }()
	if err := flock(lock, syscall.LOCK_EX); err != nil {
		return err
	}
	return do()
}

func flock(file *os.File, how int) error {
	for {
		if err := syscall.Flock(int(file.Fd()), how); !errors.Is(err, syscall.EINTR) {
			return err
		}
	}
}

func overwrite(path string, t Ticket) (err error) {
	file, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	return write(file, t)
}

// write never leaves the file empty, so a baton that is killed here does not lose track of its command.
func write(file *os.File, t Ticket) error {
	text, err := json.Marshal(t)
	if err != nil {
		return err
	}
	if _, err := file.WriteAt(text, 0); err != nil {
		return err
	}
	return file.Truncate(int64(len(text)))
}

func read(file *os.File) (t Ticket, err error) {
	t.Limit = DefaultLimit
	// The decoder stops after the first value, so it ignores what a write without its truncate left behind.
	err = json.NewDecoder(io.NewSectionReader(file, 0, 1<<20)).Decode(&t)
	return t, err
}
