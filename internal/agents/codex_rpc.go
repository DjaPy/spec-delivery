package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"time"
)

const codexResponseLimit = 2 << 20

type codexHook struct {
	Enabled     bool             `json:"enabled"`
	TrustStatus string           `json:"trustStatus"`
	Event       string           `json:"eventName"`
	Matcher     string           `json:"matcher"`
	HandlerType string           `json:"handlerType"`
	Command     string           `json:"command"`
	Async       bool             `json:"async"`
	Handler     codexHookHandler `json:"handler,omitempty"`
}

type codexHookHandler struct {
	Type    string `json:"type"`
	Async   bool   `json:"async"`
	Command string `json:"command"`
}

func (h codexHook) sddCommand() string {
	if h.Event != "preToolUse" || !h.matchesAll() {
		return ""
	}
	handler := h.Handler
	if h.HandlerType != "" {
		handler = codexHookHandler{Type: h.HandlerType, Async: h.Async, Command: h.Command}
	}
	if handler.Type != "command" || handler.Async {
		return ""
	}
	switch handler.Command {
	case CodexHookCommand, CodexChainHookCommand:
		return handler.Command
	default:
		return ""
	}
}

func (h codexHook) matchesAll() bool {
	return h.Matcher == "" || h.Matcher == "*" || h.Matcher == ".*"
}

type codexRPC struct {
	writer *json.Encoder
	reader *json.Decoder
}

type requestRPC struct {
	ID     int    `json:"id,omitempty"`
	Method string `json:"method"`
	Params any    `json:"params,omitempty"`
}

func (r codexRPC) send(req requestRPC, output any) error {
	if err := r.writer.Encode(req); err != nil {
		return fmt.Errorf("передать запрос %s: %w", req.Method, err)
	}
	if req.ID == 0 {
		return nil
	}
	for {
		var reply struct {
			ID     int             `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  json.RawMessage `json:"error"`
		}
		if err := r.reader.Decode(&reply); err != nil {
			return fmt.Errorf("прочитать ответ %s: %w", req.Method, err)
		}
		if reply.ID != req.ID {
			continue
		}
		if len(reply.Error) > 0 || len(reply.Result) == 0 {
			return fmt.Errorf("сервер Codex отклонил запрос %s", req.Method)
		}
		if err := json.Unmarshal(reply.Result, output); err != nil {
			return fmt.Errorf("разобрать ответ %s: %w", req.Method, err)
		}
		return nil
	}
}

func listCodexHooks(ctx context.Context, path, dir string) ([]codexHook, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	//nolint:gosec // The path resolves to the installed executable, and the arguments are set here.
	cmd := exec.CommandContext(ctx, path, "-c", codexHooksEnabled, "app-server", "--listen", "stdio://")
	cmd.Dir = dir
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("открыть канал запросов Codex: %w", err)
	}
	defer in.Close()
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("открыть канал ответов Codex: %w", err)
	}
	defer out.Close()
	if err = cmd.Start(); err != nil {
		return nil, fmt.Errorf("запустить локальный сервер Codex: %w", err)
	}
	defer func() {
		cancel()
		_ = cmd.Wait()
	}()
	rpc := codexRPC{
		writer: json.NewEncoder(in),
		reader: json.NewDecoder(io.LimitReader(out, codexResponseLimit)),
	}
	hooks, err := requestCodexHooks(rpc, dir)
	return hooks, err
}

func requestCodexHooks(rpc codexRPC, dir string) ([]codexHook, error) {
	client := map[string]map[string]string{"clientInfo": {"name": "sdd", "version": "1"}}
	var initialized json.RawMessage
	if err := rpc.send(requestRPC{ID: 1, Method: "initialize", Params: client}, &initialized); err != nil {
		return nil, err
	}
	if err := rpc.send(requestRPC{Method: "initialized"}, nil); err != nil {
		return nil, err
	}
	var result struct {
		Data []struct {
			Hooks []codexHook `json:"hooks"`
		} `json:"data"`
	}
	params := map[string][]string{"cwds": {dir}}
	if err := rpc.send(requestRPC{ID: 2, Method: "hooks/list", Params: params}, &result); err != nil {
		return nil, err
	}
	if len(result.Data) != 1 {
		return nil, errors.New("в ответе Codex нет списка для запрошенного каталога")
	}
	hooks := result.Data[0].Hooks
	return hooks, nil
}
