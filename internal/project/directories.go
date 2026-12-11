package project

import (
	"errors"
	"io/fs"
	"path"
	"strings"
)

func DirectoryNames(fsys fs.FS, name string) ([]string, error) {
	if err := checkInside(fsys, name); err != nil {
		return nil, readError(name, err)
	}
	entries, err := fs.ReadDir(fsys, name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, readError(name, err)
	}

	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		child := entry.Name()
		if strings.HasPrefix(child, ".") {
			continue
		}
		if entry.IsDir() {
			names = append(names, child)
			continue
		}
		if entry.Type()&fs.ModeSymlink != 0 {
			dir := path.Join(name, child)
			ok, err := linkedDirectory(fsys, dir)
			if err != nil {
				return nil, err
			}
			if ok {
				names = append(names, child)
			}
		}
	}
	return names, nil
}

func linkedDirectory(fsys fs.FS, dir string) (bool, error) {
	if err := checkInside(fsys, dir); err != nil {
		return false, readError(dir, err)
	}
	info, err := fs.Stat(fsys, dir)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, readError(dir, err)
	}
	return info.IsDir(), nil
}
