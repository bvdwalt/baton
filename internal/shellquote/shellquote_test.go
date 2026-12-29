package shellquote

import (
	"slices"
	"testing"
)

func TestJoinQuotesLikePython(t *testing.T) {
	for want, args := range map[string][]string{
		`dotnet build X.csproj -p:A=1`:        {"dotnet", "build", "X.csproj", "-p:A=1"},
		`dotnet test --filter 'Name~A|B'`:     {"dotnet", "test", "--filter", "Name~A|B"},
		`sh -c 'echo '"'"'hi'"'"''`:           {"sh", "-c", "echo 'hi'"},
		`a '' '~' 'é' 'x y' '$x' 'a` + "\nb'": {"a", "", "~", "é", "x y", "$x", "a\nb"},
	} {
		if got := Join(args); got != want {
			t.Errorf("Join(%q) = %s, want %s", args, got, want)
		}
	}
}

func TestSplit(t *testing.T) {
	for line, want := range map[string][]string{
		"":                        nil,
		"  a \t b\n":              {"a", "b"},
		`a\ b "c \"d\" \\ \e" ''`: {"a b", `c "d" \ \e`, ""},
		`x'y'"z"`:                 {"xyz"},
	} {
		got, err := Split(line)
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("Split(%q) = %q, %v, want %q", line, got, err, want)
		}
	}
	for _, line := range []string{`'a`, `"a`, `a\`, `"a\"`} {
		if _, err := Split(line); err == nil {
			t.Errorf("Split(%q) did not fail", line)
		}
	}
}

func FuzzSplitUndoesJoin(f *testing.F) {
	f.Add("a", "it's", `"\`)
	f.Fuzz(func(t *testing.T, a, b, c string) {
		args := []string{a, b, c}
		got, err := Split(Join(args))
		if err != nil || !slices.Equal(got, args) {
			t.Errorf("Split(Join(%q)) = %q, %v", args, got, err)
		}
	})
}
