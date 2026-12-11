package checks_test

import (
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/djapy/spec-delivery/internal/agents"
	"github.com/djapy/spec-delivery/internal/checks"
	"github.com/djapy/spec-delivery/internal/project"
)

func TestLoadConfig(t *testing.T) {
	tests := []struct {
		name string
		yaml string
		want checks.Config
	}{
		{
			name: "явные поля переопределяют merge",
			yaml: "checks: {fast: [{<<: {name: 123, run: 42}, name: test, run: 'true'}]}\n",
			want: checks.Config{
				Fast: []checks.Check{{Name: "test", Run: "true", Timeout: 10 * time.Minute}},
				Full: []checks.Check{},
			},
		},
		{
			name: "два набора, таймаут по умолчанию и заданный",
			yaml: "checks:\n" +
				"  fast:\n" +
				"    - { name: lint, run: \"golangci-lint run ./...\" }\n" +
				"    - { name: unit, run: \"go test ./... -short\" }\n" +
				"  full:\n" +
				"    - { name: test, run: \"go test ./...\", timeout: 15m }\n",
			want: checks.Config{
				Fast: []checks.Check{
					{Name: "lint", Run: "golangci-lint run ./...", Timeout: 10 * time.Minute},
					{Name: "unit", Run: "go test ./... -short", Timeout: 10 * time.Minute},
				},
				Full: []checks.Check{{Name: "test", Run: "go test ./...", Timeout: 15 * time.Minute}},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fsys := fstest.MapFS{"sdd.yaml": {Data: []byte(tt.yaml)}}

			cfg, err := checks.Load(fsys)

			require.NoError(t, err)
			assert.Equal(t, tt.want, cfg)
		})
	}
}

func TestLoadReviewConfig(t *testing.T) {
	data := []byte("review: {spec: {model: other}, code: {agent: pi}, tests: {agent: omp, model: test}}\n")

	cfg, err := checks.Parse(data)

	require.NoError(t, err)
	assert.Equal(t, checks.ReviewConfig{
		Spec:  checks.Reviewer{Model: "other"},
		Code:  checks.Reviewer{Agent: agents.Pi},
		Tests: checks.Reviewer{Agent: agents.OMP, Model: "test"},
	}, cfg.Review)
}

func TestLoadConfigUnconfigured(t *testing.T) {
	tests := []struct {
		name string
		fsys fstest.MapFS
	}{
		{name: "нет файла", fsys: fstest.MapFS{}},
		{name: "пустой файл", fsys: fstest.MapFS{"sdd.yaml": {Data: []byte("")}}},
		{name: "набор без проверок", fsys: fstest.MapFS{"sdd.yaml": {Data: []byte("checks:\n  fast: []\n")}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, err := checks.Load(tt.fsys)

			require.NoError(t, err)
			assert.Empty(t, cfg.Set(checks.LevelFast))
			assert.Empty(t, cfg.Set(checks.LevelFull))
		})
	}
}

func TestLoadConfigCorrupt(t *testing.T) {
	tests := []struct {
		name string
		yaml string
		want string
	}{
		{name: "опечатка в ключе", yaml: "chekcs:\n  fast: []\n", want: "неизвестный ключ «chekcs»"},
		{
			name: "неизвестный ключ проверки",
			yaml: "checks:\n  fast:\n    - { name: lint, run: x, retries: 2 }\n",
			want: "неизвестный ключ «retries»",
		},
		{
			name: "повторённое имя",
			yaml: "checks:\n  fast:\n    - { name: lint, run: a }\n    - { name: lint, run: b }\n",
			want: "checks.fast «lint»: имя повторяется",
		},
		{name: "пустое имя", yaml: "checks:\n  full:\n    - { run: a }\n", want: "checks.full[0]: пустое имя"},
		{
			name: "имя не токен",
			yaml: "checks:\n  fast:\n    - { name: Lint, run: a }\n",
			want: "checks.fast «Lint»: имя",
		},
		{
			name: "пустая команда",
			yaml: "checks:\n  fast:\n    - { name: lint, run: \"  \" }\n",
			want: "checks.fast «lint»: пустая команда",
		},
		{
			name: "таймаут без единиц",
			yaml: "checks:\n  full:\n    - { name: test, run: a, timeout: 15 }\n",
			want: "неверное значение timeout",
		},
		{
			name: "нулевой таймаут",
			yaml: "checks:\n  full:\n    - { name: test, run: a, timeout: 0s }\n",
			want: "таймаут «0s»",
		},
		{name: "набор не список", yaml: "checks:\n  fast: lint\n", want: "строка 2: неверный тип значения"},
		{name: "не YAML", yaml: "checks: [\n", want: "не разбирается как YAML"},
		{
			name: "неизвестное направление",
			yaml: "review: {unknown: {}}",
			want: "неизвестный ключ «unknown»",
		},
		{name: "повторное направление", yaml: "review: {spec: {}, spec: {}}", want: "неверное значение"},
		{name: "неизвестный исполнитель", yaml: "review: {spec: {agent: other}}", want: "review.spec.agent"},
		{name: "числовая модель", yaml: "review: {spec: {model: 42}}", want: "review.spec.model"},
		{name: "null направление", yaml: "review: {spec: null}", want: "review.spec"},
		{name: "второй документ", yaml: "checks: {}\n---\nchekcs: {}\n", want: "один документ"},
		{
			name: "числовая команда",
			yaml: "checks:\n  fast:\n    - {name: test, run: 42}\n",
			want: "неверное значение run",
		},
		{
			name: "пустой таймаут",
			yaml: "checks:\n  fast:\n    - {name: test, run: x, timeout: ''}\n",
			want: "неверное значение timeout",
		},
		{
			name: "null таймаут",
			yaml: "checks:\n  fast:\n    - {name: test, run: x, timeout: null}\n",
			want: "неверное значение timeout",
		},
		{name: "null checks", yaml: "checks: null\n", want: "неверный тип"},
		{name: "null набор", yaml: "checks: {fast: null}\n", want: "неверный тип"},
		{name: "числа в merge", yaml: "checks: {fast: [{<<: {name: 123, run: 42}}]}\n", want: "неверное значение name"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fsys := fstest.MapFS{"sdd.yaml": {Data: []byte(tt.yaml)}}

			_, err := checks.Load(fsys)

			require.ErrorAs(t, err, new(project.ReadError))
			assert.Contains(t, err.Error(), "sdd.yaml")
			assert.Contains(t, err.Error(), tt.want)
		})
	}
}

func TestConfigErrorRemovesTerminalControls(t *testing.T) {
	tests := []string{
		"checks: {fast: [{name: \"\\e[31m\", run: x}]}\n",
		"checks: {fast: [{name: x, run: x, timeout: \"\\e[31m\"}]}\n",
		"\"bad\\e[31m\": {}\n",
	}
	for _, data := range tests {
		fsys := fstest.MapFS{"sdd.yaml": {Data: []byte(data)}}
		_, err := checks.Load(fsys)
		require.Error(t, err)
		assert.NotContains(t, err.Error(), "\x1b")
	}
}

func TestParseLevel(t *testing.T) {
	tests := []struct {
		in      string
		want    checks.Level
		wantErr bool
	}{
		{in: "fast", want: checks.LevelFast},
		{in: "full", want: checks.LevelFull},
		{in: "slow", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			level, err := checks.ParseLevel(tt.in)

			if tt.wantErr {
				require.ErrorIs(t, err, checks.ErrBadLevel)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, level)
		})
	}
}
