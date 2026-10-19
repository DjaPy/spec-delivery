package gate

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/djapy/workflow-sdd/internal/vcs"
)

const (
	reportErr  = "отчёт %s: %w"
	timePrefix = "- время: "
)

const reportHeader = "# Report\n\n" +
	"> Это отчёт, а не задание: sdd дописывает сюда принятые шаги, задачи живут в tasks.md.\n"

// Отчёт только растёт: файл открывается на дозапись, шапка пишется один раз,
// при создании. Чекбоксов в записи нет, чтобы отчёт не читался как задания.
func appendReport(v View, file string) error {
	root, err := os.OpenRoot(v.Worktree)
	if err != nil {
		return fmt.Errorf(reportErr, file, err)
	}
	defer root.Close()

	name := filepath.FromSlash(file)
	existing, err := root.Lstat(name)
	if err == nil && !existing.Mode().IsRegular() {
		return ErrReportLink
	}
	f, err := root.OpenFile(name, os.O_CREATE|os.O_APPEND|os.O_WRONLY, filePerm)
	if err != nil {
		return fmt.Errorf(reportErr, file, err)
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return fmt.Errorf(reportErr, file, err)
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !info.Mode().IsRegular() || !ok || st.Nlink != 1 {
		_ = f.Close()
		return ErrReportLink
	}
	var b strings.Builder
	if info.Size() == 0 {
		b.WriteString(reportHeader)
	}
	writeEntry(&b, v)
	text := b.String()
	if _, err := f.WriteString(text); err != nil {
		_ = f.Close()
		return fmt.Errorf(reportErr, file, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf(reportErr, file, err)
	}
	return nil
}

func reported(ctx context.Context, repo vcs.Repo, v View, file string) bool {
	current, err := readWorktreeFile(v.Worktree, file)
	if err != nil {
		return false
	}
	before, err := postReport(ctx, repo, v.Attempt.Post, file)
	if err != nil {
		return false
	}
	rest, ok := strings.CutPrefix(string(current), before)
	if !ok {
		return false
	}
	var b strings.Builder
	writeEntry(&b, v)
	want := b.String()
	return sameEntry(rest, want)
}

func postReport(ctx context.Context, repo vcs.Repo, post, file string) (string, error) {
	exists, err := repo.HasFile(ctx, post, file)
	if err != nil {
		return "", fmt.Errorf(reportErr, file, err)
	}
	if !exists {
		return reportHeader, nil
	}
	data, err := repo.ReadBlob(ctx, post, file)
	if err != nil {
		return "", fmt.Errorf(reportErr, file, err)
	}
	if len(data) == 0 {
		return reportHeader, nil
	}
	return string(data), nil
}

func sameEntry(got, want string) bool {
	gotLines := strings.Split(got, lineBreak)
	wantLines := strings.Split(want, lineBreak)
	if len(gotLines) != len(wantLines) {
		return false
	}
	for i, line := range wantLines {
		timed := strings.HasPrefix(line, timePrefix) && strings.HasPrefix(gotLines[i], timePrefix)
		if line != gotLines[i] && !timed {
			return false
		}
	}
	return true
}

func writeEntry(b *strings.Builder, v View) {
	a := v.Attempt
	heading := oneLine(v.Gate.Heading)
	fmt.Fprintf(b, "\n## %s — %s\n\n", heading, a.State)
	fmt.Fprintf(b, "- шаг: `%s`, попытка %d\n", v.Gate.Step, a.Number)
	decided := a.Decided.Format(time.RFC3339)
	b.WriteString(timePrefix + decided + lineBreak)
	fmt.Fprintf(b, "- снапшоты: `%s` → `%s`\n", ShortHash(a.Pre), ShortHash(a.Post))
	fmt.Fprintf(b, "- изменено файлов: %d\n", len(v.Files))
	if len(a.Findings) > 0 {
		b.WriteString("- находки:\n")
		for _, f := range a.Findings {
			at := oneLine(Place(f.File, f.Line))
			fmt.Fprintf(b, "  - `%s` %s — %s\n", at, f.Rule, oneLine(f.Message))
		}
	}
	if len(v.Comments) > 0 {
		b.WriteString("- комментарии:\n")
		for _, c := range v.Comments {
			at := oneLine(Place(c.File, c.Line))
			fmt.Fprintf(b, "  - `%s` %s%s\n", at, oneLine(c.Text), CarriedNote(c))
		}
	}
}

// Пометка комментария, перенесённого после refine: он относится к прошлой
// попытке, и файла, к которому он привязан, в этой попытке может не быть.
func CarriedNote(c Comment) string {
	if c.From == 0 {
		return ""
	}
	note := fmt.Sprintf(" (из попытки %d)", c.From)
	return note
}
