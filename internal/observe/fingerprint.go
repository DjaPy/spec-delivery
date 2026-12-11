package observe

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/djapy/spec-delivery/internal/model"
	"github.com/djapy/spec-delivery/internal/vcs"
)

func projectFingerprint(ctx context.Context, dir string) (string, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", fmt.Errorf("открыть корень проекта: %w", err)
	}
	defer root.Close()
	h := sha256.New()
	for _, name := range []string{"openspec", "features", "sdd.yaml"} {
		if err := walkFiles(root, name, func(path string, d fs.DirEntry) error {
			if d.IsDir() && path == "openspec/changes/archive" {
				return fs.SkipDir
			}
			return hashFile(ctx, h, root, path)
		}); err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// recordsFingerprint учитывает содержимое сохранённых записей даже тогда,
// когда версия гейта или этап прогона не изменились; временные файлы не видны.
func recordsFingerprint(ctx context.Context, dir string) (string, error) {
	h := sha256.New()
	root, err := os.OpenRoot(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return hex.EncodeToString(h.Sum(nil)), nil
	}
	if err != nil {
		return "", fmt.Errorf("открыть каталог состояния: %w", err)
	}
	defer root.Close()
	for _, name := range []string{"gates", "runs"} {
		if err := walkFiles(root, name, func(path string, d fs.DirEntry) error {
			parts := strings.Split(path, "/")
			if d.IsDir() {
				if recordDir(parts) {
					return nil
				}
				return fs.SkipDir
			}
			if d.Type().IsRegular() && recordFile(parts) {
				return hashFile(ctx, h, root, path)
			}
			return nil
		}); err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func recordDir(parts []string) bool {
	if parts[0] == "gates" {
		return len(parts) <= 2 || (len(parts) == 3 && model.ValidStep(parts[2]))
	}
	return len(parts) == 1 || (len(parts) == 2 && parts[1] == "checks") ||
		(len(parts) == 3 && parts[1] == "checks" && vcs.ValidHash(parts[2]))
}

func recordFile(parts []string) bool {
	switch {
	case parts[0] == "gates":
		return len(parts) == 4 && parts[3] == "comments.yaml"
	case len(parts) == 2:
		return strings.HasSuffix(parts[1], ".yaml") && !strings.HasPrefix(parts[1], ".")
	case len(parts) == 4:
		return parts[3] == "fast.yaml" || parts[3] == "full.yaml"
	default:
		return false
	}
}

func walkFiles(root *os.Root, name string, visit func(string, fs.DirEntry) error) error {
	info, err := root.Lstat(name)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return fmt.Errorf("проверить %q: %w", name, err)
	case !info.IsDir():
		return visit(name, fs.FileInfoToDirEntry(info))
	}
	err = fs.WalkDir(root.FS(), name, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		return visit(path, d)
	})
	if err != nil {
		return fmt.Errorf("снять отпечаток %s: %w", name, err)
	}
	return nil
}

func hashFile(ctx context.Context, h hash.Hash, root *os.Root, path string) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("наблюдение прервано: %w", err)
	}
	info, err := root.Lstat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return fmt.Errorf("проверить %q: %w", path, err)
	case info.Mode()&fs.ModeSymlink != 0:
		link, err := root.Readlink(path)
		if err != nil {
			return fmt.Errorf("прочитать ссылку %q: %w", path, err)
		}
		fmt.Fprintf(h, "%q:link:%q\n", path, link)
	case info.Mode().IsRegular():
		return hashRegular(ctx, h, root, path, info)
	case info.IsDir():
		fmt.Fprintf(h, "%q:dir\n", path)
	}
	return nil
}

func hashRegular(ctx context.Context, h hash.Hash, root *os.Root, path string, info fs.FileInfo) error {
	file, err := root.Open(filepath.FromSlash(path))
	if err != nil {
		return fmt.Errorf("открыть %q: %w", path, err)
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil {
		return fmt.Errorf("проверить открытый файл %q: %w", path, err)
	}
	if !os.SameFile(info, opened) {
		return fmt.Errorf("файл %q заменён во время чтения", path)
	}
	content := sha256.New()
	if _, err := io.Copy(content, cancelReader{ctx: ctx, reader: file}); err != nil {
		return fmt.Errorf("прочитать %q: %w", path, err)
	}
	fmt.Fprintf(h, "%q:%o:%x\n", path, info.Mode()&0o111, content.Sum(nil))
	return nil
}

type cancelReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r cancelReader) Read(buf []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, fmt.Errorf("чтение прервано: %w", err)
	}
	n, err := r.reader.Read(buf)
	switch {
	case err == io.EOF:
		return n, io.EOF
	case err != nil:
		return n, fmt.Errorf("прочитать блок: %w", err)
	default:
		return n, nil
	}
}
