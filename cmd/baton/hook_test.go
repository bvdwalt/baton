package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestUnqueuedBuild(t *testing.T) {
	for line, want := range map[string]string{
		`dotnet build X.csproj`:                        "build",
		`cd src && dotnet test --filter "A|B"`:         "test",
		`DOTNET_ROOT=/x /x/dotnet restore`:             "restore",
		`dotnet ef migrations add X`:                   "ef",
		`dotnet format --verify-no-changes`:            "format",
		`echo $(dotnet publish)`:                       "publish",
		`bash -lc 'dotnet build'`:                      "build",
		`if dotnet build; then echo ok; fi`:            "build",
		`nohup dotnet test > log 2>&1 &`:               "test",
		`timeout -s KILL 5 dotnet build`:               "build",
		`env -u X dotnet build`:                        "build",
		`sudo --user me -- dotnet build`:               "build",
		`env -C /src/dotnet dotnet build X`:            "build",
		`timeout 5 baton dotnet build X`:               "",
		`eval "dotnet build"`:                          "build",
		`baton dotnet build X; dotnet test`:            "test",
		`baton dotnet build X`:                         "",
		`nohup baton dotnet build X`:                   "",
		`dn build X`:                                   "",
		`baton -- sh -c "dotnet build"`:                "",
		`dotnet --version`:                             "",
		`dotnet --list-sdks`:                           "",
		`dotnet build --help`:                          "",
		`dotnet run --project app`:                     "",
		`dotnet tool list`:                             "",
		`dotnet`:                                       "",
		`just build`:                                   "",
		`grep -r "dotnet build" .`:                     "",
		`sudo grep dotnet f`:                           "",
		`git commit -m 'use dotnet; dotnet build now'`: "",
		"cat <<'EOF' > notes\ndotnet build\nEOF":       "",
		`command -v dotnet`:                            "",
		`which dotnet`:                                 "",
		`echo 'unfinished`:                             "",
		``:                                             "",
	} {
		if got, _ := unqueuedBuild(line); got != want {
			t.Errorf("%q: got %q, want %q", line, got, want)
		}
	}
}

func TestUnqueuedBuildAroundSubstitutions(t *testing.T) {
	heredoc := func(body, after string) string {
		return "gh pr create --body \"$(cat <<'EOF'\n" + body + "\nEOF\n)\"" + after
	}
	for line, want := range map[string]string{
		heredoc("1) run `dotnet build` first", ""):          "",
		heredoc("run `dotnet build` (or test) first", ""):   "",
		heredoc("don't stop", " && dotnet build"):           "build",
		heredoc("1) don't stop :)", " && dotnet build"):     "build",
		"echo $(cat <<EOF\n1) x\nEOF\ndotnet test) done":    "test",
		`echo "$(echo "$(dotnet pack)")"`:                   "pack",
		`echo $( (cd x; ls) ; dotnet build)`:                "build",
		`echo $( (cd x; ls) ) dotnet build`:                 "",
		`x=$(ls) dotnet build`:                              "build",
		"echo $((1 << 2))\ndotnet build":                    "build",
		"echo $(ls # it's a comment\n) && dotnet build":     "build",
		`echo "$(echo ')')" 'dotnet build' && dotnet clean`: "clean",
		`echo $(unfinished && dotnet build`:                 "build",
	} {
		if got, _ := unqueuedBuild(line); got != want {
			t.Errorf("%q: got %q, want %q", line, got, want)
		}
	}
}

func TestUnqueuedBuildAfterTime(t *testing.T) {
	for line, want := range map[string]string{
		`time dotnet build`:             "build",
		`time -p dotnet build`:          "build",
		`/usr/bin/time -l dotnet build`: "build",
		`time -p baton dotnet build`:    "",
		`time grep "dotnet build" f`:    "",
		`time -p`:                       "",
	} {
		if got, _ := unqueuedBuild(line); got != want {
			t.Errorf("%q: got %q, want %q", line, got, want)
		}
	}
}

func TestUnqueuedBuildAfterWrapperOptions(t *testing.T) {
	for line, want := range map[string]string{
		`/usr/bin/time -o out.txt dotnet build`:            "build",
		`/usr/bin/time -lo out.txt dotnet build`:           "build",
		`/usr/bin/time -oout.txt dotnet build`:             "build",
		`sudo -nu me FOO=1 dotnet build`:                   "build",
		`sudo --user=me dotnet build`:                      "build",
		`env -i -u X FOO=1 dotnet build`:                   "build",
		`env -S "dotnet build"`:                            "build",
		`nice -n 5 dotnet build`:                           "build",
		`nice -5 dotnet build`:                             "build",
		`timeout --signal KILL -k 5 10 dotnet build`:       "build",
		`xargs -n 1 -P4 dotnet build`:                      "build",
		`xargs -I {} sh -c "dotnet build {}"`:              "build",
		`stdbuf -oL -e 0 dotnet build`:                     "build",
		`caffeinate -dit 60 dotnet build`:                  "build",
		`exec -a name dotnet build`:                        "build",
		`command -p dotnet build`:                          "build",
		`nohup -- dotnet build`:                            "build",
		`sudo nice -n 5 timeout 10 dotnet build`:           "build",
		`sudo --unknown value dotnet build`:                "build",
		`sudo grep "dotnet build" f`:                       "",
		`sudo -u me grep "dotnet build" f`:                 "",
		`sudo --user me -- grep "dotnet build" f`:          "",
		`/usr/bin/time -o out.txt grep "dotnet build" f`:   "",
		`env -u X FOO=1 grep "dotnet build" f`:             "",
		`nice -n 5 grep "dotnet build" f`:                  "",
		`timeout -s KILL 5 grep "dotnet build" f`:          "",
		`timeout --foreground 5 grep "dotnet build" f`:     "",
		`xargs -0 -n 1 grep "dotnet build"`:                "",
		`caffeinate -i git commit -m "dotnet build works"`: "",
		`sudo -u me baton dotnet build`:                    "",
		`sudo -u`:                                          "",
		`timeout`:                                          "",
	} {
		if got, _ := unqueuedBuild(line); got != want {
			t.Errorf("%q: got %q, want %q", line, got, want)
		}
	}
}

func TestHookOutput(t *testing.T) {
	run := func(tool, command string) string {
		t.Helper()
		in, err := json.Marshal(map[string]any{"tool_name": tool, "tool_input": map[string]string{"command": command}})
		check(t, err)
		var out strings.Builder
		check(t, runHook(strings.NewReader(string(in)), &out))
		return out.String()
	}
	var got map[string]map[string]string
	check(t, json.Unmarshal([]byte(run("Bash", "dotnet test X")), &got))
	decision := got["hookSpecificOutput"]
	equal(t, "event", decision["hookEventName"], "PreToolUse")
	equal(t, "decision", decision["permissionDecision"], "deny")
	contains(t, decision["permissionDecisionReason"], "`baton dotnet test ...`")
	equal(t, "an allowed command", run("Bash", "baton dotnet test X"), "")
	equal(t, "another tool", run("Read", "dotnet test X"), "")
}

func FuzzShellCommands(f *testing.F) {
	f.Add("a \"$(b 'c')\" `d` <<E\nx\nE\n")
	f.Fuzz(func(_ *testing.T, s string) { unqueuedBuild(s) })
}
