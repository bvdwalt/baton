package dotnet

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jigsmiths/baton/internal/process"
)

func TestFindBuild(t *testing.T) {
	run := process.Process{PID: 1, Args: "dotnet run --project app"}
	child := func(args string) process.Process { return process.Process{PID: 2, Parent: 1, Args: args} }
	for _, test := range []struct {
		processes []process.Process
		want      bool
	}{
		{[]process.Process{{Args: "dotnet build other"}}, true},
		{[]process.Process{{Args: "/sdk/dotnet test"}}, true},
		{[]process.Process{{Args: "dotnet vstest a.dll"}}, true},
		{[]process.Process{{Args: "/sdk/dotnet exec /sdk/10/MSBuild.dll a.csproj"}}, true},
		{[]process.Process{{Args: "/sdk/dotnet /sdk/10/MSBuild.dll a.csproj"}}, true},
		{[]process.Process{run}, true},
		{[]process.Process{run, child("/bin/sh -c generate /src/obj/Debug/client.cs")}, true},
		{[]process.Process{run, child("/src/app/bin/Debug/net10.0/app")}, false},
		{[]process.Process{run, child("/src/artifacts/bin/app/debug_net10.0/app")}, false},
		{[]process.Process{{Args: "dotnet watch --project app"}}, false},
		{[]process.Process{{Args: "baton dotnet build X"}}, false},
		{[]process.Process{{Args: "dotnet build-server shutdown"}}, false},
	} {
		if _, got := FindBuild(test.processes); got != test.want {
			t.Errorf("%v: got %v", test.processes, got)
		}
	}
}

func TestSkipsQueue(t *testing.T) {
	for line, want := range map[string]bool{
		"dotnet":               true,
		"dotnet run":           true,
		"dotnet --info":        true,
		"dotnet build":         false,
		"/x/dotnet run":        true,
		"/x/dotnet watch":      true,
		"/x/dotnet --info":     true,
		"/x/dotnet build":      false,
		"/x/dotnet/script run": false,
		"npm run":              false,
	} {
		if got := SkipsQueue(strings.Fields(line)); got != want {
			t.Errorf("%s: got %v", line, got)
		}
	}
}

func TestTuningOptions(t *testing.T) {
	for line, want := range map[string]struct{ work, options string }{
		"dotnet build X":                        {"dotnet build X", ""},
		"dotnet build X -p:A=1 -v q":            {"dotnet build X", "-p:A=1"},
		"dotnet build X --property A=1":         {"dotnet build X", "-p:A=1"},
		"dotnet build X /P:A=1 -maxcpucount:4":  {"dotnet build X", "-p:A=1 -m:4"},
		"dotnet build -m X -bl":                 {"dotnet build X", "-m"},
		"dotnet test X -c Release -- -p:A=1 -v": {"dotnet test X -c Release -- -p:A=1 -v", ""},
		"dotnet build X -v":                     {"dotnet build X", ""},
		"/x/dotnet build X -p:A=1 -v q":         {"/x/dotnet build X", "-p:A=1"},
		"npm run -p A=1":                        {"npm run -p A=1", ""},
	} {
		command := strings.Fields(line)
		work, options := strings.Join(WithoutTuning(command), " "), strings.Join(BuildOptions(command), " ")
		if work != want.work || options != want.options {
			t.Errorf("%s: got %q and %q, want %q and %q", line, work, options, want.work, want.options)
		}
	}
}

func TestPerformanceLogIsOnlyAddedWhereMSBuildReadsIt(t *testing.T) {
	const summary = " -flp9:LogFile=/t/performance.log;Verbosity=quiet;PerformanceSummary"
	const binary = " -bl:/t/performance.binlog"
	vsTest, testingPlatform := t.TempDir(), t.TempDir()
	config := []byte(`{ "test": { "runner": "Microsoft.Testing.Platform" } }`)
	if err := os.WriteFile(filepath.Join(testingPlatform, "global.json"), config, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ folder, line, want string }{
		{vsTest, "dotnet build X", "dotnet build X" + summary},
		{vsTest, "/x/dotnet build X", "/x/dotnet build X" + summary},
		{vsTest, "dotnet test X -- A=1", "dotnet test X" + summary + " -- A=1"},
		{vsTest, "dotnet test a.dll", "dotnet test a.dll"},
		{vsTest, "dotnet ef update", "dotnet ef update"},
		{vsTest, "just build", "just build"},
		{vsTest, "dotnet", "dotnet"},
		{testingPlatform, "dotnet build X", "dotnet build X" + summary},
		{testingPlatform, "dotnet test X -- -bl", "dotnet test X" + binary + " -- -bl"},
		{testingPlatform, "dotnet test X -bl:mine", "dotnet test X -bl:mine"},
		{testingPlatform, "dotnet test a.dll", "dotnet test a.dll"},
	} {
		if got := strings.Join(LogPerformance(strings.Fields(c.line), c.folder, "/t").Command, " "); got != c.want {
			t.Errorf("%s: got %s, want %s", c.line, got, c.want)
		}
	}
}

func TestParsePerformance(t *testing.T) {
	p := parsePerformance(`
Project Performance Summary:
   999 ms  a.csproj  1 calls
Target Performance Summary:
   900 ms  ResolveProjectReferences  3 calls
   20 ms  CoreCompile  2 calls
   30 ms  CoreCompile  1 calls
   2000 ms  VSTest  1 calls
Task Performance Summary:
   9 ms  Csc  2 calls
`)
	projects, known := p.Projects()
	testing, tested := p.Testing()
	if projects != 3 || !known || p.Compiled() != 2 || testing != 2*time.Second || !tested {
		t.Errorf("got %d %v, %d, %v %v", projects, known, p.Compiled(), testing, tested)
	}
	want := []Target{{"VSTest", 2 * time.Second, 1}, {"CoreCompile", 50 * time.Millisecond, 3}}
	if got := p.Slowest(20); !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	if _, known := (Performance{}).Projects(); known {
		t.Error("a missing summary has a project count")
	}
}

func TestSDKEnvironment(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	sdk := filepath.Join(dir, ".dotnet")
	project := filepath.Join(dir, "repo", "src")
	for _, folder := range []string{filepath.Join(sdk, "sdk", "98.0.100"), project} {
		if err := os.MkdirAll(folder, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write := func(path, text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(sdk, Name), "")
	config := filepath.Join(dir, "repo", "global.json")

	write(config, `{ "sdk": { "version": "98.0.100" } }`)
	env, err := SDKEnvironment(project)
	if err != nil || env["DOTNET_ROOT"] != sdk || !strings.HasPrefix(env["PATH"], sdk+":") {
		t.Errorf("got %v, %v", env, err)
	}
	write(config, `{ "sdk": { "version": "97.0.100" } }`)
	if _, err := SDKEnvironment(project); err == nil {
		t.Error("a missing SDK gave no error")
	}
	write(config, `{ "msbuild-sdks": {} }`)
	if env, err := SDKEnvironment(project); len(env) > 0 || err != nil {
		t.Errorf("without a version: got %v, %v", env, err)
	}
}
