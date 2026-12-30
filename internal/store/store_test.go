package store

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/jigsmiths/baton/internal/db"
	"github.com/jigsmiths/baton/internal/dotnet"
)

func text(s string) sql.Null[string] { return sql.Null[string]{V: s, Valid: true} }

func number(f float64) sql.Null[float64] { return sql.Null[float64]{V: f, Valid: true} }

func open(t *testing.T, path string) *Store {
	t.Helper()
	conn, err := db.Connect(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return New(conn)
}

func save(t *testing.T, s *Store, r Run, targets ...dotnet.Target) int64 {
	t.Helper()
	id, err := s.Save(r, targets)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestSaveFindAndDrop(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "new folder", "runs.db"))
	want := Run{Started: "2026-01-02 03:04:05", Repo: "/tree", ProjectFolder: "/main", Key: "k",
		Command: "dotnet build", Label: text("l"), Dirty: 2,
		Waited: 90 * time.Second, Took: 1500 * time.Millisecond, ExitCode: 3, Interrupted: true, Compiled: 4,
		Testing: sql.Null[time.Duration]{V: time.Second, Valid: true}, Power: text("mains"), Comparison: text("c"),
		LongestQuiet: sql.Null[time.Duration]{V: 90 * time.Second, Valid: true}, LoadPeak: number(31.5),
		SwapPeakMB: number(1373.81), OtherCores: number(5.8), OtherCoresPeak: number(9.1), OtherPrograms: text("a 5.8")}
	want.ID = save(t, s, want, dotnet.Target{Name: "a", Took: time.Second, Calls: 1})
	got, err := s.Find(want.ID)
	if err != nil || got != want {
		t.Errorf("got %+v, %v, want %+v", got, err, want)
	}
	if targets, err := s.Targets(want.ID); err != nil || len(targets) != 1 || targets[0].Took != time.Second {
		t.Errorf("got targets %v, %v", targets, err)
	}
	if err := s.Drop(want.ID); err != nil {
		t.Fatal(err)
	}
	var missing NotFoundError
	if err := s.Drop(want.ID); !errors.As(err, &missing) {
		t.Errorf("dropping it again: got %v", err)
	}
	if targets, _ := s.Targets(want.ID); len(targets) > 0 {
		t.Error("the targets of the dropped run are still there")
	}
}

func TestHistoryOfThePythonVersion(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runs.db")
	conn, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`
		create table runs (
		  id integer primary key, started text, key text, command text, label text, repo text, branch text,
		  sha text, dirty integer, waited real, seconds real, test_seconds real, cpu real, load real,
		  exit_code integer, interrupted integer, projects integer, compiled integer, power text, power_end text);
		create table targets (run_id integer, name text, ms integer, calls integer);
		create table labels (repo text primary key, label text);
		insert into runs values (7, '2026-01-02 03:04:05', 'dotnet build X', 'dotnet build X -v q', null, '/r', 'main',
		  'abc', 0, 0.5, 12.25, null, 3.5, 2.5, 0, 0, 31, 2, null, null)`); err != nil {
		t.Fatal(err)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}

	s := open(t, path)
	r, err := s.Find(7)
	if err != nil || r.Took != 12250*time.Millisecond || r.Projects.V != 31 || r.Comparison.Valid || r.Label.Valid {
		t.Errorf("got %+v, %v", r, err)
	}
	if runs, err := s.WithKey("/r", "dotnet build X"); err != nil || len(runs) != 1 {
		t.Errorf("runs of its project: got %+v, %v", runs, err)
	}
	if id := save(t, s, Run{Key: "dotnet build X", Command: "dotnet build X"}); id != 8 {
		t.Errorf("the next run got ID %d", id)
	}
	open(t, path)
}

func TestEstimate(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "runs.db"))
	estimate := func(want time.Duration, source string, key, power string, command ...string) {
		t.Helper()
		got, err := s.Estimate(command, "/r", key, text(power))
		if err != nil || got != (Estimate{want, source}) {
			t.Errorf("%v: got %+v, %v, want %v from %s", command, got, err, want, source)
		}
	}
	estimate(5*time.Minute, "a guess", "dotnet build X", "mains", "dotnet", "build", "X")

	add := func(command, key, power string, took time.Duration, exitCode int) {
		t.Helper()
		save(t, s, Run{ProjectFolder: "/r", Command: command, Key: key, Power: text(power), Took: took,
			Waited: time.Hour, ExitCode: exitCode})
	}
	save(t, s, Run{ProjectFolder: "/other", Command: "npm run test", Key: "npm run test", Power: text("mains"),
		Took: time.Second})
	add("dotnet build X", "dotnet build X", "mains", 10*time.Second, 0)
	add("dotnet build X", "dotnet build X", "mains", 20*time.Second, 0)
	add("dotnet build X", "dotnet build X", "mains", time.Second, 1)
	add("dotnet build X", "dotnet build X", "battery", 40*time.Second, 0)
	add("dotnet build X -p:A=1", "dotnet build X", "mains", 99*time.Second, 0)
	add("npm run build", "npm run build", "mains", 3*time.Second, 0)

	estimate(15*time.Second, "earlier runs", "dotnet build X", "mains", "dotnet", "build", "X")
	estimate(40*time.Second, "earlier runs", "dotnet build X", "battery", "dotnet", "build", "X")
	estimate(20*time.Second, "earlier runs", "dotnet build X", "mains low", "dotnet", "build", "X")
	estimate(99*time.Second, "earlier runs", "dotnet build X", "mains", "dotnet", "build", "X", "--property", "A=1")
	estimate(20*time.Second, "similar runs", "dotnet build Y", "mains", "dotnet", "build", "Y")
	estimate(20*time.Second, "similar runs", "/x/dotnet build Y", "mains", "/x/dotnet", "build", "Y")
	estimate(5*time.Minute, "a guess", "/x/dotnet test Y", "mains", "/x/dotnet", "test", "Y")
	estimate(5*time.Minute, "a guess", "npm run test", "mains", "npm", "run", "test")

	overlapped := func(command string, took time.Duration) {
		t.Helper()
		save(t, s, Run{ProjectFolder: "/r", Command: command, Key: command, Power: text("mains"), Took: took,
			Busy: text("dotnet")})
	}
	overlapped("dotnet build X", 90*time.Second)
	overlapped("dotnet pack Z", 50*time.Second)
	estimate(15*time.Second, "earlier runs", "dotnet build X", "mains", "dotnet", "build", "X")
	estimate(50*time.Second, "earlier runs", "dotnet pack Z", "mains", "dotnet", "pack", "Z")
}

func TestLimits(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "runs.db"))
	for _, runs := range []int{2, 3} {
		if err := s.SetLimit("dotnet", runs); err != nil {
			t.Fatal(err)
		}
		if got, err := s.Limits(); err != nil || len(got) != 1 || got["dotnet"] != runs {
			t.Errorf("got %v, %v, want %d", got, err, runs)
		}
	}
}

func TestLabels(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "runs.db"))
	for _, step := range []struct {
		change func() error
		want   sql.Null[string]
	}{
		{func() error { return nil }, sql.Null[string]{}},
		{func() error { return s.SetLabel("/r", "a") }, text("a")},
		{func() error { return s.SetLabel("/r", "b") }, text("b")},
		{func() error { return s.ClearLabel("/r") }, sql.Null[string]{}},
	} {
		if err := step.change(); err != nil {
			t.Fatal(err)
		}
		if got, err := s.DefaultLabel("/r"); err != nil || got != step.want {
			t.Errorf("got %v, %v, want %v", got, err, step.want)
		}
	}
}
