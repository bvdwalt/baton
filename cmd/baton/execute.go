package main

import (
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"

	"github.com/jigsmiths/baton/internal/dotnet"
	"github.com/jigsmiths/baton/internal/power"
	"github.com/jigsmiths/baton/internal/process"
	"github.com/jigsmiths/baton/internal/queue"
	"github.com/jigsmiths/baton/internal/shellquote"
	"github.com/jigsmiths/baton/internal/store"
)

const (
	activeLaneVariable = "BATON_ACTIVE"
	ticketVariable     = "BATON_TICKET"

	notFoundExit   = 127
	savedTargets   = 20
	turnInterval   = 500 * time.Millisecond
	outsideRecheck = 2 * time.Second
	shownArguments = 100
)

type request struct {
	command    []string
	lane       queue.Lane
	label      sql.Null[string]
	before     string
	switchTo   string
	comparison sql.Null[string]
}

func (o options) runWithoutQueue(command []string, lane queue.Lane) (replaced bool, err error) {
	active, nested := os.LookupEnv(activeLaneVariable)
	ticket, hasTicket := os.LookupEnv(ticketVariable)
	startedByOlderBaton := nested && !hasTicket
	if nested && !startedByOlderBaton {
		if nested, err = queue.HasTurn(ticket); err != nil {
			return false, fmt.Errorf("check the outer run: %w", err)
		}
	}
	switch {
	case dotnet.SkipsQueue(command):
	case !nested:
		return false, nil
	case !queue.Lane(active).Covers(lane):
		// Waiting could block forever: a run in the other lane may be waiting for this one.
		return false, fmt.Errorf("this runs inside the queue %q but needs %q: start the outer command with --queue %s",
			active, lane, queue.Alone)
	}
	if o.label.Valid || o.before != "" || o.rounds > 1 || len(o.variants) > 0 {
		return false, usageError("a run that skips the queue takes no --try, --times, --before, --a or --b: " +
			"'dotnet run', 'dotnet watch' and commands inside another baton run skip it")
	}
	env, err := environment(lane)
	if err != nil {
		return false, err
	}
	path, err := lookPath(command[0], env)
	if err != nil {
		return false, err
	}
	return true, syscall.Exec(path, command, env)
}

func environment(lane queue.Lane) ([]string, error) {
	if !lane.Conflicts(queue.Dotnet) {
		return os.Environ(), nil
	}
	folder, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	variables, err := dotnet.SDKEnvironment(folder)
	if err != nil {
		say("%v", err)
	}
	return dotnet.Environ(variables), nil
}

// lookPath searches the PATH that the command gets, which can differ from baton's own.
func lookPath(name string, env []string) (string, error) {
	candidates := []string{name}
	if !strings.Contains(name, "/") {
		candidates = nil
		for _, folder := range filepath.SplitList(variable(env, "PATH")) {
			candidates = append(candidates, filepath.Join(folder, name))
		}
	}
	for _, path := range candidates {
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() && info.Mode()&0o111 != 0 {
			return path, nil
		}
	}
	say("command not found: %s", name)
	return "", exitError(notFoundExit)
}

func variable(env []string, name string) string {
	for _, entry := range slices.Backward(env) {
		if value, found := strings.CutPrefix(entry, name+"="); found {
			return value
		}
	}
	return ""
}

type turn struct {
	place   *queue.Place
	signals <-chan os.Signal
	env     []string
	folder  string
	repo    string
	project string
	key     string
	limit   int

	waitingSince time.Time
	runsLeft     int
	timePerRun   time.Duration
}

func (r request) execute() error {
	signals, stop := process.StopSignals()
	defer stop()
	t, err := r.takeTurn(signals, 1)
	if err != nil {
		return err
	}
	finished, performance, err := r.run(t)
	busy, leaveErr := t.place.Leave()
	if err != nil {
		return errors.Join(err, leaveErr)
	}
	if leaveErr != nil {
		say("could not leave the queue: %v", leaveErr)
	}
	finished.Busy = laneNames(busy)
	return save(finished, performance)
}

func (r request) compare(variants []variant, rounds int, out io.Writer) error {
	signals, stop := process.StopSignals()
	defer stop()
	r.comparison = sql.Null[string]{V: uuid.NewString(), Valid: true}
	t, err := r.takeTurn(signals, rounds*len(variants))
	if err != nil {
		return err
	}
	for round := range rounds {
		for _, v := range variants {
			r.label, r.switchTo = v.label, v.switchTo
			if err := r.runAndSave(t); err != nil {
				_, leaveErr := t.place.Leave()
				say("comparison stopped in round %d of %d at %q", round+1, rounds, v.label.V)
				return errors.Join(err, leaveErr, r.showComparison(out))
			}
		}
	}
	if _, err := t.place.Leave(); err != nil {
		say("could not leave the queue: %v", err)
	}
	return r.showComparison(out)
}

func (r request) runAndSave(t *turn) error {
	finished, performance, err := r.run(t)
	if err != nil {
		return err
	}
	return errors.Join(save(finished, performance), t.place.Prepare(t.expected()))
}

func (r request) showComparison(out io.Writer) error {
	return withStore(func(s *store.Store) error { return comparisonImpact(out, s, r.comparison.V) })
}

func (r request) takeTurn(signals <-chan os.Signal, runs int) (*turn, error) {
	env, err := environment(r.lane)
	if err != nil {
		return nil, err
	}
	if _, err := lookPath(r.command[0], env); err != nil {
		return nil, err
	}
	folder, err := workingFolder()
	if err != nil {
		return nil, err
	}
	limit, err := limitOf(r.lane)
	if err != nil {
		return nil, err
	}
	repo := checkout(folder)
	t := &turn{signals: signals, env: env, folder: folder, repo: repo, project: projectFolder(repo),
		key: comparisonKey(r.command, r.before, folder, repo), limit: limit, runsLeft: runs}
	stateFolder, err := home()
	if err != nil {
		return nil, err
	}
	q, err := queue.Open(stateFolder)
	if err != nil {
		return nil, err
	}

	expected := estimate(r.command, t.project, t.key)
	t.timePerRun = expected.Took
	joined := time.Now()
	t.waitingSince = joined
	t.place, err = q.Join(queue.Ticket{
		PID: os.Getpid(), State: queue.Waiting, Lane: r.lane, Command: shellquote.Join(r.command), Folder: folder,
		Checkout: repo, Limit: limit, Joined: joined, Since: joined, Expected: t.expected(), Source: expected.Source,
	})
	if err != nil {
		return nil, err
	}
	if err := waitForTurn(t.place, signals); err != nil {
		_, leaveErr := t.place.Leave()
		return nil, errors.Join(err, leaveErr)
	}
	return t, nil
}

func (t *turn) expected() time.Duration { return time.Duration(t.runsLeft) * t.timePerRun }

func (r request) run(t *turn) (finished store.Run, performance dotnet.Performance, err error) {
	defer func() {
		t.runsLeft--
		t.waitingSince = time.Now()
	}()
	if err := waitForOutsideDotnet(t.place, r.lane, t.signals); err != nil {
		return finished, performance, err
	}
	waited := time.Since(t.waitingSince)
	if err := t.place.Prepare(t.expected()); err != nil {
		return finished, performance, err
	}
	for _, setup := range []string{r.switchTo, r.before} {
		if setup == "" {
			continue
		}
		result, err := launch(t.place, append(t.env, activeLaneVariable+"="+string(r.lane)), "/bin/sh",
			[]string{"sh", "-c", setup}, t.signals, func(int) {})
		if err != nil {
			return finished, performance, err
		}
		if result.ExitCode != 0 {
			say("'%s' failed with exit code %d", setup, result.ExitCode)
			return finished, performance, exitError(result.ExitCode)
		}
	}

	// A variant can have another global.json.
	env, err := environment(r.lane)
	if err != nil {
		return finished, performance, err
	}
	if r.lane == queue.Dotnet && t.limit > queue.DefaultLimit {
		env = append(env, dotnet.WithoutNodeReuse)
	}
	path, err := lookPath(r.command[0], env)
	if err != nil {
		return finished, performance, err
	}
	temporary, err := os.MkdirTemp("", "baton-")
	if err != nil {
		return finished, performance, err
	}
	defer func() { _ = os.RemoveAll(temporary) }()
	log := dotnet.LogPerformance(r.command, t.folder, temporary)

	finished = store.Run{
		Started: store.FormatStarted(time.Now()), Key: t.key, Command: shellquote.Join(r.command), Label: r.label,
		Repo: t.repo, ProjectFolder: t.project, Branch: git("branch", "--show-current"),
		SHA: git("rev-parse", "--short", "HEAD"), Dirty: changedFiles(), Waited: waited, Load: load(),
		Power: power.Source(), Comparison: r.comparison, Queue: sql.Null[string]{V: string(r.lane), Valid: true},
	}
	if err := t.place.Run(); err != nil {
		return finished, performance, err
	}
	watch := newRunWatch(t.place, r.lane, log.WrittenByBuild(), t.folder)
	result, err := launch(t.place, append(env, activeLaneVariable+"="+string(r.lane)), path, log.Command, t.signals,
		watch.start)
	watch.stop(&finished)
	if err != nil {
		return finished, performance, err
	}
	finished.ExitCode, finished.Interrupted = result.ExitCode, result.Interrupted
	finished.Took, finished.CPU = result.Took, result.CPU
	finished.PowerEnd = power.Source()
	if !result.Interrupted {
		err = log.SummarizeBinaryLog(path, env)
	}
	if err == nil {
		performance, err = log.Read()
	}
	if err != nil {
		say("cannot read the build timings: %v", err)
	}
	return finished, performance, nil
}

func save(finished store.Run, performance dotnet.Performance) error {
	if err := withStore(func(s *store.Store) error { return saveAndReport(s, finished, performance) }); err != nil {
		say("could not save this run: %v", err)
	}
	if finished.ExitCode != 0 {
		return exitError(finished.ExitCode)
	}
	return nil
}

func launch(place *queue.Place, env []string, path string, args []string, signals <-chan os.Signal,
	started func(pid int)) (process.Result, error) {
	env = append(env, ticketVariable+"="+place.TicketPath())
	cmd := &exec.Cmd{Path: path, Args: args, Env: env, Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr}
	return process.Run(cmd, signals, func(pid int) {
		id, err := process.Identify(pid)
		if err == nil {
			err = place.Started(id)
		}
		if err != nil {
			say("could not save which command to wait for if baton is killed: %v", err)
		}
		started(pid)
	})
}

func pause(d time.Duration, signals <-chan os.Signal) error {
	select {
	case s := <-signals:
		return exitError(process.InterruptedBy(s).ExitCode)
	case <-time.After(d):
		return nil
	}
}

func waitForTurn(place *queue.Place, signals <-chan os.Signal) error {
	announced := map[string]bool{}
	announce := func(kind, format string, args ...any) {
		if !announced[kind] {
			say(format, args...)
			announced[kind] = true
		}
	}
	for {
		blockers, err := place.TryTurn()
		if err != nil {
			return err
		}
		if len(blockers) == 0 {
			return nil
		}
		if first := blockers[0]; first.State == queue.Leftover {
			for _, command := range first.Started {
				announce(fmt.Sprint(command), "waiting for pid %d, left behind by a killed baton: %s", command.PID, first.Command)
			}
		} else {
			announce("turn", "waiting for %s (in %s); %d more in front, see 'baton queue'",
				first.Command, first.Folder, len(blockers)-1)
		}
		for _, other := range blockers {
			if other.State == queue.Stalled {
				announce(fmt.Sprint("stalled ", other.PID), "no progress for %s in %s. %s",
					duration(time.Since(other.QuietSince)), other.Command, stalledAdvice(other.PID, other.Folder))
			}
		}
		if err := pause(turnInterval, signals); err != nil {
			return err
		}
	}
}

func waitForOutsideDotnet(place *queue.Place, lane queue.Lane, signals <-chan os.Signal) error {
	announced := false
	for lane.Conflicts(queue.Dotnet) {
		neighbours, err := place.NeighbourPIDs()
		if err != nil {
			return err
		}
		processes, err := process.ListWithoutBuildServers()
		if err != nil {
			say("cannot see dotnet commands started without baton: %v", err)
			return nil
		}
		build, found := dotnet.FindBuild(process.WithoutTrees(processes, neighbours))
		if !found {
			return nil
		}
		if !announced {
			say("waiting for dotnet started without baton, pid %d: %.*s", build.PID, shownArguments, build.Args)
			announced = true
		}
		if err := pause(outsideRecheck, signals); err != nil {
			return err
		}
	}
	return nil
}

func workingFolder() (string, error) {
	folder, err := os.Getwd()
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(folder)
}

func git(args ...string) string {
	out, err := exec.Command("git", args...).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func changedFiles() int {
	count := 0
	for range strings.Lines(git("status", "--porcelain")) {
		count++
	}
	return count
}

func checkout(folder string) string {
	if root := git("rev-parse", "--show-toplevel"); root != "" {
		return root
	}
	return folder
}

// Worktrees of a repo share one git common directory.
func projectFolder(repo string) string {
	shared := git("rev-parse", "--path-format=absolute", "--git-common-dir")
	if shared == "" {
		return repo
	}
	return strings.TrimSuffix(shared, "/.git")
}

func comparisonKey(command []string, before, folder, repo string) string {
	key := shellquote.Join(dotnet.WithoutTuning(command))
	if before != "" {
		key += "  (before: " + before + ")"
	}
	key = strings.ReplaceAll(key, repo+"/", "")
	root, err := filepath.EvalSymlinks(repo)
	if err != nil {
		root = repo
	}
	if where, err := filepath.Rel(root, folder); err == nil && where != "." {
		key = where + "$ " + key
	}
	return key
}

func estimate(command []string, project, key string) store.Estimate {
	expected := store.Guess()
	err := withStore(func(s *store.Store) (err error) {
		expected, err = s.Estimate(command, project, key, power.Source())
		return err
	})
	if err != nil {
		say("cannot estimate from earlier runs: %v", err)
	}
	return expected
}

var loadAverage = regexp.MustCompile(`load averages?: (\d+\.\d+)`)

func load() sql.Null[float64] {
	cmd := exec.Command("uptime")
	cmd.Env = append(cmd.Environ(), "LC_ALL=C")
	out, err := cmd.Output()
	if err != nil {
		return sql.Null[float64]{}
	}
	return numberIn(out, loadAverage)
}

var usedSwap = regexp.MustCompile(`used = (\d+\.\d+)M`)

// swapMB has no value on Linux, which has no vm.swapusage.
func swapMB() sql.Null[float64] {
	cmd := exec.Command("sysctl", "-n", "vm.swapusage")
	cmd.Env = append(cmd.Environ(), "LC_ALL=C")
	out, err := cmd.Output()
	if err != nil {
		return sql.Null[float64]{}
	}
	return numberIn(out, usedSwap)
}

func numberIn(text []byte, pattern *regexp.Regexp) sql.Null[float64] {
	match := pattern.FindSubmatch(text)
	if match == nil {
		return sql.Null[float64]{}
	}
	number, err := strconv.ParseFloat(string(match[1]), 64)
	return sql.Null[float64]{V: number, Valid: err == nil}
}

func laneNames(lanes []queue.Lane) sql.Null[string] {
	names := make([]string, len(lanes))
	for i, lane := range lanes {
		names[i] = string(lane)
	}
	return sql.Null[string]{V: strings.Join(names, ","), Valid: len(names) > 0}
}

func saveAndReport(s *store.Store, r store.Run, performance dotnet.Performance) error {
	if !r.Label.Valid {
		label, err := s.DefaultLabel(r.Repo)
		if err != nil {
			return err
		}
		r.Label = label
	}
	projects, known := performance.Projects()
	r.Projects = sql.Null[int64]{V: int64(projects), Valid: known}
	r.Compiled = int64(performance.Compiled())
	testing, tested := performance.Testing()
	r.Testing = sql.Null[time.Duration]{V: testing, Valid: tested}

	id, err := s.Save(r, performance.Slowest(savedTargets))
	if err != nil {
		return err
	}
	r.ID = id
	earlier, err := s.EarlierLike(r)
	if err != nil {
		return err
	}
	say("%s", summary(r, earlier))
	if r.OtherCores.V >= noticeableCores {
		say("other processes used %.1f cores, mostly %s", r.OtherCores.V, r.OtherPrograms.V)
	}
	return nil
}

func summary(r store.Run, earlier []store.Run) string {
	var line strings.Builder
	add := func(format string, args ...any) { _, _ = fmt.Fprintf(&line, format, args...) }

	add("run %d took %s", r.ID, duration(r.Took))
	if r.Testing.Valid {
		add(" (%s of it running tests)", duration(r.Testing.V))
	}
	if r.Waited > time.Second {
		add(" after waiting %s", duration(r.Waited))
	}
	if r.Projects.Valid {
		add(", compiled %s projects", compiled(r))
	}
	switch {
	case r.Interrupted:
		add(", interrupted")
	case r.ExitCode != 0:
		add(", exit code %d", r.ExitCode)
	case len(earlier) > 0:
		add("%s", lastTime(r, earlier))
	}
	if r.Label.Valid {
		add(" [%s]", r.Label.V)
	}
	return line.String()
}

func lastTime(r store.Run, earlier []store.Run) string {
	var reasons []string
	if samePower := store.OnPower(earlier, r.Power); len(samePower) > 0 && !r.PowerChanged() {
		earlier = samePower
	} else {
		reasons = append(reasons, differentPower)
	}
	last := earlier[0]
	if r.Busy.Valid || last.Busy.Valid {
		reasons = append(reasons, busyRun)
	}
	return fmt.Sprintf("; last time %s (run %d, compiled %s), median of %d earlier: %s%s", duration(last.Took), last.ID,
		compiled(last), len(earlier), duration(store.MedianTook(earlier)), notComparable(reasons))
}
