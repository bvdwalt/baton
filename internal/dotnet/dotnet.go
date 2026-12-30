package dotnet

import (
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/jigsmiths/baton/internal/process"
)

const Name = "dotnet"

// WithoutNodeReuse makes MSBuild start its own nodes, so that a node never works for two runs.
const WithoutNodeReuse = "MSBUILDDISABLENODEREUSE=1"

var (
	msbuildVerbs = []string{"build", "test", "restore", "publish", "pack", "clean", "msbuild"}
	buildVerbs   = append([]string{"vstest", "format", "ef"}, msbuildVerbs...)

	startsBuild = regexp.MustCompile(`^(\S*/)?dotnet (` + strings.Join(buildVerbs, "|") + `)( |$)` +
		`|^(\S*/)?dotnet (exec )?(.*/)?MSBuild\.dll\b` +
		`|^(\S*/)?(dotnet-ef|testhost)\b`)
	startsApp = regexp.MustCompile(`^(\S*/)?dotnet run\b`)
	builtApp  = regexp.MustCompile(`(?i)/bin/([^/ ]+/)?(debug|release)[_/]`)
)

func Is(command []string) bool {
	return len(command) > 0 && filepath.Base(command[0]) == Name
}

func Builds(args []string) bool {
	return len(args) > 0 && slices.Contains(buildVerbs, args[0])
}

// 'run' and 'watch' can keep running for hours. Options such as --info return at once.
func SkipsQueue(command []string) bool {
	if !Is(command) {
		return false
	}
	return len(command) == 1 || command[1] == "run" || command[1] == "watch" || strings.HasPrefix(command[1], "-")
}

func FindBuild(processes []process.Process) (process.Process, bool) {
	// 'dotnet run' builds first and then starts the app as its child, which can keep running for hours.
	appStarted := map[int]bool{}
	for _, p := range processes {
		if builtApp.MatchString(p.Args) {
			appStarted[p.Parent] = true
		}
	}
	for _, p := range processes {
		if startsBuild.MatchString(p.Args) || startsApp.MatchString(p.Args) && !appStarted[p.PID] {
			return p, true
		}
	}
	return process.Process{}, false
}
