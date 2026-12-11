package agents

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"

	"github.com/djapy/spec-delivery/internal/execgroup"
)

const maxAgentEvent = 1 << 20

type extensionEvents struct {
	line     []byte
	skipping bool
	stop     string
}

// Обработка потока нужна отдельно от хвоста вывода: ошибка модели может попасть
// за пределы сохраняемых 8 КиБ, даже если программа завершилась с кодом 0.
func (e *extensionEvents) Write(p []byte) (int, error) {
	n := len(p)
	for len(p) > 0 {
		line, rest, ended := bytes.Cut(p, []byte{'\n'})
		if !e.skipping {
			if len(e.line)+len(line) > maxAgentEvent {
				e.skipping = true
			} else {
				e.line = append(e.line, line...)
			}
		}
		if ended {
			e.finishLine()
		}
		p = rest
	}
	return n, nil
}

func (e *extensionEvents) finishLine() {
	if !e.skipping && len(e.line) > 0 {
		var item struct {
			Type    string `json:"type"`
			Message struct {
				Role string `json:"role"`
				Stop string `json:"stopReason"`
			} `json:"message"`
		}
		if err := json.Unmarshal(e.line, &item); err == nil && item.Type == "message_end" &&
			item.Message.Role == "assistant" && item.Message.Stop != "" {
			e.stop = item.Message.Stop
		}
	}
	e.line = e.line[:0]
	e.skipping = false
}

func launchExtensionAgent(ctx context.Context, id ID, args []string, req Request) (Result, error) {
	var events extensionEvents
	var env []string
	if req.Review {
		env = launchEnv(true)
	}
	res, err := execgroup.Execute(ctx, execgroup.Request{
		Path: string(id), Args: args, Dir: req.Dir, Input: req.Prompt, Timeout: req.Timeout, Inspect: &events, Env: env,
	})
	if err != nil {
		return res, fmt.Errorf("запустить %s: %w", id, err)
	}
	if res.State != execgroup.Passed {
		return res, nil
	}
	events.finishLine()
	switch events.stop {
	case "error":
		return res, fmt.Errorf("%s сообщил об ошибке обращения к модели", id)
	case "aborted":
		res.State = execgroup.Interrupted
	}
	return res, nil
}
