package guard

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
)

const codexPreToolUse = "PreToolUse"

type CodexDecision struct {
	Output *CodexBlock `json:"hookSpecificOutput,omitempty"`
}

type CodexBlock struct {
	Event    string `json:"hookEventName"`
	Decision string `json:"permissionDecision"`
	Reason   string `json:"permissionDecisionReason"`
}

func CheckCodex(c Context, reader io.Reader) CodexDecision {
	res, err := codexEvent(c, reader)
	reason := res.Message
	switch {
	case err != nil:
		reason = "Не удалось проверить действие Codex"
	case res.Decision == Allow:
		return CodexDecision{}
	case res.Decision == Ask:
		reason = "Требуется решение человека: " + reason
	}
	return CodexDecision{Output: &CodexBlock{Event: codexPreToolUse, Decision: string(Deny), Reason: reason}}
}

func codexEvent(c Context, reader io.Reader) (Result, error) {
	var event struct {
		Kind  string          `json:"hook_event_name"`
		Tool  string          `json:"tool_name"`
		CWD   string          `json:"cwd"`
		Input json.RawMessage `json:"tool_input"`
	}
	data, err := io.ReadAll(io.LimitReader(reader, maxDocument+1))
	if err != nil {
		return Result{}, fmt.Errorf("прочитать событие Codex: %w", err)
	}
	if len(data) > maxDocument || json.Unmarshal(data, &event) != nil || event.Kind != codexPreToolUse {
		return Result{}, errors.New("неверное событие Codex")
	}
	if event.Tool != "Bash" && event.Tool != "apply_patch" {
		return unknown, nil
	}
	var input struct {
		Command string `json:"command"`
		Workdir string `json:"workdir"`
	}
	if err = json.Unmarshal(event.Input, &input); err != nil {
		return Result{}, fmt.Errorf("прочитать параметры действия Codex: %w", err)
	}
	cwd := event.CWD
	if !filepath.IsAbs(cwd) {
		return Result{}, errors.New("в событии Codex нет абсолютного рабочего каталога")
	}
	if input.Workdir != "" {
		cwd = join(cwd, input.Workdir)
	}
	tool, payload := ToolShell, map[string]string{"command": input.Command}
	if event.Tool == "apply_patch" {
		tool, payload = ToolPatch, map[string]string{"text": input.Command}
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return Result{}, fmt.Errorf("перевести параметры действия Codex: %w", err)
	}
	normalized, err := json.Marshal(Event{Schema: Schema, Tool: tool, Input: body, CWD: cwd})
	if err != nil {
		return Result{}, fmt.Errorf("перевести событие Codex: %w", err)
	}
	return Check(c, bytes.NewReader(normalized))
}
