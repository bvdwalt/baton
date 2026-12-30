package main

import (
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strconv"

	"github.com/jigsmiths/baton/internal/queue"
	"github.com/jigsmiths/baton/internal/store"
)

const limitVariable = "BATON_LIMIT"

func showOrSetLimit(out io.Writer, s *store.Store, args []string) error {
	switch len(args) {
	case 0:
	case 2:
		lane, err := queue.ParseLane(args[0])
		if err != nil {
			return usageError(err.Error())
		}
		if lane == queue.Alone {
			return usageError(fmt.Sprintf("the queue %q always runs one command", queue.Alone))
		}
		runs, err := parseLimit(args[1])
		if err != nil {
			return err
		}
		if err := s.SetLimit(string(lane), runs); err != nil {
			return err
		}
	default:
		return usageError("'limit' takes a queue and a number, or nothing")
	}

	limits, err := s.Limits()
	if err != nil {
		return err
	}
	for _, lane := range []queue.Lane{queue.Dotnet, queue.NPM} {
		if _, saved := limits[string(lane)]; !saved {
			limits[string(lane)] = queue.DefaultLimit
		}
	}
	for _, lane := range slices.Sorted(maps.Keys(limits)) {
		if _, err := fmt.Fprintf(out, "%-6s  %d\n", lane, limits[lane]); err != nil {
			return err
		}
	}
	return nil
}

func parseLimit(text string) (int, error) {
	runs, err := strconv.Atoi(text)
	if err != nil || runs < 1 {
		return 0, usageError(fmt.Sprintf("a limit is a number above 0, not %q", text))
	}
	return runs, nil
}

func limitOf(lane queue.Lane) (int, error) {
	if lane == queue.Alone {
		return queue.DefaultLimit, nil
	}
	if text, set := os.LookupEnv(limitVariable); set {
		runs, err := parseLimit(text)
		if err != nil {
			return 0, usageError(limitVariable + ": " + err.Error())
		}
		return runs, nil
	}
	limit := queue.DefaultLimit
	err := withStore(func(s *store.Store) error {
		limits, err := s.Limits()
		if runs, saved := limits[string(lane)]; saved {
			limit = runs
		}
		return err
	})
	if err != nil {
		say("cannot read the limit, so this runs one at a time: %v", err)
	}
	return limit, nil
}
