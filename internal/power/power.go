// Package power tells which power source the machine uses, because a Mac on battery builds slower.
package power

import (
	"database/sql"
	"os/exec"
	"regexp"
	"strings"
)

var lowPowerMode = regexp.MustCompile(`lowpowermode\s+1`)

// Source has no value when the power source is unknown, for example on Linux.
func Source() sql.Null[string] {
	battery, err := exec.Command("pmset", "-g", "batt").Output()
	if err != nil {
		return sql.Null[string]{}
	}
	settings, err := exec.Command("pmset", "-g").Output()
	if err != nil {
		return sql.Null[string]{}
	}
	return parse(string(battery), string(settings))
}

func parse(battery, settings string) sql.Null[string] {
	var source string
	switch {
	case strings.Contains(battery, "'AC Power'"):
		source = "mains"
	case strings.Contains(battery, "'Battery Power'"):
		source = "battery"
	default:
		return sql.Null[string]{}
	}
	if lowPowerMode.MatchString(settings) {
		source += " low"
	}
	return sql.Null[string]{V: source, Valid: true}
}
