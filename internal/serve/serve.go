// Package serve dispatches protocol methods and manages the connection lifecycle
// on top of wire. The rules live in ops and gate; the dispatcher just maps requests
// to shared operations and returns JSON.
package serve

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/djapy/spec-delivery/internal/agents"
	"github.com/djapy/spec-delivery/internal/chains"
	"github.com/djapy/spec-delivery/internal/cliout"
	"github.com/djapy/spec-delivery/internal/gate"
	"github.com/djapy/spec-delivery/internal/ops"
	"github.com/djapy/spec-delivery/internal/serve/wire"
)

var methods = []string{
	"project/context", "status", "feature/status", "gate/list", "gate/show", "run/show", "run/list",
	"step/run", "apply", "gate/comment", "gate/accept", "gate/refine", "gate/rollback",
}

func invalidParams(msg string) *wire.Error {
	return &wire.Error{Code: wire.CodeInvalidParams, Message: msg}
}

func internalErr(err error) *wire.Error {
	return &wire.Error{Code: wire.CodeInternalError, Message: err.Error()}
}

func (s *Server) dispatch(ctx context.Context, req wire.Request) (any, *wire.Error) {
	switch req.Method {
	case "project/context":
		return s.projectContext(ctx, req)
	case "status":
		return s.status(ctx, req)
	case "feature/status":
		return s.featureStatus(ctx, req)
	case "gate/list":
		return s.gateList(ctx, req)
	case "gate/show":
		return s.gateShow(ctx, req)
	case "run/show":
		return s.runShow(ctx, req)
	case "run/list":
		return s.runList(ctx, req)
	default:
		return nil, &wire.Error{Code: wire.CodeMethodNotFound, Message: "метод " + req.Method + " не найден"}
	}
}

type initializeParams struct {
	Protocol int `json:"protocol"`
}

type initializeResult struct {
	Protocol int      `json:"protocol"`
	Root     string   `json:"root"`
	Methods  []string `json:"methods"`
}

func (s *Server) initialize(req wire.Request) (any, *wire.Error) {
	var p initializeParams
	if rpcErr := wire.DecodeParams(req.Params, &p); rpcErr != nil {
		return nil, rpcErr
	}
	if p.Protocol != wire.ProtocolVersion {
		return nil, invalidParams(
			fmt.Sprintf("поддерживается протокол %d, получен %d", wire.ProtocolVersion, p.Protocol),
		)
	}
	return initializeResult{Protocol: wire.ProtocolVersion, Root: s.root, Methods: methods}, nil
}

func jsonResult(fn func(io.Writer) error) (json.RawMessage, *wire.Error) {
	var buf bytes.Buffer
	if err := fn(&buf); err != nil {
		return nil, internalErr(err)
	}
	return json.RawMessage(bytes.TrimSpace(buf.Bytes())), nil
}

// optionalArg distinguishes an omitted field from an explicit empty string.
type optionalArg []string

func (a *optionalArg) UnmarshalJSON(data []byte) error {
	var value string
	if err := json.Unmarshal(data, &value); err != nil {
		return fmt.Errorf("ожидалась строка: %w", err)
	}
	*a = optionalArg{value}
	return nil
}

type statusParams struct {
	Change optionalArg `json:"change"`
}

func (s *Server) status(ctx context.Context, req wire.Request) (any, *wire.Error) {
	var p statusParams
	if rpcErr := wire.DecodeParams(req.Params, &p); rpcErr != nil {
		return nil, rpcErr
	}
	dir, err := s.pin.open()
	if err != nil {
		return nil, operationErr(artifactReadError())
	}
	defer dir.Close()
	result, err := ops.StatusIn(ctx, s.root, dir.FS(), s.artifactScope, p.Change...)
	if !s.pin.matches(s.pin.physical) {
		return nil, operationErr(artifactReadError())
	}
	if err != nil {
		return nil, operationErr(err)
	}
	return jsonResult(func(w io.Writer) error {
		return cliout.StatusJSON(w, result.Root, result.Changes, len(p.Change) != 0)
	})
}

type featureParams struct {
	Name optionalArg `json:"name"`
}

func (s *Server) featureStatus(ctx context.Context, req wire.Request) (any, *wire.Error) {
	var p featureParams
	if rpcErr := wire.DecodeParams(req.Params, &p); rpcErr != nil {
		return nil, rpcErr
	}
	dir, err := s.pin.open()
	if err != nil {
		return nil, operationErr(artifactReadError())
	}
	defer dir.Close()
	result, err := ops.FeatureStatusIn(ctx, s.root, dir.FS(), s.artifactScope, p.Name...)
	if !s.pin.matches(s.pin.physical) {
		return nil, operationErr(artifactReadError())
	}
	if err != nil && result.Features == nil {
		return nil, operationErr(err)
	}
	doc, rpcErr := jsonResult(func(w io.Writer) error {
		return cliout.FeatureJSON(w, result.Root, result.Features)
	})
	if rpcErr != nil || err == nil {
		return doc, rpcErr
	}
	return nil, &wire.Error{
		Code: wire.CodeOperationFailed, Message: err.Error(),
		Data: map[string]any{"sddCode": ops.Code(err), "partial": doc},
	}
}

type gateListParams struct {
	Change optionalArg `json:"change"`
}

func (s *Server) gateList(ctx context.Context, req wire.Request) (any, *wire.Error) {
	var p gateListParams
	if rpcErr := wire.DecodeParams(req.Params, &p); rpcErr != nil {
		return nil, rpcErr
	}
	current, rpcErr := s.selectScoped(ctx, "", false, p.Change...)
	if rpcErr != nil {
		return nil, rpcErr
	}
	views, err := current.ws.ListStored(ctx, p.Change)
	if err != nil {
		return nil, operationErr(err)
	}
	return current.gateResult(views)
}

type gateShowParams struct {
	Change string `json:"change"`
	Step   string `json:"step"`
}

func (s *Server) gateShow(ctx context.Context, req wire.Request) (any, *wire.Error) {
	var p gateShowParams
	if rpcErr := wire.DecodeParams(req.Params, &p); rpcErr != nil {
		return nil, rpcErr
	}
	if p.Change == "" || p.Step == "" {
		return nil, invalidParams("нужны change и step")
	}
	current, rpcErr := s.selectScoped(ctx, "", false, p.Change)
	if rpcErr != nil {
		return nil, rpcErr
	}
	view, err := current.ws.ShowStored(ctx, p.Change, p.Step)
	if err != nil {
		return nil, operationErr(err)
	}
	return current.gateResult([]gate.View{view})
}

func (p scopedProject) gateResult(views []gate.View) (any, *wire.Error) {
	return scopedJSON(p.id, func(w io.Writer) error {
		return cliout.GateJSON(w, p.ws.Root(), views)
	})
}

type runShowParams struct {
	ID string `json:"id"`
}

func (s *Server) runShow(ctx context.Context, req wire.Request) (any, *wire.Error) {
	var p runShowParams
	if rpcErr := wire.DecodeParams(req.Params, &p); rpcErr != nil {
		return nil, rpcErr
	}
	if p.ID == "" {
		return nil, invalidParams("нужен id")
	}
	current, rpcErr := s.openScoped(ctx, "", false)
	if rpcErr != nil {
		return nil, rpcErr
	}
	result, err := ops.ReadRun(current.ws, p.ID)
	if err != nil {
		return nil, operationErr(err)
	}
	if result.Chain != nil {
		return scopedJSON(current.id, func(w io.Writer) error {
			return cliout.ChainJSON(w, result.Root, []chains.Record{*result.Chain})
		})
	}
	return scopedJSON(current.id, func(w io.Writer) error {
		return cliout.RunJSON(w, result.Root, *result.Step)
	})
}

type runListDoc struct {
	Schema  int           `json:"schema"`
	ScopeID string        `json:"scopeId"`
	Runs    []runListItem `json:"runs"`
}

type runListItem struct {
	ID    string `json:"id"`
	Kind  string `json:"kind"`
	Phase string `json:"phase"`
	State string `json:"state"`
}

func (s *Server) runList(ctx context.Context, req wire.Request) (any, *wire.Error) {
	var p struct{}
	if rpcErr := wire.DecodeParams(req.Params, &p); rpcErr != nil {
		return nil, rpcErr
	}
	current, rpcErr := s.openScoped(ctx, "", false)
	if rpcErr != nil {
		return nil, rpcErr
	}
	headers, err := current.ws.ListRuns()
	if err != nil {
		return nil, operationErr(err)
	}
	doc := runListDoc{Schema: 1, ScopeID: current.id, Runs: make([]runListItem, 0, len(headers))}
	for _, h := range headers {
		doc.Runs = append(doc.Runs, runListItem{ID: h.ID, Kind: h.Kind, Phase: h.Phase, State: h.State})
	}
	return doc, nil
}

type applyParams struct {
	scopeParams
	Change  string      `json:"change"`
	Agent   string      `json:"agent"`
	Model   string      `json:"model"`
	Timeout optionalArg `json:"timeout"`
}

type stepRunParams struct {
	applyParams
	Step string `json:"step"`
}

type scopedRun struct {
	ops.RunRequest
	scopeParams
}

func parseRun(req wire.Request) (scopedRun, *wire.Error) {
	var p stepRunParams
	params := any(&p)
	if req.Method == "apply" {
		params = &p.applyParams
	}
	if rpcErr := wire.DecodeParams(req.Params, params); rpcErr != nil {
		return scopedRun{}, rpcErr
	}
	if p.Change == "" || p.Agent == "" {
		return scopedRun{}, invalidParams("нужны change и agent")
	}
	if req.Method == "step/run" && p.Step == "" {
		return scopedRun{}, invalidParams("нужен step")
	}
	timeout := agents.DefaultTimeout
	if len(p.Timeout) != 0 {
		parsed, err := time.ParseDuration(p.Timeout[0])
		if err != nil || parsed <= 0 {
			return scopedRun{}, invalidParams("timeout должен быть положительной длительностью")
		}
		timeout = parsed
	}
	return scopedRun{
		RunRequest:  ops.RunRequest{Change: p.Change, Step: p.Step, Agent: p.Agent, Model: p.Model, Timeout: timeout},
		scopeParams: p.scopeParams,
	}, nil
}

func (s *Server) execute(ctx context.Context, req scopedRun) (any, *wire.Error) {
	current, rpcErr := s.selectScoped(ctx, req.ScopeID, true, req.Change)
	if rpcErr != nil {
		return nil, rpcErr
	}
	outcome, runErr := ops.RunIn(ctx, current.ws, req.RunRequest)
	if errors.Is(runErr, gate.ErrScopeChanged) {
		return nil, s.boundOperationError(runErr)
	}
	if outcome.Result.Record.ID == "" {
		return nil, operationErr(runErr)
	}
	runDoc, jsonErr := jsonResult(func(w io.Writer) error {
		return cliout.RunJSON(w, outcome.Root, outcome.Result.Record)
	})
	if jsonErr != nil {
		return nil, jsonErr
	}
	code := ops.CodeOK
	switch {
	case runErr != nil:
		code = ops.Code(runErr)
	case outcome.Result.Record.Pending:
		code = ops.CodeGatePending
	}
	return struct {
		Run     json.RawMessage `json:"run"`
		SDDCode int             `json:"sddCode"`
		ScopeID string          `json:"scopeId"`
	}{Run: runDoc, SDDCode: code, ScopeID: current.id}, nil
}

type gateVersionParams struct {
	scopeParams
	Change  string `json:"change"`
	Step    string `json:"step"`
	Attempt int    `json:"attempt"`
	Post    string `json:"post"`
}

type gateCommentParams struct {
	gateVersionParams
	File string          `json:"file"`
	Line int             `json:"line"`
	Text json.RawMessage `json:"text"`
}

type requestAction func(context.Context) (any, *wire.Error)

func (s *Server) prepareComment(req wire.Request) (requestAction, *wire.Error) {
	var p gateCommentParams
	if rpcErr := wire.DecodeParams(req.Params, &p); rpcErr != nil {
		return nil, rpcErr
	}
	if p.Change == "" || p.Step == "" || p.Attempt < 1 || p.Post == "" || p.File == "" || p.Line < 1 {
		return nil, invalidParams("нужны change, step, attempt, post, file и line")
	}
	text, rpcErr := stringParam(p.Text, "text")
	if rpcErr != nil {
		return nil, rpcErr
	}
	return func(ctx context.Context) (any, *wire.Error) {
		return s.gateComment(ctx, p, text)
	}, nil
}

func (s *Server) gateComment(ctx context.Context, p gateCommentParams, text string) (any, *wire.Error) {
	current, rpcErr := s.selectScoped(ctx, p.ScopeID, true, p.Change)
	if rpcErr != nil {
		return nil, rpcErr
	}
	view, err := current.ws.CommentExpected(
		ctx,
		p.Change,
		p.Step,
		gate.ExpectedVersion{Attempt: p.Attempt, Post: p.Post},
		p.File,
		p.Line,
		text,
	)
	if err != nil {
		return nil, s.boundOperationError(err)
	}
	return current.gateResult([]gate.View{view})
}

func stringParam(raw json.RawMessage, name string) (string, *wire.Error) {
	var value string
	if len(raw) == 0 || raw[0] != '"' || json.Unmarshal(raw, &value) != nil {
		return "", invalidParams(name + " должен быть строкой")
	}
	return value, nil
}

type decisionParams struct {
	gateVersionParams
	state  gate.State
	refine gate.Refine
	reason string
}

func parseDecision(req wire.Request) (decisionParams, *wire.Error) {
	var decision decisionParams
	switch req.Method {
	case "gate/accept":
		var p struct {
			gateVersionParams
			Reason json.RawMessage `json:"reason"`
		}
		if rpcErr := wire.DecodeParams(req.Params, &p); rpcErr != nil {
			return decision, rpcErr
		}
		decision.gateVersionParams = p.gateVersionParams
		decision.state = gate.StateAccepted
		if p.Reason != nil {
			reason, rpcErr := stringParam(p.Reason, "reason")
			if rpcErr != nil {
				return decision, rpcErr
			}
			if strings.TrimSpace(reason) == "" || strings.ContainsAny(reason, "\r\n") {
				return decision, invalidParams("reason должен быть непустой строкой без переносов")
			}
			decision.reason = reason
		}
	case "gate/refine":
		var p struct {
			gateVersionParams
			Kind string `json:"kind"`
		}
		if rpcErr := wire.DecodeParams(req.Params, &p); rpcErr != nil {
			return decision, rpcErr
		}
		refine, err := gate.ParseRefine(p.Kind)
		if err != nil {
			return decision, invalidParams(err.Error())
		}
		decision.gateVersionParams = p.gateVersionParams
		decision.state = gate.StateRefined
		decision.refine = refine
	default:
		if rpcErr := wire.DecodeParams(req.Params, &decision.gateVersionParams); rpcErr != nil {
			return decision, rpcErr
		}
		decision.state = gate.StateRolledBack
	}
	return decision, nil
}

func (s *Server) prepareDecision(req wire.Request) (requestAction, *wire.Error) {
	p, rpcErr := parseDecision(req)
	if rpcErr != nil {
		return nil, rpcErr
	}
	if p.Change == "" || p.Step == "" || p.Attempt < 1 || p.Post == "" {
		return nil, invalidParams("нужны change, step, attempt и post")
	}
	return func(ctx context.Context) (any, *wire.Error) {
		return s.gateDecide(ctx, p)
	}, nil
}

func (s *Server) gateDecide(ctx context.Context, p decisionParams) (any, *wire.Error) {
	current, rpcErr := s.selectScoped(ctx, p.ScopeID, true, p.Change)
	if rpcErr != nil {
		return nil, rpcErr
	}
	view, err := current.ws.DecideExpected(
		ctx,
		p.Change,
		p.Step,
		gate.ExpectedVersion{Attempt: p.Attempt, Post: p.Post},
		p.state,
		p.refine,
		p.reason,
	)
	if err != nil {
		return nil, s.boundOperationError(err)
	}
	return current.gateResult([]gate.View{view})
}

// gateErr maps ErrConflict to gate-conflict and reports the CLI exit code for
// other gate errors.
func gateErr(err error) *wire.Error {
	if errors.Is(err, gate.ErrConflict) {
		return &wire.Error{
			Code:    wire.CodeGateConflict,
			Message: err.Error(),
			Data:    map[string]any{"kind": "gate-conflict"},
		}
	}
	return operationErr(err)
}

func operationErr(err error) *wire.Error {
	code := ops.CodeIOError
	if err != nil {
		code = ops.Code(err)
	}
	return &wire.Error{Code: wire.CodeOperationFailed, Message: errText(err), Data: map[string]any{"sddCode": code}}
}

func errText(err error) string {
	if err == nil {
		return "операция не выполнена"
	}
	return err.Error()
}
