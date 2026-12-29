package process

import (
	"maps"
	"os/exec"
	"syscall"
	"testing"
	"time"
)

func TestParseCPUTime(t *testing.T) {
	for text, want := range map[string]time.Duration{
		"0:00.03":     30 * time.Millisecond,
		"117:45.50":   117*time.Minute + 45*time.Second + 500*time.Millisecond,
		"01:02:03":    time.Hour + 2*time.Minute + 3*time.Second,
		"2-01:00:00":  49 * time.Hour,
		"not a time":  0,
		"0:00.03 dev": 0,
	} {
		got, valid := parseCPUTime(text)
		if got != want || valid != (want > 0) {
			t.Errorf("%q: got %v, %v, want %v", text, got, valid, want)
		}
	}
}

func TestCPUOfCountsChildrenAndBuildServers(t *testing.T) {
	const listing = `
  1     0   9:00.00 launchd
 10     1   0:01.00 dotnet build X
 11    10   0:02.00 dotnet MSBuild.dll /nodemode:1
 12    11   0:03.00 VBCSCompiler -pipename:a
 20     1   0:04.00 VBCSCompiler -pipename:b
 30     1   0:05.00 unrelated
broken line
`
	own := CPUTimes{10: time.Second, 11: 2 * time.Second, 12: 3 * time.Second}
	others := CPUTimes{1: 9 * time.Minute, 20: 4 * time.Second, 30: 5 * time.Second}
	if got, rest := cpuOf(listing, 10, false); !maps.Equal(got, own) || !maps.Equal(rest, others) {
		t.Errorf("got %v and others %v, want %v and %v", got, rest, own, others)
	}
	own[20] = 4 * time.Second
	delete(others, 20)
	if got, rest := cpuOf(listing, 10, true); !maps.Equal(got, own) || !maps.Equal(rest, others) {
		t.Errorf("with build servers: got %v and others %v, want %v and %v", got, rest, own, others)
	}
}

func TestSince(t *testing.T) {
	const same, ended, reused, added = 1, 2, 3, 4
	earlier := CPUTimes{same: time.Second, ended: 9 * time.Second, reused: 5 * time.Second}
	for _, c := range []struct {
		now     CPUTimes
		used    time.Duration
		started bool
	}{
		{CPUTimes{same: 3 * time.Second}, 2 * time.Second, false},
		{CPUTimes{same: time.Second, reused: 2 * time.Second}, 2 * time.Second, true},
		{CPUTimes{same: time.Second, added: 4 * time.Second}, 4 * time.Second, true},
	} {
		if used, started := c.now.Since(earlier); used != c.used || started != c.started {
			t.Errorf("%v: got %v, %v, want %v, %v", c.now, used, started, c.used, c.started)
		}
	}
}

func TestMeasureCPUSeesABusyGrandchild(t *testing.T) {
	cmd := exec.Command("sh", "-c", "sh -c 'while :; do :; done' & echo $!; wait")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		processes, err := ListWithoutBuildServers()
		if err != nil {
			t.Error(err)
		}
		for _, pid := range tree(processes, cmd.Process.Pid) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
		_ = cmd.Wait()
	})
	if _, err := out.Read(make([]byte, 16)); err != nil {
		t.Fatal(err)
	}
	first, err := MeasureCPU(cmd.Process.Pid, false)
	if err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		now, err := MeasureCPU(cmd.Process.Pid, false)
		if err != nil {
			t.Fatal(err)
		}
		if used, _ := now.Own.Since(first.Own); used > 0 {
			return
		}
	}
	t.Error("the busy grandchild used no CPU time")
}
