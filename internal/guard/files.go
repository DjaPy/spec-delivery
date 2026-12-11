package guard

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/djapy/spec-delivery/internal/change"
	"github.com/djapy/spec-delivery/internal/project"
	"github.com/djapy/spec-delivery/internal/tasksmd"
)

type fileInput struct {
	Path    string `json:"path"`
	Content string `json:"content"`
	Old     string `json:"old"`
	New     string `json:"new"`
}

func checkFileEvent(c Context, cwd string, e Event) (Result, error) {
	if e.Tool == ToolPatch {
		var patch patchInput
		if err := decode(bytes.NewReader(e.Input), &patch); err != nil {
			return Result{}, fmt.Errorf("прочитать текст правки: %w", err)
		}
		return checkPatch(c, cwd, patch.Text), nil
	}
	var input fileInput
	if err := decode(bytes.NewReader(e.Input), &input); err != nil {
		return Result{}, fmt.Errorf("прочитать параметры правки: %w", err)
	}
	name, result := writable(c, cwd, input.Path)
	if result.Decision != Allow || !isTasks(name) {
		return result, nil
	}
	return checkTasks(c, name, e.Tool, input), nil
}

func checkTasks(c Context, name, tool string, input fileInput) Result {
	expected := project.ArtifactPath(c.Change, change.TasksFile)
	if filepath.ToSlash(name) != expected {
		return otherTasks
	}
	root, err := project.Open(c.Worktree)
	if err != nil {
		return unknown
	}
	defer root.Close()
	before, err := project.ReadFile(root.FS(), expected)
	if err != nil {
		return unknown
	}
	after := []byte(input.Content)
	if tool == ToolEdit {
		if input.Old == "" || bytes.Count(before, []byte(input.Old)) != 1 {
			return unknown
		}
		after = bytes.Replace(before, []byte(input.Old), []byte(input.New), 1)
	}
	if c.RepeatReview && !sameRepeatMark(before, after) {
		return otherTasks
	}
	previous := tasksmd.ClearSectionMarks(before, c.Section)
	proposed := tasksmd.ClearSectionMarks(after, c.Section)
	if !bytes.Equal(previous, proposed) {
		return otherTasks
	}
	return allowed
}

func sameRepeatMark(before, after []byte) bool {
	previous, had := tasksmd.RepeatTask(before)
	proposed, has := tasksmd.RepeatTask(after)
	return had && has && previous.Box == proposed.Box
}

func isTasks(name string) bool {
	return strings.EqualFold(filepath.Base(name), change.TasksFile)
}

func writable(c Context, cwd, name string) (string, Result) {
	if name == "" || strings.ContainsRune(name, 0) {
		return "", unknown
	}
	if !inside(c.Worktree, cwd) {
		return "", outside
	}
	for _, part := range strings.Split(filepath.ToSlash(name), "/") {
		if part == ".." {
			return "", unknown
		}
	}
	rel, err := filepath.Rel(c.Worktree, join(cwd, name))
	if err != nil || rel == "." || !filepath.IsLocal(rel) {
		return "", outside
	}
	if blockedPath(rel) {
		return "", protected
	}
	if !ordinaryPath(c.Worktree, rel) {
		return "", unknown
	}
	return rel, allowed
}

func blockedPath(rel string) bool {
	for _, part := range strings.Split(strings.ToLower(filepath.ToSlash(rel)), "/") {
		switch part {
		case ".git", ".sdd", "sdd.yaml", "sdd.yml", ".codex", ".claude", ".pi", ".omp", "agents.md", "agent.md":
			return true
		}
	}
	return false
}

func ordinaryPath(root, rel string) bool {
	name := root
	for _, part := range strings.Split(filepath.ToSlash(rel), "/") {
		name = filepath.Join(name, part)
		info, err := os.Lstat(name)
		if errors.Is(err, fs.ErrNotExist) {
			return true
		}
		if err != nil || (!info.IsDir() && !info.Mode().IsRegular()) {
			return false
		}
		if info.Mode().IsRegular() {
			stat, ok := info.Sys().(*syscall.Stat_t)
			if !ok || stat.Nlink != 1 {
				return false
			}
		}
	}
	return true
}

func inside(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && filepath.IsLocal(rel)
}

func join(cwd, name string) string {
	if filepath.IsAbs(name) {
		return name
	}
	path := filepath.Join(cwd, name)
	return path
}
