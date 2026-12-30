package main

import (
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/jigsmiths/baton/internal/dotnet"
)

const denial = "Run dotnet through baton: `baton dotnet %s ...` with the same arguments. baton runs one dotnet command " +
	"at a time across all sessions and saves the timing. The command may have to wait, so run it in the background or " +
	"with a 10 minute timeout."

type hookInput struct {
	ToolName  string `json:"tool_name"`
	ToolInput struct {
		Command string `json:"command"`
	} `json:"tool_input"`
}

type hookOutput struct {
	Specific hookDecision `json:"hookSpecificOutput"`
}

type hookDecision struct {
	Event    string `json:"hookEventName"`
	Decision string `json:"permissionDecision"`
	Reason   string `json:"permissionDecisionReason"`
}

// runHook prints nothing when Claude Code's normal permission rules should decide.
func runHook(in io.Reader, out io.Writer) error {
	var input hookInput
	if err := json.NewDecoder(in).Decode(&input); err != nil {
		return fmt.Errorf("read hook input: %w", err)
	}
	if input.ToolName != "Bash" {
		return nil
	}
	verb, found := unqueuedBuild(input.ToolInput.Command)
	if !found {
		return nil
	}
	return json.NewEncoder(out).Encode(hookOutput{hookDecision{"PreToolUse", "deny", fmt.Sprintf(denial, verb)}})
}

var (
	assignment = regexp.MustCompile(`^\w+\+?=`)
	runsString = regexp.MustCompile(`^-[a-z]*c$`)

	shellKeywords = []string{"if", "then", "elif", "else", "while", "until", "do", "!", "{"}
	shells        = []string{"bash", "sh", "zsh", "dash", "fish"}
	helpOptions   = []string{"--help", "-h", "-?"}
	commandLookup = []string{"-v", "-V"}
)

type wrapper struct {
	flags            string
	valueOptions     string
	longFlags        []string
	longValueOptions []string
	operands         int
}

var wrappers = map[string]wrapper{
	"caffeinate": {flags: "dimsu", valueOptions: "tw"},
	"command":    {flags: "p"},
	"env":        {flags: "0iv", valueOptions: "CPu"},
	"exec":       {flags: "cl", valueOptions: "a"},
	"nice":       {valueOptions: "n"},
	"nohup":      {},
	"stdbuf":     {valueOptions: "eio"},
	"sudo": {
		flags:            "ABEHNPSbikns",
		valueOptions:     "CDRTUghpu",
		longFlags:        []string{"background", "login", "non-interactive", "preserve-env", "set-home", "shell", "stdin"},
		longValueOptions: []string{"chdir", "group", "host", "prompt", "user"},
	},
	"time": {flags: "ahlp", valueOptions: "o"},
	"timeout": {
		flags:            "fpv",
		valueOptions:     "ks",
		longFlags:        []string{"foreground", "preserve-status", "verbose"},
		longValueOptions: []string{"kill-after", "signal"},
		operands:         1,
	},
	"xargs": {flags: "0oprtx", valueOptions: "EIJLPRSns"},
}

func unqueuedBuild(line string) (verb string, found bool) {
	for _, words := range shellCommands(line) {
		if verb, found := inspectCommand(words); found {
			return verb, true
		}
	}
	return "", false
}

func inspectCommand(words []string) (verb string, found bool) {
	for len(words) > 0 && (assignment.MatchString(words[0]) || slices.Contains(shellKeywords, words[0])) {
		words = words[1:]
	}
	if len(words) == 0 {
		return "", false
	}

	name, args := filepath.Base(words[0]), words[1:]
	wrapper, wraps := wrappers[name]
	switch {
	case name == "command" && len(args) > 0 && slices.Contains(commandLookup, args[0]):
		return "", false
	case wraps:
		remaining, allOptionsKnown := wrapper.skipArguments(args)
		if !allOptionsKnown {
			return inspectEveryWord(remaining)
		}
		return inspectCommand(remaining)
	case slices.Contains(shells, name):
		i := slices.IndexFunc(args, runsString.MatchString)
		if i >= 0 && i+1 < len(args) {
			return unqueuedBuild(args[i+1])
		}
	case name == "eval":
		return unqueuedBuild(strings.Join(args, " "))
	case name == dotnet.Name && dotnet.Builds(args) && !slices.ContainsFunc(args, isHelpOption):
		return args[0], true
	}
	return "", false
}

func isHelpOption(arg string) bool { return slices.Contains(helpOptions, arg) }

func (w wrapper) skipArguments(args []string) (remaining []string, allOptionsKnown bool) {
	for len(args) > 0 && strings.HasPrefix(args[0], "-") {
		option := args[0]
		if option == "--" {
			args = args[1:]
			break
		}
		valueFollows, known := w.parseOption(option)
		if !known {
			return args, false
		}
		args = args[1:]
		if valueFollows && len(args) > 0 {
			args = args[1:]
		}
	}
	return args[min(w.operands, len(args)):], true
}

func (w wrapper) parseOption(option string) (valueFollows, known bool) {
	if long, isLong := strings.CutPrefix(option, "--"); isLong {
		name, _, hasValue := strings.Cut(long, "=")
		takesValue := slices.Contains(w.longValueOptions, name)
		return takesValue && !hasValue, takesValue || slices.Contains(w.longFlags, name)
	}
	letters := option[1:]
	for i, letter := range letters {
		if strings.ContainsRune(w.valueOptions, letter) {
			return i == len(letters)-1, true
		}
		if !strings.ContainsRune(w.flags, letter) {
			return false, false
		}
	}
	return false, true
}

// An unknown option may take a value, so any word that could start a build counts. This can deny a harmless command.
func inspectEveryWord(args []string) (verb string, found bool) {
	for i, arg := range args {
		if name := filepath.Base(arg); name == "baton" || name == shortName {
			return "", false
		}
		if verb, found := unqueuedBuild(arg); found {
			return verb, true
		}
		if startsCommand(arg) {
			if verb, found := inspectCommand(args[i:]); found {
				return verb, true
			}
		}
	}
	return "", false
}

func startsCommand(word string) bool {
	name := filepath.Base(word)
	_, wraps := wrappers[name]
	return wraps || name == dotnet.Name || name == "eval" || slices.Contains(shells, name)
}
