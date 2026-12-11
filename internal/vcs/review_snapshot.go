package vcs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const maxReviewTree = 128 << 20

type ReviewSnapshot struct {
	Base   string
	Commit string
	Tree   string
	files  []reviewFile
	diff   []byte
}

type reviewFile struct {
	name string
	mode string
	hash string
	data []byte
}

func (r Repo) ReviewSnapshot(ctx context.Context, commit string) (ReviewSnapshot, error) {
	tree, err := r.CommitTree(ctx, commit)
	if err != nil {
		return ReviewSnapshot{}, err
	}
	base, err := r.resolve(ctx, commit+"^")
	if err != nil {
		return ReviewSnapshot{}, fmt.Errorf("найти исходный коммит изменения: %w", err)
	}
	files, err := r.reviewFiles(ctx, tree)
	if err != nil {
		return ReviewSnapshot{}, err
	}
	diff, err := r.output(ctx, nil, "diff", "--no-ext-diff", "--no-textconv", "--no-color", "--no-renames",
		"--no-relative", "--src-prefix=a/", "--dst-prefix=b/", base, commit, flagPathspecs)
	if err != nil {
		return ReviewSnapshot{}, fmt.Errorf("сравнить исходный и проверяемый снимки: %w", err)
	}
	return ReviewSnapshot{Base: base, Commit: commit, Tree: tree, files: files, diff: diff}, nil
}

func (r Repo) reviewFiles(ctx context.Context, tree string) ([]reviewFile, error) {
	list, err := r.output(ctx, nil, cmdLsTree, flagRecursive, flagZ, flagEndOfOptions, tree)
	if err != nil {
		return nil, fmt.Errorf("прочитать список файлов снимка: %w", err)
	}
	rows := splitZ(list)
	files := make([]reviewFile, 0, len(rows))
	var objects strings.Builder
	for _, row := range rows {
		entry, pathErr := parseReviewFile(row)
		if pathErr != nil {
			return nil, pathErr
		}
		if entry.mode != gitlinkMode {
			objects.WriteString(entry.hash)
			objects.WriteByte('\n')
		}
		files = append(files, entry)
	}
	contents, err := r.reviewObjects(ctx, []byte(objects.String()))
	if err != nil {
		return nil, err
	}
	for i := range files {
		file := &files[i]
		if file.mode == gitlinkMode {
			continue
		}
		data, rest, err := readReviewObject(contents, file.hash)
		if err != nil {
			return nil, err
		}
		file.data, contents = data, rest
	}
	return files, nil
}

func parseReviewFile(row string) (reviewFile, error) {
	head, name, ok := strings.Cut(row, "\t")
	fields := strings.Fields(head)
	if !ok || len(fields) != 3 || !fs.ValidPath(name) || name == "." || !filepath.IsLocal(name) ||
		!ValidHash(fields[2]) {
		return reviewFile{}, errors.New("неверный путь или объект в снимке")
	}
	for part := range strings.SplitSeq(name, "/") {
		if strings.EqualFold(part, ".git") {
			return reviewFile{}, errors.New("служебный путь Git в снимке")
		}
	}
	switch fields[0] {
	case "100644", "100755", "120000", gitlinkMode:
		return reviewFile{name: name, mode: fields[0], hash: fields[2]}, nil
	default:
		return reviewFile{}, fmt.Errorf("неизвестный вид файла %q в снимке", name)
	}
}

func (r Repo) reviewObjects(ctx context.Context, objects []byte) ([]byte, error) {
	if len(objects) == 0 {
		return nil, nil
	}
	sizes, err := r.outputIn(ctx, nil, objects, cmdCatFile, "--batch-check=%(objectsize)")
	if err != nil {
		return nil, fmt.Errorf("измерить объекты снимка: %w", err)
	}
	free := int64(maxReviewTree)
	for value := range bytes.Lines(sizes) {
		size, sizeErr := strconv.ParseInt(strings.TrimSpace(string(value)), 10, 64)
		if sizeErr != nil || size < 0 || size > free {
			return nil, errors.New("снимок слишком большой или объект повреждён")
		}
		free -= size
	}
	data, err := r.outputIn(ctx, nil, objects, cmdCatFile, "--batch")
	if err != nil {
		return nil, fmt.Errorf("прочитать объекты снимка: %w", err)
	}
	return data, nil
}

func readReviewObject(input []byte, hash string) (data, rest []byte, err error) {
	header, content, ok := bytes.Cut(input, []byte("\n"))
	fields := strings.Fields(string(header))
	if !ok || len(fields) != 3 || fields[0] != hash || fields[1] != objBlob {
		return nil, nil, errors.New("ответ Git не соответствует объекту снимка")
	}
	size, parseErr := strconv.Atoi(fields[2])
	if parseErr != nil || size < 0 || size >= len(content) || content[size] != '\n' {
		return nil, nil, errors.New("неверный размер объекта снимка")
	}
	return content[:size], content[size+1:], nil
}

// Contains проверяет адрес находки по сохранённым файлам, независимо от копий проверяющих.
func (s ReviewSnapshot) Contains(name string, line int) bool {
	for _, file := range s.files {
		if file.name != name || (file.mode != "100644" && file.mode != "100755") {
			continue
		}
		if line == 0 {
			return true
		}
		count := bytes.Count(file.data, []byte("\n"))
		if len(file.data) != 0 && file.data[len(file.data)-1] != '\n' {
			count++
		}
		return line > 0 && line <= count
	}
	return false
}

func (s ReviewSnapshot) Materialize(dir string) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return fmt.Errorf("открыть каталог проверки: %w", err)
	}
	defer root.Close()
	if err := root.Mkdir("project", 0o700); err != nil {
		return fmt.Errorf("создать каталог файлов снимка: %w", err)
	}
	if err := root.Mkdir("inputs", 0o700); err != nil {
		return fmt.Errorf("создать каталог материалов: %w", err)
	}
	for _, file := range s.files {
		if err := file.materialize(root); err != nil {
			return fmt.Errorf("скопировать файл снимка %q: %w", file.name, err)
		}
	}
	if err := root.WriteFile("inputs/change.diff", s.diff, 0o400); err != nil {
		return fmt.Errorf("сохранить сравнение снимков: %w", err)
	}
	return nil
}

func (f reviewFile) materialize(root *os.Root) error {
	name := filepath.Join("project", filepath.FromSlash(f.name))
	if err := root.MkdirAll(filepath.Dir(name), 0o700); err != nil {
		return fmt.Errorf("создать путь: %w", err)
	}
	var err error
	switch f.mode {
	case gitlinkMode:
		err = root.Mkdir(name, 0o700)
	case "120000":
		err = root.Symlink(string(f.data), name)
	case "100755":
		err = root.WriteFile(name, f.data, 0o500)
	default:
		err = root.WriteFile(name, f.data, 0o400)
	}
	if err != nil {
		return fmt.Errorf("материализовать объект: %w", err)
	}
	return nil
}
