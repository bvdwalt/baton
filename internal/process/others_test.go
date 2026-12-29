package process

import (
	"maps"
	"testing"
	"time"
)

func TestOthers(t *testing.T) {
	const run, child, indexer, compiler, late = 1, 2, 3, 4, 5
	names := map[int]string{indexer: "indexer", compiler: "compiler", late: "compiler"}
	begin := time.Now()
	o := StartOthers(begin, Measurement{Own: CPUTimes{run: 0}, Others: CPUTimes{indexer: time.Hour}, ProgramNames: names})
	o.Add(begin.Add(10*time.Second), Measurement{Own: CPUTimes{run: 0, child: time.Second},
		Others: CPUTimes{indexer: time.Hour + 10*time.Second, compiler: 30 * time.Second}, ProgramNames: names})
	o.Finish(begin.Add(20*time.Second), Measurement{Others: CPUTimes{indexer: time.Hour + 20*time.Second,
		compiler: 40 * time.Second, child: time.Minute, late: time.Minute}, ProgramNames: names})

	average, peak, known := o.Cores()
	if average != 3 || peak != 4 || !known {
		t.Errorf("got %v cores, peak %v, %v, want 3, 4, true", average, peak, known)
	}
	if got, want := o.Top(1), "compiler 2.0"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if got, want := o.Top(9), "compiler 2.0, indexer 1.0"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestOthersWithAReusedPID(t *testing.T) {
	begin := time.Now()
	o := StartOthers(begin, Measurement{Others: CPUTimes{1: time.Hour}})
	o.Add(begin.Add(10*time.Second), Measurement{Others: CPUTimes{1: 5 * time.Second}})
	if average, _, _ := o.Cores(); average != 0.5 {
		t.Errorf("got %v cores, want 0.5", average)
	}
	if got, want := o.Top(1), "unnamed 0.5"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestOthersOfAVeryShortRunAreUnknown(t *testing.T) {
	begin := time.Now()
	o := StartOthers(begin, Measurement{Others: CPUTimes{1: 0}})
	o.Finish(begin.Add(shortestWindow/2), Measurement{Others: CPUTimes{1: time.Second}})
	if average, _, known := o.Cores(); known {
		t.Errorf("got %v cores for a very short run", average)
	}
}

func TestParseNames(t *testing.T) {
	got := parseNames("    1 /sbin/launchd\n  20 /Applications/Some App.app/Contents/MacOS/Some App\n 30 ps\nbroken\n")
	want := map[int]string{1: "launchd", 20: "Some App", 30: "ps"}
	if !maps.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}
