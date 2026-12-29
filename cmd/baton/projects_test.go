package main

import (
	"os/exec"
	"path/filepath"
	"testing"
)

func TestProjectsWithTheSameCommandAreKeptApart(t *testing.T) {
	s := newSandbox(t)
	s.script("repo/work", "")
	s.baton("--try", "a", "sh", "work")

	s.repo = filepath.Join(s.dir, "other")
	check(t, exec.Command("git", "init", "-q", s.repo).Run())
	s.script("other/work", "")
	lacks(t, s.baton("--try", "b", "sh", "work").stderr, "last time")
	contains(t, s.baton("--try", "b", "sh", "work").stderr, "(run 2,")

	lacks(t, s.baton("history", "2").stdout, " a ")
	lacks(t, s.baton("impact", "2").stdout, " a ")
	contains(t, s.baton("impact").stdout, "Nothing to compare yet")
}

func TestWorktreesOfAProjectShareItsHistory(t *testing.T) {
	s := newSandbox(t)
	git := func(args ...string) {
		t.Helper()
		check(t, exec.Command("git", append([]string{"-C", s.repo}, args...)...).Run())
	}
	git("-c", "user.name=t", "-c", "user.email=t@example.invalid", "commit", "-q", "--allow-empty", "-m", "x")
	tree := filepath.Join(s.dir, "tree")
	git("worktree", "add", "-q", "--detach", tree)

	s.baton("--try", "main", "true")
	s.repo = tree
	contains(t, s.baton("--try", "tree", "true").stderr, "(run 1,")
	matches(t, s.baton("impact").stdout, `(?m)^  tree +1 `)
}
