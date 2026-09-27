package project

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
)

const maxSize = 4 << 20
const maxLinks = 40

var (
	errOutsideRoot = errors.New("путь уходит за пределы корня проекта")
	errNotRegular  = errors.New("не обычный файл")
	errTooLarge    = fmt.Errorf("больше %d МБ", maxSize>>20)
	errLinkLoop    = errors.New("слишком длинная цепочка символических ссылок")
)

type ReadError struct {
	Path   string
	Reason string
	Err    error
}

func (e ReadError) Error() string { return e.Path + ": " + e.Reason }

func (e ReadError) Unwrap() error { return e.Err }

func ArtifactPath(change, file string) string {
	return path.Join(OpenSpecDir, ChangesDir, change, file)
}

func Open(root string) (*os.Root, error) {
	dir, err := os.OpenRoot(root)
	if err != nil {
		return nil, readError(root, err)
	}
	return dir, nil
}

func ReadFile(fsys fs.FS, name string) ([]byte, error) {
	if err := checkInside(fsys, name); err != nil {
		return nil, readError(name, err)
	}

	info, err := fs.Stat(fsys, name)
	switch {
	case err != nil:
		return nil, readError(name, err)
	case !info.Mode().IsRegular():
		return nil, readError(name, errNotRegular)
	case info.Size() > maxSize:
		return nil, readError(name, errTooLarge)
	}

	f, err := fsys.Open(name)
	if err != nil {
		return nil, readError(name, err)
	}
	defer f.Close()

	data, err := io.ReadAll(io.LimitReader(f, maxSize+1))
	switch {
	case err != nil:
		return nil, readError(name, err)
	case len(data) > maxSize:
		return nil, readError(name, errTooLarge)
	}
	return data, nil
}

func checkInside(fsys fs.FS, name string) error {
	var (
		resolved = "."
		rest     = strings.Split(name, "/")
		links    int
	)
	for len(rest) > 0 {
		part := rest[0]
		rest = rest[1:]

		switch part {
		case "", ".":
			continue
		case "..":
			if resolved == "." {
				return errOutsideRoot
			}
			resolved = path.Dir(resolved)
			continue
		}

		next := path.Join(resolved, part)
		info, err := fs.Lstat(fsys, next)
		if err != nil {
			return nil
		}
		if info.Mode()&fs.ModeSymlink == 0 {
			resolved = next
			continue
		}
		links++
		if links > maxLinks {
			return errLinkLoop
		}
		target, err := fs.ReadLink(fsys, next)
		if err != nil {
			return fmt.Errorf("прочитать ссылку %s: %w", next, err)
		}
		if path.IsAbs(target) {
			return errOutsideRoot
		}
		rest = append(strings.Split(target, "/"), rest...)
	}
	return nil
}

func readError(name string, err error) ReadError {
	reason := "не читается"
	switch {
	case errors.Is(err, fs.ErrNotExist):
		reason = "нет файла"
	case errors.Is(err, fs.ErrPermission):
		reason = "нет прав на чтение"
	case errors.Is(err, errOutsideRoot), errors.Is(err, errNotRegular), errors.Is(err, errTooLarge),
		errors.Is(err, errLinkLoop):
		reason = err.Error()
	}
	return ReadError{Path: name, Reason: reason, Err: err}
}
