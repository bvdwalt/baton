package dotnet

import (
	"regexp"
	"slices"
	"strings"
)

// MSBuild ignores the case of these options.
var tuningOption = regexp.MustCompile(
	`(?i)^(?:--?|/)(p|property|bl|binaryLogger|v|verbosity|clp|consoleLoggerParameters|m|maxCpuCount)(?:[:=](.*))?$`)

type option struct {
	name  string
	value string
}

func WithoutTuning(command []string) []string {
	work, _ := splitTuning(command)
	return work
}

// BuildOptions returns the properties and node count, which make runs of the same command incomparable.
func BuildOptions(command []string) []string {
	_, tuning := splitTuning(command)
	var options []string
	for _, o := range tuning {
		switch o.name {
		case "p", "property":
			options = append(options, "-p:"+o.value)
		case "m", "maxcpucount":
			options = append(options, strings.TrimSuffix("-m:"+o.value, ":"))
		}
	}
	return options
}

func splitTuning(command []string) (work []string, tuning []option) {
	if len(command) == 0 || command[0] != Name {
		return command, nil
	}
	end := len(command)
	if i := slices.Index(command, "--"); i >= 0 {
		end = i
	}
	for i := 0; i < end; i++ {
		match := tuningOption.FindStringSubmatchIndex(command[i])
		if match == nil {
			work = append(work, command[i])
			continue
		}
		o := option{name: strings.ToLower(command[i][match[2]:match[3]])}
		hasValue := match[4] >= 0
		if hasValue {
			o.value = command[i][match[4]:match[5]]
		} else if takesNextArgument(o.name) && i+1 < end {
			i++
			o.value = command[i]
		}
		tuning = append(tuning, o)
	}
	return append(work, command[end:]...), tuning
}

func takesNextArgument(name string) bool {
	return slices.Contains([]string{"p", "property", "v", "verbosity"}, name)
}
