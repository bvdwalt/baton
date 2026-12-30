package main

import (
	"cmp"
	"fmt"
	"io"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jigsmiths/baton/internal/queue"
	"github.com/jigsmiths/baton/internal/store"
)

const (
	differentPower = "different power source"
	busyRun        = "another run was busy"

	latestRuns       = 25
	enoughRuns       = 3
	shownLabel       = 40
	shownDiffValue   = 50
	shownQueuedLine  = 90
	unknown          = "-"
	secondsPerMinute = 60
	shownPrograms    = 3
	noticeableCores  = 2
)

func notComparable(reasons []string) string {
	if len(reasons) == 0 {
		return ""
	}
	return " (" + strings.Join(reasons, ", ") + ": not comparable)"
}

func duration(d time.Duration) string {
	if d < time.Minute {
		return fmt.Sprintf("%.1fs", d.Seconds())
	}
	seconds := int(math.RoundToEven(d.Seconds()))
	return fmt.Sprintf("%dm%02ds", seconds/secondsPerMinute, seconds%secondsPerMinute)
}

func testTime(r store.Run) string {
	if !r.Testing.Valid {
		return unknown
	}
	return duration(r.Testing.V)
}

func compiled(r store.Run) string {
	if !r.Projects.Valid {
		return unknown
	}
	return fmt.Sprintf("%d/%d", r.Compiled, r.Projects.V)
}

func loadText(r store.Run) string {
	if !r.Load.Valid {
		return unknown
	}
	return fmt.Sprintf("%.0f", r.Load.V)
}

func loadRange(r store.Run) string {
	if !r.LoadPeak.Valid {
		return loadText(r)
	}
	return fmt.Sprintf("%s, peak %.0f", loadText(r), r.LoadPeak.V)
}

func otherCores(r store.Run) string {
	return orUnknown(fmt.Sprintf("%.1f", r.OtherCores.V), r.OtherCores.Valid)
}

func otherCoresRange(r store.Run) string {
	return orUnknown(fmt.Sprintf("%.1f cores, peak %.1f", r.OtherCores.V, r.OtherCoresPeak.V), r.OtherCores.Valid)
}

func orUnknown(text string, known bool) string {
	if !known || text == "" {
		return unknown
	}
	return text
}

func powerText(r store.Run) string {
	start := orUnknown(r.Power.V, r.Power.Valid)
	if r.PowerChanged() {
		return start + " to " + r.PowerEnd.V
	}
	return start
}

func resultText(r store.Run) string {
	switch {
	case r.Interrupted:
		return "stopped"
	case r.ExitCode == 0:
		return "ok"
	}
	return fmt.Sprintf("exit %d", r.ExitCode)
}

func first(text string, limit int) string {
	runes := []rune(text)
	return string(runes[:min(limit, len(runes))])
}

func last(text string, limit int) string {
	runes := []rune(text)
	return string(runes[max(0, len(runes)-limit):])
}

func table(out io.Writer, rows [][]string, rightAligned ...string) error {
	widths := make([]int, len(rows[0])-1)
	for _, row := range rows {
		for i := range widths {
			widths[i] = max(widths[i], utf8.RuneCountInString(row[i]))
		}
	}
	for _, row := range rows {
		cells := slices.Clone(row)
		for i, width := range widths {
			padding := strings.Repeat(" ", width-utf8.RuneCountInString(row[i]))
			if slices.Contains(rightAligned, rows[0][i]) {
				cells[i] = padding + row[i]
			} else {
				cells[i] = row[i] + padding
			}
		}
		if _, err := fmt.Fprintln(out, strings.TrimRight(strings.Join(cells, "  "), " ")); err != nil {
			return err
		}
	}
	return nil
}

func parseIDs(args []string, least, most int) ([]int64, error) {
	if len(args) < least || len(args) > most {
		return nil, usageError("wrong number of run IDs")
	}
	ids := make([]int64, len(args))
	for i, arg := range args {
		id, err := strconv.ParseInt(arg, 10, 64)
		if err != nil {
			return nil, usageError(fmt.Sprintf("%q is not a run ID", arg))
		}
		ids[i] = id
	}
	return ids, nil
}

func history(out io.Writer, s *store.Store, args []string) error {
	ids, err := parseIDs(args, 0, 1)
	if err != nil {
		return err
	}
	var runs []store.Run
	if len(ids) == 0 {
		runs, err = s.Latest(latestRuns)
	} else {
		var r store.Run
		if r, err = s.Find(ids[0]); err == nil {
			runs, err = s.WithKey(r.ProjectFolder, r.Key)
		}
	}
	if err != nil {
		return err
	}
	rows := [][]string{{"ID", "STARTED", "TOOK", "TESTS", "COMPILED", "LOAD", "OTHERS", "POWER", "BUSY", "RESULT",
		"TRIED", "COMMAND"}}
	for _, r := range runs {
		rows = append(rows, []string{strconv.FormatInt(r.ID, 10), first(r.Started, len("2006-01-02 15:04")),
			duration(r.Took), testTime(r), compiled(r), loadText(r), otherCores(r), powerText(r),
			orUnknown(r.Busy.V, r.Busy.Valid), resultText(r), first(orUnknown(r.Label.V, r.Label.Valid), shownLabel),
			r.Command})
	}
	return table(out, rows, "ID", "TOOK", "TESTS", "COMPILED", "LOAD", "OTHERS")
}

type orderedGroups[T any] struct {
	names  []string
	values map[string]T
}

func (g *orderedGroups[T]) update(name string, change func(T) T) {
	if g.values == nil {
		g.values = map[string]T{}
	}
	if _, found := g.values[name]; !found {
		g.names = append(g.names, name)
	}
	g.values[name] = change(g.values[name])
}

type attempts = orderedGroups[[]store.Run]

func byVariant(runs []store.Run) *attempts {
	var variants attempts
	for _, r := range runs {
		name := strings.TrimSpace(labelText(r) + " " + r.BuildOptions())
		variants.update(name, func(same []store.Run) []store.Run { return append(same, r) })
	}
	return &variants
}

func labelText(r store.Run) string {
	if !r.Label.Valid {
		return "(no label)"
	}
	return r.Label.V
}

func byCommand(runs []store.Run) *attempts {
	var commands attempts
	for _, r := range runs {
		commands.update(r.Key+"  (in "+r.ProjectFolder+")", func(same []store.Run) []store.Run { return append(same, r) })
	}
	return &commands
}

func impact(out io.Writer, s *store.Store, args []string) error {
	ids, err := parseIDs(args, 0, 1)
	if err != nil {
		return err
	}
	if len(ids) == 1 {
		r, err := s.Find(ids[0])
		if err != nil {
			return err
		}
		runs, err := s.WithKey(r.ProjectFolder, r.Key)
		if err != nil {
			return err
		}
		runs = slices.DeleteFunc(runs, func(r store.Run) bool { return r.ExitCode != 0 })
		slices.Reverse(runs)
		if len(runs) == 0 {
			_, err := fmt.Fprintln(out, "This command has no successful runs yet.")
			return err
		}
		return printImpact(out, r.Key, byVariant(runs))
	}

	runs, err := s.Successful()
	if err != nil {
		return err
	}
	shown := 0
	commands := byCommand(runs)
	for _, command := range commands.names {
		variants := byVariant(commands.values[command])
		if len(variants.names) < 2 {
			continue
		}
		shown++
		if err := printImpact(out, command, variants); err != nil {
			return err
		}
	}
	if shown == 0 {
		_, err = fmt.Fprintln(out, "Nothing to compare yet. Label runs with --try LABEL or 'baton try LABEL'; "+
			"a command needs successful runs under two labels.")
	}
	return err
}

func comparisonImpact(out io.Writer, s *store.Store, comparison string) error {
	runs, err := s.Comparison(comparison)
	if err != nil {
		return err
	}
	if len(runs) == 0 {
		return fmt.Errorf("no saved runs to compare")
	}
	return printImpact(out, runs[0].Key, byVariant(runs))
}

func printImpact(out io.Writer, heading string, variants *attempts) error {
	if _, err := fmt.Fprintf(out, "\n%s\n", heading); err != nil {
		return err
	}
	rows := [][]string{{"  TRIED", "RUNS", "MEDIAN", "RANGE", "TESTS", "COMPILED", "LOAD", "POWER", "AGAINST FIRST"}}
	baseline := variants.values[variants.names[0]]
	for i, name := range variants.names {
		runs := variants.values[name]
		verdict := unknown
		if i > 0 {
			verdict = against(baseline, runs)
		}
		fastest, slowest := fastestAndSlowest(runs)
		rows = append(rows, []string{"  " + name, strconv.Itoa(len(runs)), duration(store.MedianTook(runs)),
			duration(fastest) + "-" + duration(slowest), medianTesting(runs), distinct(runs, compiled, " "),
			medianLoad(runs), distinct(runs, powerText, "+"), verdict})
	}
	return table(out, rows, "RUNS", "MEDIAN", "RANGE", "TESTS", "COMPILED", "LOAD")
}

func against(baseline, runs []store.Run) string {
	change := (store.MedianTook(runs).Seconds()/store.MedianTook(baseline).Seconds() - 1) * 100
	verdict := fmt.Sprintf("%+.0f%%", change)

	fastest, slowest := fastestAndSlowest(runs)
	baselineFastest, baselineSlowest := fastestAndSlowest(baseline)
	if min(len(runs), len(baseline)) < enoughRuns {
		verdict += fmt.Sprintf("  (too few runs: need %d of each)", enoughRuns)
	} else if fastest <= baselineSlowest && baselineFastest <= slowest {
		verdict += "  (ranges overlap: may be noise)"
	}

	var reasons []string
	both := slices.Concat(baseline, runs)
	if distinct(runs, powerText, "+") != distinct(baseline, powerText, "+") ||
		slices.ContainsFunc(both, store.Run.PowerChanged) {
		reasons = append(reasons, differentPower)
	}
	if slices.ContainsFunc(both, func(r store.Run) bool { return r.Busy.Valid }) {
		reasons = append(reasons, busyRun)
	}
	if len(reasons) > 0 {
		verdict += " " + notComparable(reasons)
	}
	return verdict
}

func fastestAndSlowest(runs []store.Run) (fastest, slowest time.Duration) {
	byTime := func(a, b store.Run) int { return cmp.Compare(a.Took, b.Took) }
	return slices.MinFunc(runs, byTime).Took, slices.MaxFunc(runs, byTime).Took
}

func medianTesting(runs []store.Run) string {
	var times []time.Duration
	for _, r := range runs {
		if r.Testing.Valid {
			times = append(times, r.Testing.V)
		}
	}
	if len(times) == 0 {
		return unknown
	}
	return duration(store.Median(times))
}

func medianLoad(runs []store.Run) string {
	var loads []float64
	for _, r := range runs {
		if r.Load.Valid {
			loads = append(loads, r.Load.V)
		}
	}
	if len(loads) == 0 {
		return unknown
	}
	return fmt.Sprintf("%.0f", store.Median(loads))
}

func distinct(runs []store.Run, describe func(store.Run) string, separator string) string {
	seen := map[string]bool{}
	for _, r := range runs {
		seen[describe(r)] = true
	}
	return strings.Join(slices.Sorted(maps.Keys(seen)), separator)
}

type detail struct{ name, value string }

func details(r store.Run) []detail {
	return []detail{
		{"started", r.Started},
		{"command", r.Command},
		{"label", orUnknown(r.Label.V, r.Label.Valid)},
		{"repo", orUnknown(r.Repo, true)},
		{"branch", orUnknown(r.Branch, true)},
		{"sha", orUnknown(r.SHA, true)},
		{"dirty", strconv.Itoa(r.Dirty)},
		{"result", resultText(r)},
		{"took", duration(r.Took)},
		{"tests", testTime(r)},
		{"quiet", orUnknown(duration(r.LongestQuiet.V), r.LongestQuiet.Valid)},
		{"waited", duration(r.Waited)},
		{"load", loadRange(r)},
		{"others", otherCoresRange(r)},
		{"mostly", orUnknown(r.OtherPrograms.V, r.OtherPrograms.Valid)},
		{"swap", orUnknown(fmt.Sprintf("%.0f MB", r.SwapPeakMB.V), r.SwapPeakMB.Valid)},
		{"power", powerText(r)},
		{"queue", orUnknown(r.Queue.V, r.Queue.Valid)},
		{"busy", orUnknown(r.Busy.V, r.Busy.Valid)},
		{"compiled", compiled(r)},
	}
}

func show(out io.Writer, s *store.Store, args []string) error {
	ids, err := parseIDs(args, 1, 1)
	if err != nil {
		return err
	}
	r, err := s.Find(ids[0])
	if err != nil {
		return err
	}
	targets, err := s.Targets(r.ID)
	if err != nil {
		return err
	}
	var text strings.Builder
	for _, d := range details(r) {
		_, _ = fmt.Fprintf(&text, "%-9s %s\n", d.name, d.value)
	}
	if len(targets) > 0 {
		text.WriteString("\nslowest targets (summed over projects that build in parallel):\n")
	}
	for _, t := range targets {
		_, _ = fmt.Fprintf(&text, "  %7s  %s\n", duration(t.Took), t.Name)
	}
	_, err = io.WriteString(out, text.String())
	return err
}

func diff(out io.Writer, s *store.Store, args []string) error {
	ids, err := parseIDs(args, 2, 2)
	if err != nil {
		return err
	}
	header := []string{""}
	columns := make([][]detail, len(ids))
	var targets orderedGroups[[2]time.Duration]
	for i, id := range ids {
		r, err := s.Find(id)
		if err != nil {
			return err
		}
		slowest, err := s.Targets(id)
		if err != nil {
			return err
		}
		header = append(header, fmt.Sprintf("run %d", id))
		columns[i] = details(r)
		for _, t := range slowest {
			targets.update(t.Name, func(both [2]time.Duration) [2]time.Duration {
				both[i] = t.Took
				return both
			})
		}
	}

	rows := [][]string{header}
	for i, d := range columns[0] {
		rows = append(rows, []string{d.name, last(d.value, shownDiffValue), last(columns[1][i].value, shownDiffValue)})
	}
	slowest := func(name string) time.Duration { return max(targets.values[name][0], targets.values[name][1]) }
	slices.SortStableFunc(targets.names, func(a, b string) int { return cmp.Compare(slowest(b), slowest(a)) })
	for _, name := range targets.names {
		row := []string{name}
		for _, took := range targets.values[name] {
			row = append(row, orUnknown(duration(took), took > 0))
		}
		rows = append(rows, row)
	}
	return table(out, rows)
}

func setLabel(out io.Writer, s *store.Store, args []string) error {
	folder, err := workingFolder()
	if err != nil {
		return err
	}
	repo := checkout(folder)
	switch {
	case slices.Equal(args, []string{"--off"}):
		err = s.ClearLabel(repo)
	case len(args) > 0 && strings.HasPrefix(args[0], "-"):
		return usageError("'try' takes a label or --off")
	case len(args) > 0:
		err = s.SetLabel(repo, strings.Join(args, " "))
	}
	if err != nil {
		return err
	}
	label, err := s.DefaultLabel(repo)
	if err != nil {
		return err
	}
	if label.Valid {
		_, err = fmt.Fprintf(out, "runs in %s are labelled: %s\n", repo, label.V)
	} else {
		_, err = fmt.Fprintf(out, "runs in %s have no label\n", repo)
	}
	return err
}

func drop(out io.Writer, s *store.Store, args []string) error {
	ids, err := parseIDs(args, 1, 1)
	if err != nil {
		return err
	}
	if err := s.Drop(ids[0]); err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "deleted run %d\n", ids[0])
	return err
}

func showQueue(out io.Writer, args []string) error {
	if len(args) > 0 {
		return usageError("'queue' takes no arguments")
	}
	folder, err := home()
	if err != nil {
		return err
	}
	q, err := queue.Open(folder)
	if err != nil {
		return err
	}
	tickets, err := q.Tickets()
	if err != nil {
		return err
	}
	return printQueue(out, tickets, time.Now())
}

type moment struct {
	in      time.Duration
	unknown bool
}

func (m moment) compare(other moment) int {
	switch {
	case m.unknown == other.unknown:
		return cmp.Compare(m.in, other.in)
	case m.unknown:
		return 1
	}
	return -1
}

func startOf(t queue.Ticket, earlier []queue.Ticket, ends []moment) moment {
	var after, sharing []moment
	slots := t.Limit
	for i, other := range earlier {
		switch {
		case t.Excludes(other):
			after = append(after, ends[i])
		case t.Lane == other.Lane:
			sharing = append(sharing, ends[i])
			slots = min(slots, other.Limit)
		}
	}
	if len(sharing) >= slots {
		slices.SortFunc(sharing, moment.compare)
		after = append(after, sharing[len(sharing)-slots])
	}
	return slices.MaxFunc(append(after, moment{}), moment.compare)
}

func printQueue(out io.Writer, tickets []queue.Ticket, now time.Time) error {
	if len(tickets) == 0 {
		_, err := fmt.Fprintln(out, "the queue is empty")
		return err
	}
	rows := [][]string{{"PID", "STATE", "QUEUE", "FOR", "EXPECTED", "STARTS IN", "COMMAND", "FOLDER"}}
	ends := make([]moment, len(tickets))
	for i, t := range tickets {
		starts := unknown
		if t.State == queue.Waiting {
			start := startOf(t, tickets[:i], ends)
			starts = "~" + duration(start.in)
			if start.unknown {
				starts = "unknown"
			}
			ends[i] = moment{start.in + t.Expected, start.unknown}
		} else {
			left := t.Expected - now.Sub(t.Since)
			ends[i] = moment{left, left < 0}
		}
		pid := t.PID
		if t.State == queue.Leftover && len(t.Started) > 0 {
			pid = t.Started[0].PID
		}
		state := string(t.State)
		if t.State == queue.Stalled {
			state += " " + duration(now.Sub(t.QuietSince))
		}
		rows = append(rows, []string{strconv.Itoa(pid), state, string(t.Lane), duration(now.Sub(t.Since)),
			fmt.Sprintf("~%s (%s)", duration(t.Expected), t.Source), starts, first(t.Command, shownQueuedLine), t.Folder})
	}
	return table(out, rows, "PID", "FOR", "STARTS IN")
}
