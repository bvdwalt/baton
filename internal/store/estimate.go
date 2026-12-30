package store

import (
	"database/sql"
	"slices"
	"time"

	"github.com/jigsmiths/baton/internal/dotnet"
	"github.com/jigsmiths/baton/internal/shellquote"
)

const (
	unknownDuration = 5 * time.Minute
	estimateFrom    = 5
	estimateSearch  = 500
)

type Estimate struct {
	Took   time.Duration
	Source string
}

func Guess() Estimate { return Estimate{unknownDuration, "a guess"} }

func (s *Store) Estimate(command []string, project, key string, power sql.Null[string]) (Estimate, error) {
	runs, err := s.LatestSuccessful(estimateSearch)
	if err != nil {
		return Guess(), err
	}
	options := shellquote.Join(dotnet.BuildOptions(command))
	var same, similar []Run
	for _, r := range runs {
		if r.ProjectFolder == project && r.Key == key && r.BuildOptions() == options {
			same = append(same, r)
		}
		if sameVerb(r, command) {
			similar = append(similar, r)
		}
	}
	for _, found := range []struct {
		runs   []Run
		source string
	}{{same, "earlier runs"}, {similar, "similar runs"}} {
		if len(found.runs) > 0 {
			nearest := found.runs
			if comparable := OnPower(nearest, power); len(comparable) > 0 {
				nearest = comparable
			}
			if undisturbed := withoutOverlap(nearest); len(undisturbed) > 0 {
				nearest = undisturbed
			}
			return Estimate{MedianTook(nearest[:min(estimateFrom, len(nearest))]), found.source}, nil
		}
	}
	return Guess(), nil
}

func sameVerb(r Run, command []string) bool {
	if !dotnet.Is(command) || len(command) < 2 {
		return false
	}
	other, err := shellquote.Split(r.Command)
	return err == nil && dotnet.Is(other) && len(other) > 1 && other[1] == command[1]
}

func OnPower(runs []Run, power sql.Null[string]) []Run {
	var found []Run
	for _, r := range runs {
		if r.Power == power && !r.PowerChanged() {
			found = append(found, r)
		}
	}
	return found
}

func withoutOverlap(runs []Run) []Run {
	return slices.DeleteFunc(slices.Clone(runs), func(r Run) bool { return r.Busy.Valid })
}

func MedianTook(runs []Run) time.Duration {
	times := make([]time.Duration, len(runs))
	for i, r := range runs {
		times[i] = r.Took
	}
	return Median(times)
}

func Median[T time.Duration | float64](values []T) T {
	sorted := slices.Sorted(slices.Values(values))
	middle := len(sorted) / 2
	if len(sorted)%2 == 1 {
		return sorted[middle]
	}
	return (sorted[middle-1] + sorted[middle]) / 2
}
