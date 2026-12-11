package guard_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/djapy/spec-delivery/internal/guard"
)

func TestReviewActions(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	project := filepath.Join(dir, "project")
	require.NoError(t, os.Mkdir(project, 0o700))
	require.NoError(t, os.Mkdir(filepath.Join(dir, "inputs"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(project, "source"), []byte("source"), 0o400))
	require.NoError(t, os.Symlink(t.TempDir(), filepath.Join(project, "outside")))
	for _, c := range []struct {
		name, tool, input string
		want              guard.Decision
	}{
		{"чтение файла", "other", `{"operation":"read","path":"project/source"}`, guard.Allow},
		{"чтение командой", "shell", `{"command":"sed -n '1,20p' project/source"}`, guard.Allow},
		{"поиск в материалах", "other", `{"operation":"read","path":"project","recursive":true}`, guard.Allow},
		{"поиск в служебном каталоге", "other", `{"operation":"read","path":".","recursive":true}`, guard.Deny},
		{"перечень материалов", "shell", `{"command":"rg --no-config --files project"}`, guard.Allow},
		{"перечень служебного каталога", "shell", `{"command":"rg --no-config --files ."}`, guard.Deny},
		{"ссылка наружу", "other", `{"operation":"read","path":"project/outside"}`, guard.Deny},
		{"чужой файл", "other", `{"operation":"read","path":"../result.json"}`, guard.Deny},
		{"неоднозначный путь", "shell", `{"command":"cat project/outside/../source"}`, guard.Deny},
		{"оболочка", "shell", `{"command":"touch project/source"}`, guard.Deny},
		{"перенаправление", "shell", `{"command":"cat project/source > result.json"}`, guard.Deny},
		{"запись отчёта", "write", `{"path":"result.json","content":"{}"}`, guard.Allow},
		{"правка исходников", "edit", `{"path":"project/source","old":"source","new":"other"}`, guard.Deny},
		{"добавление отчёта", "patch", `{"text":"*** Begin Patch\n*** Add File: result.json\n+{}\n*** End Patch"}`, guard.Allow},
		{"удаление отчёта", "patch", `{"text":"*** Begin Patch\n*** Delete File: result.json\n*** End Patch"}`, guard.Deny},
	} {
		t.Run(c.name, func(t *testing.T) {
			event := guard.Event{Schema: guard.Schema, Tool: c.tool, CWD: dir, Input: json.RawMessage(c.input)}
			body, err := json.Marshal(event)
			require.NoError(t, err)
			result, err := guard.Check(guard.Context{Worktree: dir, Review: true}, bytes.NewReader(body))
			require.NoError(t, err)
			assert.Equal(t, c.want, result.Decision)
		})
	}
}
