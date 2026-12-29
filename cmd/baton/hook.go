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
	wrappers      = []string{
		"caffeinate", "command", "env", "exec", "nice", "nohup", "stdbuf", "sudo", "timeout", "xargs",
	}
	commandLookup = []string{"-v", "-V"}
)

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
	switch {
	case name == "time":
		for len(args) > 0 && strings.HasPrefix(args[0], "-") {
			args = args[1:]
		}
		return inspectCommand(args)
	case name == "command" && len(args) > 0 && slices.Contains(commandLookup, args[0]):
		return "", false
	case slices.Contains(wrappers, name):
		return inspectWrapped(args)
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

// A wrapper's options may take values, so any word that could start a build counts. This can deny a harmless command.
func inspectWrapped(args []string) (verb string, found bool) {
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
	return name == dotnet.Name || name == "eval" || slices.Contains(shells, name) || slices.Contains(wrappers, name)
}
