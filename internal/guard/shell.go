package guard

import (
	"os"
	"path/filepath"
	"slices"
	"strings"

	"mvdan.cc/sh/v3/syntax"

	"github.com/djapy/spec-delivery/internal/vcs"
)

const (
	shellChangeDir = "cd"
	shellEnv       = "env"
	gitChangeDir   = "-C"
)

func checkShell(c Context, cwd, command string) Result {
	tree, err := syntax.NewParser().Parse(strings.NewReader(command), "")
	if err != nil || len(tree.Stmts) == 0 {
		return unknown
	}
	result := allowed
	for _, stmt := range tree.Stmts {
		part, next := checkStmt(c, cwd, stmt)
		result = combine(result, part)
		if next != cwd {
			// После точки с запятой выполнение продолжается и при неудаче cd.
			result = combine(result, unknown)
			cwd = next
		}
	}
	return result
}

func checkStmt(c Context, cwd string, stmt *syntax.Stmt) (decision Result, nextDir string) {
	result, next := checkCommand(c, cwd, stmt.Cmd)
	for _, redir := range stmt.Redirs {
		result = combine(result, checkRedirect(c, cwd, redir))
	}
	if stmt.Background || stmt.Negated || stmt.Coprocess || stmt.Disown {
		return combine(result, unknown), cwd
	}
	return result, next
}

func checkCommand(c Context, cwd string, cmd syntax.Command) (decision Result, nextDir string) {
	switch n := cmd.(type) {
	case *syntax.BinaryCmd:
		left, next := checkStmt(c, cwd, n.X)
		rightCWD := cwd
		if n.Op == syntax.AndStmt {
			rightCWD = next
		}
		right, end := checkStmt(c, rightCWD, n.Y)
		result := combine(left, right)
		if n.Op != syntax.AndStmt && (next != cwd || end != cwd) {
			result = combine(result, unknown)
		}
		if end != cwd || next != cwd {
			return result, end
		}
		return result, cwd
	case *syntax.CallExpr:
		return checkCall(c, cwd, n)
	default:
		return unknown, cwd
	}
}

func checkRedirect(c Context, cwd string, r *syntax.Redirect) Result {
	name, ok := literal(r.Word)
	if !ok {
		return unknown
	}
	switch r.Op.String() {
	case "<":
		return allowed
	case ">", ">>", ">|", "<>", "&>", "&>>":
		path, decision := writable(c, cwd, name)
		if decision.Decision == Allow && isTasks(path) {
			return otherTasks
		}
		return decision
	default:
		return unknown
	}
}

func checkCall(c Context, cwd string, call *syntax.CallExpr) (decision Result, nextDir string) {
	args := make([]string, 0, len(call.Args))
	dynamic := false
	for _, word := range call.Args {
		value, ok := literal(word)
		dynamic = dynamic || !ok
		args = append(args, value)
	}
	if len(args) == 0 {
		return unknown, cwd
	}
	result := allowed
	if dynamic || len(call.Assigns) > 0 {
		result = unknown
	}
	args, environment := unwrapEnv(args)
	if environment {
		result = unknown
	}
	if len(args) == 0 {
		return unknown, cwd
	}
	switch filepath.Base(args[0]) {
	case vcs.GitBinary:
		return combine(result, checkGit(c, cwd, args[1:])), cwd
	case shellChangeDir:
		next := changeDir(c, cwd, args[1:])
		if next == "" {
			return combine(result, unknown), cwd
		}
		return result, next
	default:
		return combine(result, checkRead(args)), cwd
	}
}

func unwrapEnv(args []string) ([]string, bool) {
	if filepath.Base(args[0]) != shellEnv {
		return args, false
	}
	args = args[1:]
	for len(args) > 0 && !strings.HasPrefix(args[0], "-") && strings.Contains(args[0], "=") {
		args = args[1:]
	}
	if len(args) > 0 && args[0] == "--" {
		args = args[1:]
	}
	return args, true
}

func changeDir(c Context, cwd string, args []string) string {
	if len(args) != 1 || args[0] == "" || strings.HasPrefix(args[0], "-") {
		return ""
	}
	dir, err := filepath.EvalSymlinks(join(cwd, args[0]))
	if err != nil || !inside(c.Worktree, dir) {
		return ""
	}
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return ""
	}
	return dir
}

func checkGit(c Context, cwd string, args []string) Result {
	g := parseGit(cwd, args)
	switch g.command {
	case "commit":
		if c.Mode != Run || !c.AllowCommit {
			return history
		}
		if g.uncertain || g.dir != c.Worktree {
			return unknown
		}
	case "status", vcs.CmdRevParse, vcs.CmdLsFiles:
		if g.uncertain {
			return unknown
		}
	case "push", "branch", "checkout", "switch", "reset", "clean", "restore", vcs.CmdWorktree,
		"init", vcs.CmdConfig, "rebase", "merge", "cherry-pick", "tag", vcs.CmdUpdateRef, "reflog", "gc":
		return gitDenied
	default:
		return unknown
	}
	if !inside(c.Worktree, g.dir) {
		return outside
	}
	return allowed
}

type gitCall struct {
	dir       string
	command   string
	uncertain bool
}

func parseGit(cwd string, args []string) gitCall {
	g := gitCall{dir: cwd}
	for len(args) > 0 {
		arg := args[0]
		args = args[1:]
		switch {
		case arg == gitChangeDir && len(args) > 0:
			dir, err := filepath.EvalSymlinks(join(g.dir, args[0]))
			if err != nil {
				g.uncertain = true
			} else {
				g.dir = dir
			}
			args = args[1:]
		case arg == "-c" || arg == "--git-dir" || arg == "--work-tree" || arg == "--config-env" ||
			arg == "--namespace":
			g.uncertain = true
			if len(args) > 0 {
				args = args[1:]
			}
		case arg == "--no-pager" || arg == "--no-optional-locks":
		case strings.HasPrefix(arg, "-"):
			g.uncertain = true
		default:
			g.command = arg
			return g
		}
	}
	return g
}

func checkRead(args []string) Result {
	switch args[0] {
	case "echo", "pwd", "true", "false", "cat", "head", "tail", "ls":
		return allowed
	case "rg":
		for _, arg := range args[1:] {
			if strings.HasPrefix(arg, "-") && !slices.Contains([]string{
				"-n", "-i", "-S", "-F", "-l", "-e", "-g", "--files", "--glob", "--hidden", "--no-ignore", "--",
			}, arg) {
				return unknown
			}
		}
		return allowed
	default:
		return unknown
	}
}

func literal(word *syntax.Word) (string, bool) {
	if word == nil {
		return "", false
	}
	var value strings.Builder
	for _, part := range word.Parts {
		switch p := part.(type) {
		case *syntax.Lit:
			if strings.ContainsAny(p.Value, "\\*?[]{}~") {
				return "", false
			}
			value.WriteString(p.Value)
		case *syntax.SglQuoted:
			if p.Dollar {
				return "", false
			}
			value.WriteString(p.Value)
		case *syntax.DblQuoted:
			for _, child := range p.Parts {
				lit, ok := child.(*syntax.Lit)
				if !ok || p.Dollar || strings.Contains(lit.Value, "\\") {
					return "", false
				}
				value.WriteString(lit.Value)
			}
		default:
			return "", false
		}
	}
	return value.String(), true
}
