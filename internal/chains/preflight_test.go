package chains

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/djapy/spec-delivery/internal/agents"
	"github.com/djapy/spec-delivery/internal/gate"
	"github.com/djapy/spec-delivery/internal/vcs/vcstest"
)

func chainFixture(addr Address) map[string]string {
	plan := "# План\n\nBase: main\nClaim: free\nBlock: none\n\n" +
		"## Links\n\n- index - Передать индекс.\n- ui - Передать поиск.\n\n## Log\n"
	tasks := "## 1. Реализация\n\n- [ ] 1.1 Выполнить.\n\n## Review\n\n- [ ] R1 Проверить.\n"
	return map[string]string{
		addr.Path():                          plan,
		"features/mail/context.md":           "Пользователю нужен поиск по теме.\n",
		"features/mail/tasks.md":             "- [ ] index - Индекс deps: none\n- [ ] ui - Поиск deps: index\n",
		"openspec/changes/index/tasks.md":    tasks,
		"openspec/changes/index/proposal.md": "## Mode\n\nautonomous\n",
		"openspec/changes/ui/tasks.md":       tasks,
		"openspec/changes/ui/proposal.md":    "## Mode\n\nautonomous\n",
		"sdd.yaml": "checks:\n  fast:\n    - name: unit\n      run: 'true'\n" +
			"  full:\n    - name: all\n      run: 'true'\n",
	}
}

func TestPrepareReadsBase(t *testing.T) {
	addr := Address{Feature: "mail", Name: "index-and-ui"}
	file := "openspec/changes/index/tasks.md"
	files := chainFixture(addr)
	valid := files[file]
	files[file] = valid + "\n## Open questions\n\n- [ ] Уточнить права.\n"
	root := vcstest.Init(t, files)
	vcstest.Write(t, root, map[string]string{file: valid})
	_, err := Prepare(t.Context(), root, addr)
	require.ErrorContains(t, err, "остались открытые вопросы")
	assert.NoDirExists(t, filepath.Join(root, ".sdd"))

	vcstest.Commit(t, root, map[string]string{file: valid})
	prepared, err := Prepare(t.Context(), root, addr)
	require.NoError(t, err)
	assert.Equal(t, vcstest.Git(t, root, "rev-parse", "HEAD"), prepared.Base)
	require.Len(t, prepared.Plan.Links, 2)
	assert.NoDirExists(t, filepath.Join(root, ".sdd"))
}

func TestPrepareResolvesBaseInSelectedCheckout(t *testing.T) {
	addr := Address{Feature: "mail", Name: "search"}
	paths := [2]string{"projects/left", "projects/right"}
	root := scopedChainFixture(t, addr, Local, paths)
	linked := filepath.Join(vcstest.TempDir(t), "linked")
	vcstest.Git(t, root, "worktree", "add", "--detach", linked, "main")
	left := filepath.Join(linked, paths[0])
	file := filepath.Join(paths[0], addr.Path())
	plan := strings.Replace(chainFixture(addr)[addr.Path()], "Base: main", "Base: HEAD", 1)
	vcstest.Commit(t, linked, map[string]string{file: plan})
	base := vcstest.Git(t, linked, "rev-parse", "HEAD")
	assert.NotEqual(t, base, vcstest.Git(t, root, "rev-parse", "HEAD"))

	ctx := t.Context()
	prepared, err := Prepare(ctx, left, addr)
	require.NoError(t, err)
	assert.Equal(t, base, prepared.Base)
	assert.Equal(t, paths[0], prepared.scope.ProjectPath)

	other, err := Open(ctx, filepath.Join(root, paths[1]), nil)
	require.NoError(t, err)
	_, err = other.Start(ctx, prepared, Settings{Agent: agents.Pi, Timeout: time.Second})
	require.ErrorIs(t, err, gate.ErrProjectScope)
	assert.NoDirExists(t, filepath.Join(root, ".sdd"))
}

func TestPrepareChecksDependencies(t *testing.T) {
	addr := Address{Feature: "mail", Name: "index-and-ui"}
	accepted := func(files map[string]string, dir string) {
		files["features/mail/tasks.md"] = strings.Replace(
			files["features/mail/tasks.md"],
			"deps: none",
			"deps: auth",
			1,
		)
		files[dir+"tasks.md"] = strings.ReplaceAll(files["openspec/changes/index/tasks.md"], "[ ]", "[x]")
		const details = "- время: 2026-11-25T15:00:00Z\n- снапшоты: `001122334455` → `ffeeddccbbaa`\n- изменено файлов: 1\n"
		files[dir+"report.md"] = "## 1. Реализация — accepted\n\n- шаг: `1`, попытка 1\n" + details +
			"\n## Review — accepted\n\n- шаг: `review`, попытка 1\n" + details
	}
	cases := []struct {
		name   string
		setup  func(map[string]string)
		reason string
	}{
		{
			name: "неверный порядок",
			setup: func(files map[string]string) {
				files[addr.Path()] = strings.Replace(files[addr.Path()],
					"- index - Передать индекс.\n- ui - Передать поиск.",
					"- ui - Передать поиск.\n- index - Передать индекс.", 1)
			},
			reason: "зависимость должна идти раньше: index",
		},
		{
			name: "нет внешней зависимости",
			setup: func(files map[string]string) {
				files["features/mail/tasks.md"] = strings.Replace(
					files["features/mail/tasks.md"],
					"deps: none",
					"deps: auth",
					1,
				)
			},
			reason: "зависимость \"auth\" не подтверждена на Base",
		},
		{
			name: "внешняя зависимость архивирована",
			setup: func(files map[string]string) {
				accepted(files, "openspec/changes/archive/2026-11-25-auth/")
			},
		},
		{
			name:  "внешняя зависимость принята и остаётся активной",
			setup: func(files map[string]string) { accepted(files, "openspec/changes/auth/") },
		},
		{
			name: "готово звено другой цепочки и решение ещё не принято",
			setup: func(files map[string]string) {
				accepted(files, "openspec/changes/auth/")
				files["features/mail/chains/auth.md"] = "# Авторизация\n\nBase: main\nClaim: free\nBlock: none\n\n" +
					"## Links\n- auth - Проверить права.\n\n## Log\n" +
					"- aaaaaaaaaaaaaaaaaaaaaaaaaa auth 1 ready 0011223344556677889900112233445566778899\n"
			},
			reason: "зависимость \"auth\" не подтверждена на Base",
		},
		{
			name: "в отчёте зависимости отсутствует приёмка проверки",
			setup: func(files map[string]string) {
				const dir = "openspec/changes/auth/"
				accepted(files, dir)
				report, _, _ := strings.Cut(files[dir+"report.md"], "\n## Review")
				files[dir+"report.md"] = report
			},
			reason: "зависимость \"auth\" не подтверждена на Base",
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			files := chainFixture(addr)
			tt.setup(files)
			root := vcstest.Init(t, files)
			_, err := Prepare(t.Context(), root, addr)
			if tt.reason != "" {
				require.ErrorContains(t, err, tt.reason)
			} else {
				require.NoError(t, err)
			}
			assert.NoDirExists(t, filepath.Join(root, ".sdd"))
		})
	}
}
