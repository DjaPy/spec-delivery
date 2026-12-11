package feature

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/djapy/spec-delivery/internal/mdscan"
	"github.com/djapy/spec-delivery/internal/tasksmd"
)

const dependencyField = " deps:"

var changeName = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)

type Issue struct {
	Path    string `json:"path"`
	Line    int    `json:"line,omitempty"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

func ValidChangeName(name string) bool {
	return changeName.MatchString(name)
}

func ParseRegistry(data []byte, file string) ([]Row, []Issue) {
	rows := []Row{}
	issues := []Issue{}
	unclosed := mdscan.Walk(data, func(line mdscan.Line) {
		if line.Fenced || line.Comment || line.HTML || line.Table {
			return
		}
		box, ok := tasksmd.ParseCheckbox(line.Text)
		if !ok && !tasksmd.LooksLikeCheckbox(line.Text) {
			return
		}
		row, valid := parseRow(box, line.Num)
		if !valid {
			issues = append(issues, Issue{file, line.Num, "registry-row",
				"ожидалась запись «- [ ] имя - описание deps: список или none»"})
			return
		}
		rows = append(rows, row)
	})
	if unclosed.Fence != 0 {
		issues = append(issues, Issue{file, unclosed.Fence, "unclosed-fence", "блок кода не закрыт"})
	}
	if unclosed.Comment != 0 {
		issues = append(issues, Issue{file, unclosed.Comment, "unclosed-comment", "комментарий не закрыт"})
	}
	return rows, issues
}

func parseRow(box tasksmd.Checkbox, line int) (Row, bool) {
	if box.Marker != "-" || (box.Box != " " && !box.Done()) {
		return Row{}, false
	}
	name, rest, ok := strings.Cut(box.Text, " - ")
	if !ok || !ValidChangeName(name) {
		return Row{}, false
	}
	field := strings.LastIndex(rest, dependencyField)
	if field < 0 {
		return Row{}, false
	}
	intent := strings.TrimSpace(rest[:field])
	names, valid := parseDependencies(rest[field+len(dependencyField):])
	if intent == "" || !valid {
		return Row{}, false
	}
	return Row{Change: name, Intent: intent, Line: line, Done: box.Done(), Dependencies: names}, true
}

func parseDependencies(text string) ([]string, bool) {
	text = strings.TrimSpace(text)
	if text == "none" {
		return []string{}, true
	}

	names := strings.Split(text, ",")
	for i := range names {
		names[i] = strings.TrimSpace(names[i])
		if !ValidChangeName(names[i]) || names[i] == "none" {
			return nil, false
		}
	}
	return names, true
}

func dependencyIssues(rows []Row, file string, sources sourceIndex) []Issue {
	issues := []Issue{}
	index := make(map[string]int, len(rows))
	for i, row := range rows {
		if first, exists := index[row.Change]; exists {
			message := fmt.Sprintf("изменение %q уже указано в строке %d", row.Change, rows[first].Line)
			issues = append(issues, Issue{file, row.Line, "duplicate-change", message})
			continue
		}
		index[row.Change] = i
	}

	for _, row := range rows {
		for _, dep := range row.Dependencies {
			_, local := index[dep]
			switch {
			case !local && sources.state(dep) == sourcePlanned:
				message := fmt.Sprintf("зависимость %q не найдена в реестре и OpenSpec", dep)
				issues = append(issues, Issue{file, row.Line, "unknown-dependency", message})
			case !local && sources.state(dep) == sourceAmbiguous:
				message := fmt.Sprintf("для зависимости %q найдено несколько архивов", dep)
				issues = append(issues, Issue{file, row.Line, "ambiguous-dependency", message})
			}
		}
	}
	cycles := registryCycles(rows, file, index)
	issues = append(issues, cycles...)
	return issues
}

func registryCycles(rows []Row, file string, index map[string]int) []Issue {
	var (
		issues []Issue
		stack  []string
		seen   = make(map[string]bool, len(index))
		open   = make(map[string]int, len(index))
		visit  func(string)
	)
	visit = func(name string) {
		seen[name] = true
		open[name] = len(stack)
		stack = append(stack, name)
		row := rows[index[name]]
		for _, next := range row.Dependencies {
			if start, active := open[next]; active {
				cycle := slices.Concat(stack[start:], []string{next})
				message := "замкнутая цепочка зависимостей: " + strings.Join(cycle, " → ")
				issues = append(issues, Issue{file, row.Line, "dependency-cycle", message})
				continue
			}
			if _, local := index[next]; local && !seen[next] {
				visit(next)
			}
		}
		stack = stack[:len(stack)-1]
		delete(open, name)
	}
	for _, row := range rows {
		if !seen[row.Change] {
			visit(row.Change)
		}
	}
	return issues
}
