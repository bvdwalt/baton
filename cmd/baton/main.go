package main

import (
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/jigsmiths/baton/internal/db"
	"github.com/jigsmiths/baton/internal/dotnet"
	"github.com/jigsmiths/baton/internal/queue"
	"github.com/jigsmiths/baton/internal/store"
)

var version = "dev"

const (
	usageExit     = 2
	defaultRounds = 5
	shortName     = "dn"
)

const usage = `baton runs commands one at a time, saves how long each one took, and compares the timings.

Run
  baton dotnet build App.slnf            runs when no other dotnet command does
  baton just build                       any command that can start others
  baton -- diff a b                      a command with the same name as one of the reports below
Options, before the command:
  --queue NAME     use this queue; 'alone' waits for every queue
  --try LABEL      label this run with what you are trying
  --times N        run it N times
  --before CMD     shell command to run before each run, not timed (e.g. "touch Foo.cs")
  --a LABEL=CMD --b LABEL=CMD
                   alternate between two variants and compare them, 5 rounds unless --times says otherwise.
                   CMD switches to that variant and is not timed. It may be empty. For example:
                   baton --a "main=git checkout -q main" --b "mine=git checkout -q mine" dotnet build X

Compare
  baton try LABEL     label every run in this checkout from now on ('try' shows it, 'try --off' stops)
  baton impact [ID]   per command: each label with its median time, against the first label
                      (with ID: only the command of that run)
  baton history [ID]  latest runs, or every run of the same command as run ID
  baton show ID       details and slowest MSBuild targets of a run
  baton diff ID ID    two runs side by side
  baton drop ID       delete a run, for example one that something else slowed down

Queue
  baton queue         what is running and waiting, in the order it will run
  baton limit [QUEUE N]
                      let a queue run N commands at once in every session, or show the limits

Other
  baton hook          Claude Code PreToolUse hook that blocks dotnet builds started without baton
  baton version

dotnet has its own queue. npm, npx, pnpm and yarn share the queue 'npm'. Different queues run at the same time.
Every other command runs alone, because baton cannot see whether a recipe or script starts dotnet. Use --queue only
when you know it does not. An --a/--b comparison also runs alone, and its result counts only its own rounds. It keeps
its turn until the last round ends, so other commands wait for all of it. --times waits for a new turn before each run.

A queue runs one command at a time unless 'baton limit' sets a higher number. BATON_LIMIT=N replaces that limit for one
command or one terminal. When commands have different limits, the lowest one applies, so BATON_LIMIT=1 runs a command
without others from its queue. Two commands in one checkout never run together, because they write to the same build
output. With a limit above 1, baton turns off MSBuild node reuse for dotnet commands. Each node then works for one run,
so baton can see when that run makes no progress.

The shortest run goes first. baton estimates the time from earlier runs of the same command, then from similar dotnet
commands, and otherwise assumes 5 minutes. A command that joins the queue more than 20 minutes after a run with an
estimate of 20 minutes cannot overtake it. If a baton is killed, the next one waits for the command it left behind.

baton marks a run as stalled when for 5 minutes it uses almost no CPU time, starts no process and adds nothing to its
dotnet build log. baton prints a warning in that run and in the runs that wait for it. It does not stop the run, because
a run that waits for a download, a container or input looks the same. 'show' prints the longest quiet time of a run.

baton measures at the start, every 10 seconds and at the end how many cores the processes outside the run keep busy.
'history' shows the average as OTHERS. 'show' adds the peak, the busiest programs, and the highest load and swap use. A
run in which the others used 2 cores or more says so when it ends. Programs that start and end between two measurements
are missed, and so are those that start after the last 10-second one. A run under 10 seconds therefore counts only the
programs that already ran. Containers that a run starts count as others, and every dotnet build server counts as part of
the run.

No timing includes time in the queue. Each project has its own history, which all worktrees of a git repo share. Runs in
a project count as the same command when only the dotnet options -p:, -bl, -v, -clp or -m differ. 'impact' lists runs
with other -p: or -m options separately, and 'last time' leaves them out. baton keeps failed and interrupted runs but
does not compare them. Load, power source and other queues change during the day, so trust an --a/--b comparison over
two batches made at different times. baton marks runs as not comparable when their power source differs or another run
was busy at the same time.

baton also waits for dotnet commands started without it, but those do not wait for baton. 'dotnet run' and 'dotnet
watch' skip the queue, because they can keep running for hours. A command inside another baton run also skips it, until
that run ends. baton does not save these runs and refuses --try, --times, --before, --a and --b for them. Start other
commands that keep running, such as 'npm run dev', without baton. baton does not notice the builds of 'dotnet watch'. It
uses the SDK that global.json asks for.

Called as 'dn', baton adds 'dotnet' in front: 'dn build X'. Use 'dn -- just build' for another command.
Data is in ~/.local/state/baton (override with BATON_HOME).
`

type exitError int

func (e exitError) Error() string { return fmt.Sprintf("exit status %d", int(e)) }

type usageError string

func (e usageError) Error() string { return string(e) }

func main() {
	err := run(filepath.Base(os.Args[0]), os.Args[1:], os.Stdout)
	var exit exitError
	var wrongUse usageError
	switch {
	case err == nil:
	case errors.As(err, &exit):
		os.Exit(int(exit))
	case errors.As(err, &wrongUse):
		say("%v; see baton --help", err)
		os.Exit(usageExit)
	default:
		say("%v", err)
		os.Exit(1)
	}
}

func say(format string, args ...any) {
	_, _ = fmt.Fprintf(os.Stderr, "baton: "+format+"\n", args...)
}

var reports = map[string]func(io.Writer, *store.Store, []string) error{
	"history": history, "impact": impact, "show": show, "diff": diff, "try": setLabel, "drop": drop,
	"limit": showOrSetLimit,
}

func run(name string, args []string, out io.Writer) error {
	o, args, err := parseOptions(args)
	if err != nil {
		return err
	}
	if len(args) == 0 {
		_, err := fmt.Fprint(out, usage)
		return err
	}
	switch first := args[0]; first {
	case "-h", "--help", "help":
		_, err := fmt.Fprint(out, usage)
		return err
	case "queue":
		return showQueue(out, args[1:])
	case "hook":
		return runHook(os.Stdin, out)
	case "--":
		args = args[1:]
	default:
		if report, found := reports[first]; found {
			return withStore(func(s *store.Store) error { return report(out, s, args[1:]) })
		}
		if name == shortName {
			args = append([]string{dotnet.Name}, args...)
		} else if first == "version" || first == "--version" {
			_, err := fmt.Fprintln(out, "baton", version)
			return err
		}
	}
	if len(args) == 0 {
		return usageError("no command after --")
	}
	return o.runAll(args, out)
}

type variant struct {
	label    sql.Null[string]
	switchTo string
}

type options struct {
	label    sql.Null[string]
	before   string
	rounds   int
	variants []variant
	lane     sql.Null[queue.Lane]
}

func parseOptions(args []string) (options, []string, error) {
	o := options{rounds: 1}
	given := map[string]string{}
	known := []string{"--queue", "--try", "--times", "--before", "--a", "--b"}
	for len(args) > 0 && slices.Contains(known, args[0]) {
		if len(args) == 1 {
			return o, nil, usageError(args[0] + " needs a value")
		}
		given[args[0]] = args[1]
		args = args[2:]
	}

	o.before = given["--before"]
	if label, found := given["--try"]; found {
		o.label = sql.Null[string]{V: label, Valid: true}
	}
	if name, found := given["--queue"]; found {
		lane, err := queue.ParseLane(name)
		if err != nil {
			return o, nil, usageError(err.Error())
		}
		o.lane = sql.Null[queue.Lane]{V: lane, Valid: true}
	}
	a, hasA := given["--a"]
	b, hasB := given["--b"]
	if hasA || hasB {
		variants, err := parseVariants(a, b)
		if err != nil {
			return o, nil, err
		}
		if o.label.Valid || o.lane.Valid {
			return o, nil, usageError("a comparison labels its own runs and runs alone, so it takes no --try or --queue")
		}
		o.variants, o.rounds = variants, defaultRounds
	}
	if times, found := given["--times"]; found {
		rounds, err := strconv.Atoi(times)
		if err != nil || rounds < 1 {
			return o, nil, usageError("--times needs a number above 0")
		}
		o.rounds = rounds
	}
	return o, args, nil
}

func parseVariants(texts ...string) ([]variant, error) {
	var variants []variant
	for _, text := range texts {
		label, command, found := strings.Cut(text, "=")
		if !found || label == "" {
			return nil, usageError("a comparison needs both --a LABEL=CMD and --b LABEL=CMD")
		}
		variants = append(variants, variant{sql.Null[string]{V: label, Valid: true}, command})
	}
	if variants[0].label == variants[1].label {
		return nil, usageError("--a and --b need different labels")
	}
	return variants, nil
}

func (o options) runAll(command []string, out io.Writer) error {
	lane := queue.LaneOf(command)
	if o.lane.Valid {
		lane = o.lane.V
	}
	if replaced, err := o.runWithoutQueue(command, lane); replaced || err != nil {
		return err
	}

	r := request{command: command, lane: lane, before: o.before}
	if len(o.variants) == 0 {
		r.label = o.label
		for range o.rounds {
			if err := r.execute(); err != nil {
				return err
			}
		}
		return nil
	}

	r.lane = queue.Alone
	return r.compare(o.variants, o.rounds, out)
}

func home() (string, error) {
	if folder := os.Getenv("BATON_HOME"); folder != "" {
		return folder, nil
	}
	user, err := os.UserHomeDir()
	return filepath.Join(user, ".local", "state", "baton"), err
}

func withStore(use func(*store.Store) error) (err error) {
	folder, err := home()
	if err != nil {
		return err
	}
	conn, err := db.Connect(filepath.Join(folder, "runs.db"))
	if err != nil {
		return fmt.Errorf("open history: %w", err)
	}
	defer func() { err = errors.Join(err, conn.Close()) }()
	return use(store.New(conn))
}
