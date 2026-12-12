package project

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

const (
	OpenSpecDir = "openspec"
	ChangesDir  = "changes"
	ArchiveDir  = "archive"
)

var ErrNoRoot = errors.New("каталог openspec/ не найден")

// Root uses the given path without searching parent directories, so --root
// cannot silently select a different project higher in the directory tree.
func Root(fPath string) (string, error) {
	dir, err := filepath.Abs(fPath)
	if err != nil {
		return "", fmt.Errorf("путь %s: %w", fPath, err)
	}
	ok, err := hasOpenSpec(dir)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", fmt.Errorf("%w в %s", ErrNoRoot, dir)
	}
	return dir, nil
}

func FindRoot(start string) (string, error) {
	dir, err := filepath.Abs(start)
	if err != nil {
		return "", fmt.Errorf("путь %s: %w", start, err)
	}

	for {
		ok, err := hasOpenSpec(dir)
		if err != nil {
			return "", err
		}
		if ok {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("%w (поиск от %s)", ErrNoRoot, start)
		}
		dir = parent
	}
}

// hasOpenSpec propagates errors other than a missing directory. Treating an
// inaccessible directory as missing would silently continue the search upward.
func hasOpenSpec(dir string) (bool, error) {
	info, err := os.Stat(filepath.Join(dir, OpenSpecDir))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return false, nil
	case err != nil:
		return false, readError(filepath.Join(dir, OpenSpecDir), err)
	default:
		return info.IsDir(), nil
	}
}

func ChangeNames(root string) ([]string, error) {
	changes := path.Join(OpenSpecDir, ChangesDir)
	dir := filepath.Join(root, filepath.FromSlash(changes))
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, readError(changes, err)
	}

	names := make([]string, 0, len(entries))
	for _, e := range entries {
		name := e.Name()
		if name == ArchiveDir || strings.HasPrefix(name, ".") {
			continue
		}
		// DirEntry.IsDir() returns false for symlinks to directories. Use Stat
		// so the report doesn't silently omit changes reached through symlinks.
		info, err := os.Stat(filepath.Join(dir, name))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, readError(path.Join(changes, name), err)
		}
		if info.IsDir() {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names, nil
}
