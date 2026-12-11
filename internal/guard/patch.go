package guard

import (
	"bytes"
	"strings"
)

const (
	patchBegin = "*** Begin Patch"
	patchEnd   = "*** End Patch"
	patchAdd   = "*** Add File: "
	patchDel   = "*** Delete File: "
	patchEdit  = "*** Update File: "
)

type patchInput struct {
	Text string `json:"text"`
}

type patchFile struct {
	operation string
	path      string
	lines     []string
}

func checkPatch(c Context, cwd, input string) Result {
	files := parsePatch(input)
	if len(files) == 0 {
		return unknown
	}
	result := allowed
	for _, file := range files {
		part := checkPatchFile(c, cwd, file)
		result = combine(result, part)
	}
	return result
}

// Поддерживаем блоки добавления, удаления и обновления. Перемещение требует отдельной
// проверки двух путей и до её появления отправляется на решение человека.
func parsePatch(input string) []patchFile {
	lines := strings.Split(strings.TrimSuffix(input, "\n"), "\n")
	if len(lines) < 3 || lines[0] != patchBegin || lines[len(lines)-1] != patchEnd {
		return nil
	}
	var files []patchFile
	for _, line := range lines[1 : len(lines)-1] {
		op, path := patchHeader(line)
		if op != "" {
			if strings.TrimSpace(path) != path || path == "" {
				return nil
			}
			files = append(files, patchFile{operation: op, path: path})
			continue
		}
		if len(files) == 0 || !patchLine(line) {
			return nil
		}
		file := &files[len(files)-1]
		file.lines = append(file.lines, line)
	}
	return files
}

func patchHeader(line string) (operation, name string) {
	for _, prefix := range []string{patchAdd, patchDel, patchEdit} {
		if path, ok := strings.CutPrefix(line, prefix); ok {
			return prefix, path
		}
	}
	return "", ""
}

func patchLine(line string) bool {
	if line == "" {
		return true
	}
	switch line[0] {
	case '+', '-', ' ':
		return true
	}
	return line == "@@" || strings.HasPrefix(line, "@@ ") || line == "*** End of File"
}

func checkPatchFile(c Context, cwd string, file patchFile) Result {
	path, result := writable(c, cwd, file.path)
	if result.Decision != Allow || !isTasks(path) {
		return result
	}
	if file.operation != patchEdit {
		return otherTasks
	}
	input, ok := singleHunk(file.lines)
	if !ok {
		return unknown
	}
	return checkTasks(c, path, ToolEdit, input)
}

func singleHunk(lines []string) (input fileInput, ok bool) {
	if len(lines) < 2 || lines[0] != "@@" {
		return fileInput{}, false
	}
	var before, after bytes.Buffer
	for _, line := range lines[1:] {
		if line == "" {
			return fileInput{}, false
		}
		switch line[0] {
		case ' ':
			before.WriteString(line[1:] + "\n")
			after.WriteString(line[1:] + "\n")
		case '-':
			before.WriteString(line[1:] + "\n")
		case '+':
			after.WriteString(line[1:] + "\n")
		default:
			return fileInput{}, false
		}
	}
	return fileInput{Old: before.String(), New: after.String()}, before.Len() > 0
}
