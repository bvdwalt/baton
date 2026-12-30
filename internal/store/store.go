package store

import (
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jigsmiths/baton/internal/dotnet"
	"github.com/jigsmiths/baton/internal/shellquote"
)

const startedLayout = time.DateTime

type Run struct {
	ID           int64
	Started      string
	Key          string
	Command      string
	Label        sql.Null[string]
	Repo         string
	Branch       string
	SHA          string
	Dirty        int
	Waited       time.Duration
	Took         time.Duration
	Testing      sql.Null[time.Duration]
	CPU          time.Duration
	Load         sql.Null[float64]
	ExitCode     int
	Interrupted  bool
	Projects     sql.Null[int64]
	Compiled     int64
	Power        sql.Null[string]
	PowerEnd     sql.Null[string]
	Comparison   sql.Null[string]
	Queue        sql.Null[string]
	Busy         sql.Null[string]
	LongestQuiet sql.Null[time.Duration]

	ProjectFolder string

	LoadPeak       sql.Null[float64]
	SwapPeakMB     sql.Null[float64]
	OtherCores     sql.Null[float64]
	OtherCoresPeak sql.Null[float64]
	OtherPrograms  sql.Null[string]
}

func FormatStarted(t time.Time) string { return t.Format(startedLayout) }

func (r Run) PowerChanged() bool { return r.PowerEnd.Valid && r.PowerEnd != r.Power }

func (r Run) BuildOptions() string {
	command, err := shellquote.Split(r.Command)
	if err != nil {
		return ""
	}
	return shellquote.Join(dotnet.BuildOptions(command))
}

const (
	projectFolderOrRepo = `COALESCE(project_folder, repo)`

	columns = `id, started, key, command, label, repo, branch, sha, dirty, waited, seconds, test_seconds, cpu, load,
	exit_code, interrupted, projects, compiled, power, power_end, comparison, queue, busy,
	longest_quiet, ` + projectFolderOrRepo + `, load_peak, swap_peak_mb, other_cores, other_cores_peak, other_programs`
)

type Store struct{ db *sql.DB }

func New(db *sql.DB) *Store { return &Store{db} }

type NotFoundError int64

func (e NotFoundError) Error() string { return fmt.Sprintf("no run %d", int64(e)) }

func (s *Store) Find(id int64) (Run, error) {
	runs, err := s.query(`WHERE id = ?`, id)
	if err != nil {
		return Run{}, err
	}
	if len(runs) == 0 {
		return Run{}, NotFoundError(id)
	}
	return runs[0], nil
}

func (s *Store) Latest(limit int) ([]Run, error) {
	return s.query(`ORDER BY id DESC LIMIT ?`, limit)
}

func (s *Store) LatestSuccessful(limit int) ([]Run, error) {
	return s.query(`WHERE exit_code = 0 ORDER BY id DESC LIMIT ?`, limit)
}

func (s *Store) WithKey(project, key string) ([]Run, error) {
	return s.query(`WHERE `+projectFolderOrRepo+` = ? AND key = ? ORDER BY id DESC`, project, key)
}

func (s *Store) Successful() ([]Run, error) {
	return s.query(`WHERE exit_code = 0 ORDER BY id`)
}

func (s *Store) Comparison(id string) ([]Run, error) {
	return s.query(`WHERE exit_code = 0 AND comparison = ? ORDER BY id`, id)
}

func (s *Store) EarlierLike(r Run) ([]Run, error) {
	runs, err := s.query(`WHERE exit_code = 0 AND `+projectFolderOrRepo+` = ? AND key = ? AND id < ? ORDER BY id DESC`,
		r.ProjectFolder, r.Key, r.ID)
	options := r.BuildOptions()
	return slices.DeleteFunc(runs, func(o Run) bool { return o.BuildOptions() != options }), err
}

func (s *Store) query(where string, args ...any) (runs []Run, err error) {
	rows, err := s.db.Query(`SELECT `+columns+` FROM runs `+where, args...)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var r Run
		var waited, took, cpu float64
		var testing, quiet sql.Null[float64]
		if err := rows.Scan(&r.ID, &r.Started, &r.Key, &r.Command, &r.Label, &r.Repo, &r.Branch, &r.SHA, &r.Dirty,
			&waited, &took, &testing, &cpu, &r.Load, &r.ExitCode, &r.Interrupted, &r.Projects, &r.Compiled,
			&r.Power, &r.PowerEnd, &r.Comparison, &r.Queue, &r.Busy, &quiet, &r.ProjectFolder,
			&r.LoadPeak, &r.SwapPeakMB, &r.OtherCores, &r.OtherCoresPeak, &r.OtherPrograms); err != nil {
			return nil, err
		}
		r.Waited, r.Took, r.CPU = duration(waited), duration(took), duration(cpu)
		r.Testing = sql.Null[time.Duration]{V: duration(testing.V), Valid: testing.Valid}
		r.LongestQuiet = sql.Null[time.Duration]{V: duration(quiet.V), Valid: quiet.Valid}
		runs = append(runs, r)
	}
	return runs, rows.Err()
}

func duration(seconds float64) time.Duration { return time.Duration(seconds * float64(time.Second)) }

func (s *Store) Save(r Run, slowest []dotnet.Target) (id int64, err error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	testing := sql.Null[float64]{V: r.Testing.V.Seconds(), Valid: r.Testing.Valid}
	quiet := sql.Null[float64]{V: r.LongestQuiet.V.Seconds(), Valid: r.LongestQuiet.Valid}
	result, err := tx.Exec(`INSERT INTO runs (started, key, command, label, repo, branch, sha, dirty, waited, seconds,
		test_seconds, cpu, load, exit_code, interrupted, projects, compiled, power, power_end, comparison, queue, busy,
		longest_quiet, project_folder, load_peak, swap_peak_mb, other_cores, other_cores_peak, other_programs)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.Started, r.Key, r.Command, r.Label, r.Repo, r.Branch, r.SHA, r.Dirty, r.Waited.Seconds(), r.Took.Seconds(),
		testing, r.CPU.Seconds(), r.Load, r.ExitCode, r.Interrupted, r.Projects, r.Compiled, r.Power, r.PowerEnd,
		r.Comparison, r.Queue, r.Busy, quiet, r.ProjectFolder, r.LoadPeak, r.SwapPeakMB, r.OtherCores,
		r.OtherCoresPeak, r.OtherPrograms)
	if err != nil {
		return 0, err
	}
	if id, err = result.LastInsertId(); err != nil {
		return 0, err
	}
	for _, t := range slowest {
		if _, err := tx.Exec(`INSERT INTO targets (run_id, name, ms, calls) VALUES (?, ?, ?, ?)`,
			id, t.Name, t.Took.Milliseconds(), t.Calls); err != nil {
			return 0, err
		}
	}
	return id, tx.Commit()
}

func (s *Store) Targets(id int64) (targets []dotnet.Target, err error) {
	rows, err := s.db.Query(`SELECT name, ms, calls FROM targets WHERE run_id = ? ORDER BY ms DESC`, id)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var t dotnet.Target
		var ms int64
		if err := rows.Scan(&t.Name, &ms, &t.Calls); err != nil {
			return nil, err
		}
		t.Took = time.Duration(ms) * time.Millisecond
		targets = append(targets, t)
	}
	return targets, rows.Err()
}

func (s *Store) Drop(id int64) error {
	if _, err := s.Find(id); err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`DELETE FROM targets WHERE run_id = ?`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM runs WHERE id = ?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) Limits() (limits map[string]int, err error) {
	rows, err := s.db.Query(`SELECT queue, runs FROM limits`)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	limits = map[string]int{}
	for rows.Next() {
		var queue string
		var runs int
		if err := rows.Scan(&queue, &runs); err != nil {
			return nil, err
		}
		limits[queue] = runs
	}
	return limits, rows.Err()
}

func (s *Store) SetLimit(queue string, runs int) error {
	_, err := s.db.Exec(`INSERT OR REPLACE INTO limits (queue, runs) VALUES (?, ?)`, queue, runs)
	return err
}

func (s *Store) DefaultLabel(repo string) (label sql.Null[string], err error) {
	err = s.db.QueryRow(`SELECT label FROM labels WHERE repo = ?`, repo).Scan(&label)
	if errors.Is(err, sql.ErrNoRows) {
		return sql.Null[string]{}, nil
	}
	return label, err
}

func (s *Store) SetLabel(repo, label string) error {
	_, err := s.db.Exec(`INSERT OR REPLACE INTO labels (repo, label) VALUES (?, ?)`, repo, label)
	return err
}

func (s *Store) ClearLabel(repo string) error {
	_, err := s.db.Exec(`DELETE FROM labels WHERE repo = ?`, repo)
	return err
}
