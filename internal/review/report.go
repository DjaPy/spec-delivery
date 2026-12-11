package review

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"syscall"

	"github.com/djapy/spec-delivery/internal/guard"
)

const Complete = "complete"
const maxReport = 128 << 10

type Finding struct {
	File        string `json:"file"           yaml:"file"`
	Line        int    `json:"line,omitempty" yaml:"line,omitempty"`
	Description string `json:"description"    yaml:"description"`
	Basis       string `json:"basis"          yaml:"basis"`
}

type Report struct {
	Status   string    `json:"status"   yaml:"status"`
	Summary  string    `json:"summary"  yaml:"summary"`
	Covered  []int     `json:"covered"  yaml:"covered"`
	Findings []Finding `json:"findings" yaml:"findings"`
}

type Evidence struct {
	Tasks []int
	File  func(name string, line int) bool
}

func ReadReport(dir string, evidence Evidence) (Report, error) {
	data, err := reportBytes(dir)
	if err != nil {
		return Report{}, fmt.Errorf("прочитать отчёт проверяющего: %w", err)
	}
	var report Report
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&report); err != nil {
		return Report{}, errors.New("недопустимый JSON в отчёте проверяющего")
	}
	if err := dec.Decode(new(json.RawMessage)); !errors.Is(err, io.EOF) {
		return Report{}, errors.New("в отчёте ожидался один документ JSON")
	}
	if err := report.validate(evidence); err != nil {
		return Report{}, err
	}
	return report, nil
}

func reportBytes(dir string) ([]byte, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("открыть каталог проверяющего: %w", err)
	}
	defer root.Close()
	info, err := root.Lstat(guard.ReviewResultFile)
	if err != nil {
		return nil, fmt.Errorf("найти %s: %w", guard.ReviewResultFile, err)
	}
	meta, ok := info.Sys().(*syscall.Stat_t)
	if !info.Mode().IsRegular() || !ok || meta.Nlink != 1 || info.Size() > maxReport {
		return nil, errors.New("отчёт должен быть обычным файлом размером до 128 КБ")
	}
	f, err := root.Open(guard.ReviewResultFile)
	if err != nil {
		return nil, fmt.Errorf("открыть %s: %w", guard.ReviewResultFile, err)
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxReport+1))
	if err != nil {
		return nil, fmt.Errorf("прочитать данные отчёта: %w", err)
	}
	if len(data) > maxReport {
		return nil, errors.New("отчёт больше 128 КБ")
	}
	return data, nil
}

func (r Report) validate(e Evidence) error {
	if r.Status != Complete || strings.TrimSpace(r.Summary) == "" || r.Covered == nil || r.Findings == nil {
		return errors.New("в отчёте нужен итог complete, описание, покрытые пункты и список находок")
	}
	seen := make(map[int]bool, len(r.Covered))
	for _, line := range r.Covered {
		if !slices.Contains(e.Tasks, line) || seen[line] {
			return fmt.Errorf("недопустимый или повторяющийся пункт %d", line)
		}
		seen[line] = true
	}
	for _, f := range r.Findings {
		if f.Line < 0 || e.File == nil || !e.File(f.File, f.Line) ||
			strings.TrimSpace(f.Description) == "" || strings.TrimSpace(f.Basis) == "" {
			return fmt.Errorf("недопустимая находка по адресу %q:%d", f.File, f.Line)
		}
	}
	return nil
}
