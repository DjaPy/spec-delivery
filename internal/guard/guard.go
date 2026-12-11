package guard

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"regexp"

	"github.com/djapy/spec-delivery/internal/model"
)

const Schema = 1
const maxDocument = 8 << 20

type Mode string

const (
	Interactive Mode = "interactive"
	Run         Mode = "run"
)

type Decision string

const (
	Allow Decision = "allow"
	Ask   Decision = "ask"
	Deny  Decision = "deny"
)

type Context struct {
	Schema       int    `json:"schema"`
	Root         string `json:"root"`
	Worktree     string `json:"worktree"`
	Change       string `json:"change"`
	Section      string `json:"section"`
	Attempt      int    `json:"attempt"`
	Mode         Mode   `json:"mode"`
	AllowCommit  bool   `json:"allowCommit,omitempty"`
	Review       bool   `json:"review,omitempty"`
	RepeatReview bool   `json:"repeatReview,omitempty"`
}

type Event struct {
	Schema int             `json:"schema"`
	Tool   string          `json:"tool"`
	CWD    string          `json:"cwd"`
	Input  json.RawMessage `json:"input"`
}

const (
	ToolShell = "shell"
	ToolWrite = "write"
	ToolEdit  = "edit"
	ToolPatch = "patch"
	ToolOther = "other"
)

type Result struct {
	Schema   int      `json:"schema"`
	Decision Decision `json:"decision"`
	Reason   string   `json:"reason"`
	Message  string   `json:"message"`
}

var changeName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]*$`)

func LoadContext(r io.Reader, mode Mode) (Context, error) {
	var c Context
	if err := decode(r, &c); err != nil {
		return Context{}, fmt.Errorf("прочитать описание задания: %w", err)
	}
	if !validContextMode(c, mode) {
		return Context{}, errors.New("режим не совпадает с описанием задания")
	}
	if c.Schema != Schema || !filepath.IsAbs(c.Root) || !filepath.IsAbs(c.Worktree) ||
		!changeName.MatchString(c.Change) || !model.ValidStep(c.Section) || c.Attempt < 1 {
		return Context{}, errors.New("неверное описание задания")
	}
	root, err := filepath.EvalSymlinks(c.Root)
	if err != nil {
		return Context{}, fmt.Errorf("найти основной каталог: %w", err)
	}
	worktree, err := filepath.EvalSymlinks(c.Worktree)
	if err != nil {
		return Context{}, fmt.Errorf("найти рабочую копию: %w", err)
	}
	if root == worktree {
		return Context{}, errors.New("описание задания указывает на основную рабочую копию")
	}
	c.Root, c.Worktree = root, worktree
	return c, nil
}

func validContextMode(c Context, mode Mode) bool {
	valid := c.Mode == mode && (mode == Interactive || mode == Run)
	return valid && (!c.Review || (mode == Interactive && !c.AllowCommit))
}

func Check(c Context, r io.Reader) (Result, error) {
	var e Event
	if err := decode(r, &e); err != nil {
		return Result{}, fmt.Errorf("прочитать событие инструмента: %w", err)
	}
	if e.Schema != Schema || !filepath.IsAbs(e.CWD) || len(e.Input) == 0 || e.Input[0] != '{' {
		return Result{}, errors.New("неверная версия или поля события инструмента")
	}
	cwd, err := filepath.EvalSymlinks(e.CWD)
	if err != nil {
		return Result{}, fmt.Errorf("найти каталог действия: %w", err)
	}
	if c.Review {
		result := checkReview(c, cwd, e)
		return result, nil
	}
	return checkEvent(c, cwd, e)
}

func checkEvent(c Context, cwd string, e Event) (Result, error) {
	switch e.Tool {
	case ToolShell:
		var input struct {
			Command string `json:"command"`
		}
		if err := decode(bytes.NewReader(e.Input), &input); err != nil {
			return Result{}, fmt.Errorf("прочитать команду: %w", err)
		}
		if input.Command == "" {
			return Result{}, errors.New("пустая команда")
		}
		return checkShell(c, cwd, input.Command), nil
	case ToolWrite, ToolEdit, ToolPatch:
		return checkFileEvent(c, cwd, e)
	case ToolOther:
		var input struct {
			Operation string `json:"operation"`
		}
		if err := json.Unmarshal(e.Input, &input); err == nil && input.Operation == "read" {
			return allowed, nil
		}
		return unknown, nil
	default:
		return Result{}, errors.New("неизвестный вид инструмента")
	}
}

func decode(r io.Reader, dst any) error {
	data, err := io.ReadAll(io.LimitReader(r, maxDocument+1))
	if err != nil {
		return fmt.Errorf("прочитать JSON: %w", err)
	}
	if len(data) > maxDocument {
		return errors.New("слишком большой документ JSON")
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(dst); err != nil {
		return fmt.Errorf("разобрать JSON: %w", err)
	}
	if err := d.Decode(new(json.RawMessage)); !errors.Is(err, io.EOF) {
		return errors.New("ожидался один документ JSON")
	}
	return nil
}

var (
	allowed    = Result{Schema, Allow, "allowed", "Действие разрешено правилами задания"}
	unknown    = Result{Schema, Ask, "unknown-action", "Действие нельзя определить заранее"}
	outside    = Result{Schema, Deny, "outside-worktree", "Действие выходит за пределы рабочей копии"}
	history    = Result{Schema, Deny, "git-history", "В этом задании запись в историю Git выполняет человек"}
	gitDenied  = Result{Schema, Deny, "git-protected", "Это действие с Git запрещено правилами задания"}
	protected  = Result{Schema, Deny, "protected-path", "Изменение служебных файлов и настроек запрещено"}
	otherTasks = Result{Schema, Deny, "foreign-tasks", "Разрешено менять только отметки задач текущего раздела"}
)

func combine(left, right Result) Result {
	if left.Decision == Deny || right.Decision == Allow {
		return left
	}
	return right
}
