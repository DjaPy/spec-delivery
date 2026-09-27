package project

import (
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestReadFile(t *testing.T) {
	cases := []struct {
		name   string
		fsys   fstest.MapFS
		file   string
		target error
		reason string
	}{
		{
			name:   "файл сверх потолка",
			fsys:   fstest.MapFS{"tasks.md": {Data: []byte(strings.Repeat("a", maxSize+1))}},
			file:   "tasks.md",
			target: errTooLarge,
			reason: "больше 4 МБ",
		},
		{
			name:   "не обычный файл",
			fsys:   fstest.MapFS{"tasks.md": {Mode: fs.ModeNamedPipe}},
			file:   "tasks.md",
			target: errNotRegular,
			reason: "не обычный файл",
		},
		{
			name: "симлинк каталога за корень",
			fsys: fstest.MapFS{
				"openspec/changes/e": {Mode: fs.ModeSymlink, Data: []byte("../../../outside")},
				"outside/tasks.md":   {Data: []byte("секрет")},
			},
			file:   "openspec/changes/e/tasks.md",
			target: errOutsideRoot,
			reason: "путь уходит за пределы корня проекта",
		},
		{
			name:   "симлинк файла на абсолютный путь",
			fsys:   fstest.MapFS{"tasks.md": {Mode: fs.ModeSymlink, Data: []byte("/etc/passwd")}},
			file:   "tasks.md",
			target: errOutsideRoot,
			reason: "путь уходит за пределы корня проекта",
		},
		{
			name: "вторая ступень цепочки ведёт на абсолютный путь",
			fsys: fstest.MapFS{
				"openspec/changes/c/tasks.md": {Mode: fs.ModeSymlink, Data: []byte("link")},
				"openspec/changes/c/link":     {Mode: fs.ModeSymlink, Data: []byte("/etc/passwd")},
			},
			file:   "openspec/changes/c/tasks.md",
			target: errOutsideRoot,
			reason: "путь уходит за пределы корня проекта",
		},
		{
			name: "ссылки по кругу",
			fsys: fstest.MapFS{
				"a.md": {Mode: fs.ModeSymlink, Data: []byte("b.md")},
				"b.md": {Mode: fs.ModeSymlink, Data: []byte("a.md")},
			},
			file:   "a.md",
			target: errLinkLoop,
			reason: "слишком длинная цепочка символических ссылок",
		},
		{
			name:   "нет файла",
			fsys:   fstest.MapFS{},
			file:   "tasks.md",
			target: fs.ErrNotExist,
			reason: "нет файла",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := ReadFile(c.fsys, c.file)

			require.ErrorIs(t, err, c.target)
			var readErr ReadError
			require.ErrorAs(t, err, &readErr)
			assert.Equal(t, c.reason, readErr.Reason)
			assert.Equal(t, c.file+": "+c.reason, err.Error())
		})
	}
}

func TestReadFileFollowsSymlinkInsideRoot(t *testing.T) {
	want := "- [ ] 1.1 задача\n"

	cases := []struct {
		name string
		fsys fstest.MapFS
		file string
	}{
		{
			name: "каталог change'а — ссылка в архив",
			fsys: fstest.MapFS{
				"openspec/changes/e":          {Mode: fs.ModeSymlink, Data: []byte("../archive/e")},
				"openspec/archive/e/tasks.md": {Data: []byte(want)},
			},
			file: "openspec/changes/e/tasks.md",
		},
		{
			name: "`..` в цели считается от настоящего каталога ссылки",
			fsys: fstest.MapFS{
				"openspec/changes/c":           {Mode: fs.ModeSymlink, Data: []byte("../.store/a/b")},
				"openspec/.store/a/b/tasks.md": {Mode: fs.ModeSymlink, Data: []byte("../../../../r.md")},
				"r.md":                         {Data: []byte(want)},
			},
			file: "openspec/changes/c/tasks.md",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			data, err := ReadFile(c.fsys, c.file)

			require.NoError(t, err)
			assert.Equal(t, want, string(data))
		})
	}
}

func TestFileAtLimitIsRead(t *testing.T) {
	line := strings.Repeat("a", maxSize)
	fsys := fstest.MapFS{"tasks.md": {Data: []byte(line)}}

	data, err := ReadFile(fsys, "tasks.md")

	require.NoError(t, err)
	assert.Len(t, data, maxSize)
}
