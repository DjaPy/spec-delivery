package gate

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/djapy/spec-delivery/internal/checks"
	"github.com/djapy/spec-delivery/internal/vcs"
)

const (
	reportErr        = "отчёт %s: %w"
	timePrefix       = "- время: "
	stepPrefix       = "- шаг: "
	attemptSeparator = "`, попытка "
	stateSeparator   = " — "
	snapshotsPrefix  = "- снапшоты: "
	snapshotSep      = "` → `"
	filesPrefix      = "- изменено файлов: "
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

func reported(ctx context.Context, repo vcs.Repo, v View, file string, compareReason bool) bool {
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
	return sameEntry(rest, want, compareReason)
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

func sameEntry(got, want string, compareReason bool) bool {
	gotLines, valid := stableEntry(got, compareReason)
	if !valid {
		return false
	}
	wantLines, valid := stableEntry(want, compareReason)
	if !valid {
		return false
	}
	if len(gotLines) != len(wantLines) {
		return false
	}
	for i, line := range wantLines {
		if line != gotLines[i] {
			return false
		}
	}
	return true
}

// Изменяемые строки могут встречаться только по одному разу: иначе поддельный
// отчёт мог бы добавить произвольные записи под видом полей проверки.
func stableEntry(entry string, compareReason bool) ([]string, bool) {
	lines := []string{}
	times, outcomes, reasons := 0, 0, 0
	for _, line := range strings.Split(entry, lineBreak) {
		switch {
		case strings.HasPrefix(line, timePrefix):
			times++
		case strings.HasPrefix(line, "- проверки fast: "):
			outcomes++
		case strings.HasPrefix(line, "- отклонение: "), strings.HasPrefix(line, "- причина: "):
			reasons++
			if compareReason {
				_, reason, _ := strings.Cut(line, ": ")
				lines = append(lines, "- причина: "+reason)
			}
		default:
			lines = append(lines, line)
		}
	}
	return lines, times == 1 && outcomes == 1 && reasons <= 1
}

func writeEntry(b *strings.Builder, v View) {
	a := v.Attempt
	heading := oneLine(v.Gate.Heading)
	fmt.Fprintf(b, "\n## %s%s%s\n\n", heading, stateSeparator, a.State)
	fmt.Fprintf(b, "%s`%s%s%d\n", stepPrefix, v.Gate.Step, attemptSeparator, a.Number)
	decided := a.Decided.Format(time.RFC3339)
	b.WriteString(timePrefix + decided + lineBreak)
	fmt.Fprintf(b, "%s`%s%s%s`\n", snapshotsPrefix, ShortHash(a.Pre), snapshotSep, ShortHash(a.Post))
	fmt.Fprintf(b, "%s%d\n", filesPrefix, len(v.Files))
	result := string(v.Checks.Fast)
	if v.Checks.Fast == checks.StateUnchecked {
		result = "не проверено"
	}
	fmt.Fprintf(b, "- проверки fast: %s\n", result)
	if a.Reason != "" {
		label := "причина"
		if v.Checks.Fast != checks.StatePassed {
			label = "отклонение"
		}
		fmt.Fprintf(b, "- %s: %s\n", label, oneLine(a.Reason))
	}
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
