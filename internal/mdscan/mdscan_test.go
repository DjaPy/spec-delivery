package mdscan

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func walk(t *testing.T, doc string) []Line {
	t.Helper()
	var lines []Line
	require.NoError(t, Walk(strings.NewReader(doc), func(l Line) bool {
		lines = append(lines, l)
		return true
	}))
	return lines
}

func headings(lines []Line) []string {
	var out []string
	for _, l := range lines {
		if l.Heading != "" {
			out = append(out, l.Heading)
		}
	}
	return out
}

func TestHeadingsOnlySecondLevel(t *testing.T) {
	lines := walk(t, "# Tasks\n## 1. Impl  \n### Details\n#### Deeper\n##NoSpace\n## Review\n")
	assert.Equal(t, []string{"1. Impl", "Review"}, headings(lines))
}

func TestFencedBlocksAreSkipped(t *testing.T) {
	lines := walk(t, "## 1. Impl\n"+
		"текст\n"+
		"```markdown\n"+
		"## Review\n"+
		"пример\n"+
		"```\n"+
		"~~~\n"+
		"## Manual\n"+
		"~~~\n"+
		"## Acceptance\n")

	assert.Equal(t, []string{"1. Impl", "Acceptance"}, headings(lines))
	for _, l := range lines {
		assert.NotEqual(t, "пример", l.Text)
	}
}

func TestLineNumbersCountSkippedLines(t *testing.T) {
	lines := walk(t, "# Tasks\n```\nпример\n```\n## Review\n")
	require.Len(t, lines, 2)
	assert.Equal(t, 1, lines[0].Num)
	assert.Equal(t, 5, lines[1].Num)
}

func TestVisitStopsWalk(t *testing.T) {
	var seen int
	require.NoError(t, Walk(strings.NewReader("a\nb\nc\n"), func(Line) bool {
		seen++
		return seen < 2
	}))
	assert.Equal(t, 2, seen)
}
