package serve

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/djapy/spec-delivery/internal/gate"
	"github.com/djapy/spec-delivery/internal/observe"
	"github.com/djapy/spec-delivery/internal/ops"
	"github.com/djapy/spec-delivery/internal/serve/wire"
)

type projectContext struct {
	Root        string `json:"root"`
	GitRoot     string `json:"gitRoot"`
	ProjectPath string `json:"projectPath"`
	ScopeID     string `json:"scopeId"`
}

type scopeBinding struct {
	project gate.ProjectScope
	git     fs.FileInfo
	id      string
	lost    bool
}

type scopeParams struct {
	ScopeID string `json:"scopeId"`
}

type scopedProject struct {
	ws gate.Workspace
	id string
}

func scopeConflict(message string) *wire.Error {
	return &wire.Error{Code: wire.CodeScopeConflict, Message: message, Data: kind("scope-conflict")}
}

func scopeUnavailable() *wire.Error {
	return &wire.Error{
		Code: wire.CodeScopeUnavailable, Message: "область состояния проекта Git недоступна",
		Data: kind("scope-unavailable"),
	}
}

func (s *Server) projectContext(ctx context.Context, req wire.Request) (any, *wire.Error) {
	var p struct{}
	if rpcErr := wire.DecodeParams(req.Params, &p); rpcErr != nil {
		return nil, rpcErr
	}
	current, rpcErr := s.openScoped(ctx, "", false)
	if rpcErr != nil {
		return nil, rpcErr
	}
	scope := current.ws.Scope()
	return projectContext{
		Root:        s.root,
		GitRoot:     scope.RepoRoot,
		ProjectPath: scope.ProjectPath,
		ScopeID:     current.id,
	}, nil
}

// A connection can bind once; path comparison alone would accept a replacement Git directory.
func (s *Server) openScoped(ctx context.Context, suppliedID string, writing bool) (scopedProject, *wire.Error) {
	s.scopeMu.Lock()
	defer s.scopeMu.Unlock()
	if s.scope.lost {
		return scopedProject{}, scopeConflict("область проекта изменилась; требуется новое подключение")
	}
	if writing && (s.scope.id == "" || suppliedID != s.scope.id) {
		return scopedProject{}, scopeConflict("scopeId не подтверждает область этого подключения")
	}
	if !s.matchesPinnedSource() {
		s.scope.lost = true
		return scopedProject{}, scopeConflict(errArtifactProject.Error())
	}
	// Open the original path, not the physical one, so gate.Open checks
	// whether the alias crosses a checkout boundary.
	ws, err := gate.Open(ctx, s.root)
	if err != nil {
		return scopedProject{}, s.scopeFailure(err)
	}
	project := ws.Scope()
	resolved := filepath.Join(ws.Checkout().Dir(), filepath.FromSlash(project.ProjectPath))
	if !s.pin.matches(s.root) || !s.pin.matches(resolved) {
		s.scope.lost = true
		return scopedProject{}, scopeConflict(errArtifactProject.Error())
	}
	git, err := project.GitIdentity()
	if err != nil {
		return scopedProject{}, s.scopeFailure(err)
	}
	if !s.bindScope(project, git) {
		return scopedProject{}, scopeConflict("область проекта изменилась; требуется новое подключение")
	}
	if s.scope.id == "" {
		s.scope.id = rand.Text()
	}
	return scopedProject{ws: ws, id: s.scope.id}, nil
}

// The baseline and RPC may arrive in either order. The first verified Git
// identity pins both; only a successful RPC lookup grants a scope ID.
func (s *Server) bindScope(project gate.ProjectScope, git fs.FileInfo) bool {
	if s.scope.lost {
		return false
	}
	if s.scope.git == nil {
		s.scope.project, s.scope.git = project, git
	} else if s.scope.project != project || !os.SameFile(s.scope.git, git) {
		s.scope.lost = true
		return false
	}
	return true
}

func (s *Server) observeScope(project gate.ProjectScope, git fs.FileInfo) bool {
	s.scopeMu.Lock()
	defer s.scopeMu.Unlock()
	return s.bindScope(project, git)
}

func (s *Server) scopeFailure(err error) *wire.Error {
	if s.scope.id == "" || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return scopeUnavailable()
	}
	s.scope.lost = true
	return scopeConflict("область проекта изменилась или стала недоступна; требуется новое подключение")
}

func (s *Server) selectScoped(
	ctx context.Context,
	id string,
	writing bool,
	selection ...string,
) (scopedProject, *wire.Error) {
	current, rpcErr := s.openScoped(ctx, id, writing)
	if rpcErr != nil {
		return scopedProject{}, rpcErr
	}
	if err := ops.ValidateGateSelection(s.pin.physical, selection...); err != nil {
		return scopedProject{}, operationErr(err)
	}
	if writing {
		current.ws = current.ws.GuardScope(func(ctx context.Context) error {
			if _, rpcErr := s.openScoped(ctx, id, true); rpcErr != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				return gate.ErrScopeChanged
			}
			return nil
		})
	}
	return current, nil
}

func (s *Server) artifactScope(ctx context.Context, _ string) (gate.Workspace, error) {
	current, rpcErr := s.openScoped(ctx, "", false)
	if rpcErr != nil {
		return gate.Workspace{}, nil
	}
	return current.ws, nil
}

func (s *Server) boundOperationError(err error) *wire.Error {
	if errors.Is(err, gate.ErrScopeChanged) {
		s.scopeMu.Lock()
		defer s.scopeMu.Unlock()
		return s.scopeFailure(err)
	}
	return gateErr(err)
}

func (s *Server) notificationParams(event observe.Event) any {
	s.scopeMu.Lock()
	defer s.scopeMu.Unlock()
	if event.Method == "state/changed" {
		if s.observer.LostScope(s.scope.project, s.scope.git) {
			s.scope.lost = true
		}
		return event.Params
	}
	if s.scope.lost || s.scope.id == "" || !s.observer.MatchesScope(s.scope.project, s.scope.git) {
		return nil
	}
	id := scopeParams{ScopeID: s.scope.id}
	switch p := event.Params.(type) {
	case observe.GatePending:
		return struct {
			observe.GatePending
			scopeParams
		}{p, id}
	case observe.RunProgress:
		return struct {
			observe.RunProgress
			scopeParams
		}{p, id}
	default:
		return nil
	}
}

func scopedJSON(id string, fn func(io.Writer) error) (any, *wire.Error) {
	doc, rpcErr := jsonResult(fn)
	if rpcErr != nil {
		return nil, rpcErr
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(doc, &fields); err != nil {
		return nil, internalErr(err)
	}
	encodedID, err := json.Marshal(id)
	if err != nil {
		return nil, internalErr(err)
	}
	fields["scopeId"] = encodedID
	return fields, nil
}
