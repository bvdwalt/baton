package queue

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/jigsmiths/baton/internal/process"
)

var noon = time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)

func open(t *testing.T) *Queue {
	t.Helper()
	q, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return q
}

func join(t *testing.T, q *Queue, lane Lane, command string, joined time.Time, expected time.Duration) *Place {
	t.Helper()
	p, err := q.Join(Ticket{PID: os.Getpid(), State: Waiting, Lane: lane, Command: command, Limit: DefaultLimit,
		Joined: joined, Expected: expected})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func blockers(t *testing.T, p *Place) []string {
	t.Helper()
	tickets, err := p.TryTurn()
	if err != nil {
		t.Fatal(err)
	}
	var commands []string
	for _, ticket := range tickets {
		commands = append(commands, ticket.Command)
	}
	return commands
}

func expectBlockers(t *testing.T, p *Place, want ...string) {
	t.Helper()
	if got := blockers(t, p); !slices.Equal(got, want) {
		t.Errorf("got blockers %q, want %q", got, want)
	}
}

func leave(t *testing.T, p *Place) []Lane {
	t.Helper()
	busy, err := p.Leave()
	if err != nil {
		t.Fatal(err)
	}
	return busy
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestLaneOf(t *testing.T) {
	for command, want := range map[string]Lane{
		"dotnet": Dotnet, "/usr/bin/dotnet": Dotnet, "npm": NPM, "pnpm": NPM, "yarn": NPM, "npx": NPM,
		"just": Alone, "sh": Alone, "go": Alone,
	} {
		if got := LaneOf([]string{command}); got != want {
			t.Errorf("%s: got %s, want %s", command, got, want)
		}
	}
}

func TestShortestFirstWithoutStarvingALongRun(t *testing.T) {
	q := open(t)
	long := join(t, q, Dotnet, "long", noon, 10*time.Minute)
	short := join(t, q, Dotnet, "short", noon.Add(time.Minute), time.Minute)
	late := join(t, q, Dotnet, "late", noon.Add(10*time.Minute), time.Minute)
	expectBlockers(t, late, "short", "long")
	expectBlockers(t, long, "short")
	expectBlockers(t, short)
	expectBlockers(t, long, "short")
	leave(t, short)
	expectBlockers(t, long)
	leave(t, long)
	expectBlockers(t, late)
}

func TestLanesRunTogetherAndAloneWaitsForAll(t *testing.T) {
	q := open(t)
	build := join(t, q, Dotnet, "build", noon, time.Minute)
	web := join(t, q, NPM, "web", noon.Add(time.Second), time.Minute)
	expectBlockers(t, build)
	expectBlockers(t, web)
	recipe := join(t, q, Alone, "recipe", noon, time.Minute)
	expectBlockers(t, recipe, "build", "web")

	later := join(t, q, NPM, "later", noon.Add(time.Hour), time.Second)
	leave(t, web)
	expectBlockers(t, later, "recipe")
	leave(t, build)
	expectBlockers(t, recipe)
	expectBlockers(t, later, "recipe")
}

func TestBothRunsKnowThatTheyOverlapped(t *testing.T) {
	q := open(t)
	build := join(t, q, Dotnet, "build", noon, time.Minute)
	web := join(t, q, NPM, "web", noon, time.Minute)
	expectBlockers(t, build)
	must(t, build.Run())
	must(t, build.Stall(noon))
	expectBlockers(t, web)
	must(t, web.Run())
	must(t, build.Resume())
	if busy := leave(t, web); !slices.Equal(busy, []Lane{Dotnet}) {
		t.Errorf("web: got %v", busy)
	}
	if busy := leave(t, build); !slices.Equal(busy, []Lane{NPM}) {
		t.Errorf("build: got %v", busy)
	}
	after := join(t, q, Dotnet, "after", noon, time.Minute)
	expectBlockers(t, after)
	must(t, after.Run())
	if busy := leave(t, after); len(busy) > 0 {
		t.Errorf("after: got %v", busy)
	}
}

func TestTicketOfAKilledBaton(t *testing.T) {
	q := open(t)
	command := exec.Command("sleep", "30")
	must(t, command.Start())
	id, err := process.Identify(command.Process.Pid)
	must(t, err)

	killed := join(t, q, Dotnet, "killed", noon, time.Minute)
	expectBlockers(t, killed)
	must(t, killed.Run())
	must(t, killed.Started(id))
	must(t, killed.file.Close())

	next := join(t, q, Dotnet, "next", noon, time.Minute)
	got, err := next.TryTurn()
	must(t, err)
	if len(got) != 1 || got[0].State != Leftover || got[0].Started[0] != id {
		t.Errorf("got %+v", got)
	}

	must(t, command.Process.Kill())
	_ = command.Wait()
	expectBlockers(t, next)
	if _, err := os.Stat(killed.file.Name()); !os.IsNotExist(err) {
		t.Errorf("the dead ticket is still there: %v", err)
	}
}

func TestUnreadableTicketOfAKilledBatonIsRemoved(t *testing.T) {
	q := open(t)
	path := filepath.Join(q.folder, "1-1.json")
	must(t, os.WriteFile(path, []byte(`{"pid":`), 0o644))
	tickets, err := q.Tickets()
	if err != nil || len(tickets) > 0 {
		t.Errorf("got %v, %v", tickets, err)
	}
}

func TestATicketIsNeverMissedWhileItIsRewritten(t *testing.T) {
	q := open(t)
	p := join(t, q, Dotnet, "x", noon, time.Minute)
	stop, stopped := make(chan struct{}), make(chan error, 1)
	go func() {
		for {
			select {
			case <-stop:
				stopped <- nil
				return
			default:
				if err := p.Prepare(time.Minute); err != nil {
					stopped <- err
					return
				}
			}
		}
	}()
	for range 2000 {
		tickets, err := q.Tickets()
		if err != nil || len(tickets) != 1 {
			t.Errorf("got %d tickets, %v", len(tickets), err)
			break
		}
	}
	close(stop)
	must(t, <-stopped)
}
