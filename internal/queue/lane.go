package queue

import (
	"fmt"
	"path/filepath"
	"regexp"
)

type Lane string

const (
	Alone  Lane = "alone"
	Dotnet Lane = "dotnet"
	NPM    Lane = "npm"
)

const DefaultLimit = 1

var (
	lanes    = map[string]Lane{"dotnet": Dotnet, "npm": NPM, "npx": NPM, "pnpm": NPM, "yarn": NPM}
	laneName = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
)

// LaneOf returns Alone for a command it does not know, such as a just recipe, because that may start anything.
func LaneOf(command []string) Lane {
	if lane, known := lanes[filepath.Base(command[0])]; known {
		return lane
	}
	return Alone
}

func ParseLane(name string) (Lane, error) {
	if !laneName.MatchString(name) {
		return "", fmt.Errorf("%q is not a queue name: use lowercase letters, digits and dashes", name)
	}
	return Lane(name), nil
}

func (l Lane) Conflicts(other Lane) bool { return l == other || l == Alone || other == Alone }

// Covers tells whether a run that has its turn in l may start one in other without waiting.
func (l Lane) Covers(other Lane) bool { return l == Alone || l == other }
