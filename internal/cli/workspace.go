package cli

import (
	"os"
	"slices"
	"strings"

	"github.com/djapy/spec-delivery/internal/project"
)

type workspace struct {
	root  string
	dir   *os.Root
	names []string
}

func openWorkspace(root string, args []string) (workspace, error) {
	resolved, err := resolveRoot(root)
	if err != nil {
		return workspace{}, err
	}

	names, err := selectChanges(resolved, args)
	if err != nil {
		return workspace{}, err
	}

	dir, err := project.Open(resolved)
	if err != nil {
		return workspace{}, ExitError{Code: CodeReadError, Err: err}
	}
	return workspace{root: resolved, dir: dir, names: names}, nil
}

func resolveRoot(root string) (string, error) {
	if root != "" {
		resolved, err := project.Root(root)
		if err != nil {
			return "", ExitError{Code: CodeNoRoot, Err: err}
		}
		return resolved, nil
	}

	wd, err := os.Getwd()
	if err != nil {
		return "", exitf(CodeIOError, "рабочий каталог: %w", err)
	}
	resolved, err := project.FindRoot(wd)
	if err != nil {
		return "", ExitError{Code: CodeNoRoot, Err: err}
	}
	return resolved, nil
}

func selectChanges(root string, args []string) ([]string, error) {
	names, err := project.ChangeNames(root)
	if err != nil {
		return nil, ExitError{Code: CodeReadError, Err: err}
	}
	if len(args) == 0 {
		return names, nil
	}
	if !slices.Contains(names, args[0]) {
		return nil, exitf(CodeNotFound, "change %q не найден. Есть: %s", args[0], strings.Join(names, ", "))
	}
	return []string{args[0]}, nil
}
