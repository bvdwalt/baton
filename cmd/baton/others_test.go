package main

import (
	"testing"
)

const psWithFourBusyCores = `#!/bin/sh
case "$*" in
*time=*) echo "900 1 0:$((4 * ($(date +%s) - START))).00 /Apps/Busy Thing --secret" ;;
*comm=*) echo "900 /Apps/Busy Thing" ;;
esac
`

func TestRunShowsWhatOtherProcessesUsed(t *testing.T) {
	s := newSandbox(t)
	s.script("bin/ps", psWithFourBusyCores)
	s.vars = append(s.vars, "START=1700000000")
	stderr := s.baton("sleep", "3").stderr
	matches(t, stderr, `other processes used \d\.\d cores, mostly Busy Thing \d\.\d\n`)
	matches(t, s.baton("show", "1").stdout, `others +\d\.\d cores, peak \d\.\d\nmostly +Busy Thing \d\.\d\n`)
	matches(t, s.baton("history").stdout, `OTHERS .*\n.* \d\.\d `)
	lacks(t, s.baton("show", "1").stdout, "secret")
}

func TestQuietMachineIsNotMentioned(t *testing.T) {
	s := newSandbox(t)
	s.processes("900 1 0:01.00 idle\n")
	lacks(t, s.baton("sleep", "1.5").stderr, "other processes")
	matches(t, s.baton("show", "1").stdout, `others +0\.0 cores`)
}
