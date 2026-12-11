package guard

import (
	"encoding/json"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"

	"mvdan.cc/sh/v3/syntax"
)

const ReviewResultFile = "result.json"

var reviewDenied = Result{Schema, Deny, "review-action", "Проверяющий может читать материалы и записать свой отчёт"}

func checkReview(c Context, cwd string, event Event) Result {
	if !inside(c.Worktree, cwd) {
		return outside
	}
	switch event.Tool {
	case ToolOther:
		var fields struct {
			Operation string `json:"operation"`
			Path      string `json:"path"`
			Recursive bool   `json:"recursive"`
		}
		if json.Unmarshal(event.Input, &fields) == nil && fields.Operation == "read" &&
			reviewReadable(c.Worktree, cwd, fields.Path, !fields.Recursive) {
			return allowed
		}
	case ToolShell:
		var input struct {
			Command string `json:"command"`
		}
		if json.Unmarshal(event.Input, &input) == nil && reviewReadsCommand(c.Worktree, cwd, input.Command) {
			return allowed
		}
	case ToolWrite, ToolEdit:
		var input fileInput
		if json.Unmarshal(event.Input, &input) == nil && reviewWritable(c, cwd, input.Path) {
			return allowed
		}
	case ToolPatch:
		var input patchInput
		if json.Unmarshal(event.Input, &input) == nil && reviewPatchAllowed(c, cwd, input.Text) {
			return allowed
		}
	}
	return reviewDenied
}

func reviewWritable(c Context, cwd, file string) bool {
	path, decision := writable(c, cwd, file)
	return decision.Decision == Allow && path == ReviewResultFile
}

func reviewPatchAllowed(c Context, cwd, text string) bool {
	files := parsePatch(text)
	return len(files) == 1 && files[0].operation != patchDel && reviewWritable(c, cwd, files[0].path)
}

func reviewReadable(root, cwd, name string, allowRoot bool) bool {
	if name == "" || strings.HasPrefix(name, "@") || strings.ContainsAny(name, "~\r\n\x00") ||
		strings.Contains(name, "://") || strings.ContainsFunc(name, reviewSpace) {
		return false
	}
	for part := range strings.SplitSeq(filepath.ToSlash(name), "/") {
		if part == ".." {
			return false
		}
	}
	resolved, err := filepath.EvalSymlinks(join(cwd, name))
	if err != nil {
		return false
	}
	return (allowRoot && resolved == root) || inside(filepath.Join(root, "project"), resolved) ||
		inside(filepath.Join(root, "inputs"), resolved)
}

func reviewSpace(r rune) bool {
	return r != ' ' && unicode.IsSpace(r)
}

var reviewSed = regexp.MustCompile(`^\d+(,\d+)?p$`)

func reviewReadsCommand(root, cwd, text string) bool {
	args := reviewShellArgs(text)
	if len(args) == 0 {
		return false
	}
	paths := reviewShellPaths(args)
	if len(paths) == 0 {
		return false
	}
	for _, file := range paths {
		if file == "-" || strings.HasPrefix(file, "-") || !reviewReadable(root, cwd, file, args[0] != "rg") {
			return false
		}
	}
	return true
}

func reviewShellArgs(text string) []string {
	parsed, err := syntax.NewParser().Parse(strings.NewReader(text), "")
	if err != nil || len(parsed.Stmts) != 1 {
		return nil
	}
	stmt := parsed.Stmts[0]
	call, ok := stmt.Cmd.(*syntax.CallExpr)
	if !ok || len(stmt.Redirs) != 0 || len(call.Assigns) != 0 ||
		stmt.Negated || stmt.Background || stmt.Coprocess || stmt.Disown {
		return nil
	}
	args := make([]string, 0, len(call.Args))
	for _, word := range call.Args {
		arg, ok := literal(word)
		if !ok {
			return nil
		}
		args = append(args, arg)
	}
	return args
}

func reviewShellPaths(args []string) []string {
	switch args[0] {
	case "pwd", "ls":
		if len(args) == 1 {
			return []string{"."}
		}
		if args[0] == "ls" {
			return args[1:]
		}
	case "cat", "head", "tail":
		return args[1:]
	case "sed":
		if len(args) >= 4 && args[1] == "-n" && reviewSed.MatchString(args[2]) {
			return args[3:]
		}
	case "rg":
		if len(args) >= 4 && args[1] == "--no-config" && args[2] == "--files" {
			return args[3:]
		}
	}
	return nil
}
