package serve

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"sync"
	"time"

	"github.com/djapy/spec-delivery/internal/observe"
	"github.com/djapy/spec-delivery/internal/serve/wire"
)

const (
	writeTimeout = 5 * time.Second
	gateWorkers  = 2
)

type Server struct {
	root   string
	pin    artifactPin
	stdin  io.Reader
	stdout io.Writer
	logger *slog.Logger

	shutdown  func()
	observer  *observe.Observer
	workers   sync.WaitGroup
	writeMu   sync.Mutex
	runSlots  chan struct{}
	gateSlots chan struct{}
	ready     bool
	scopeMu   sync.Mutex
	scope     scopeBinding
}

// New creates a server for a single connection. The server owns any closable
// streams, and their Close methods must interrupt pending reads or writes.
func New(root string, stdin io.Reader, stdout io.Writer, logger *slog.Logger) *Server {
	pin := pinArtifacts(root)
	s := &Server{
		root: root, pin: pin, stdin: stdin, stdout: stdout, logger: logger, observer: observe.New(pin.physical),
		runSlots: make(chan struct{}, 1), gateSlots: make(chan struct{}, gateWorkers),
	}
	s.observer.GuardSource(s.observePinnedSource)
	s.observer.GuardScope(s.observeScope)
	return s
}

// SetShutdown registers a callback to notify the entrypoint of a clean EOF
// after any interrupted run has been saved.
func (s *Server) SetShutdown(fn func()) { s.shutdown = fn }

func (s *Server) Start(parent context.Context) error {
	ctx, cancel := context.WithCancelCause(parent)
	closed := make(chan struct{})
	context.AfterFunc(ctx, func() {
		defer close(closed)
		closeStream(s.stdin)
		closeStream(s.stdout)
	})

	err := s.readLoop(ctx, cancel)
	cancel(err)
	<-closed
	s.workers.Wait()
	if cause := context.Cause(ctx); parent.Err() == nil && cause != context.Canceled {
		return fmt.Errorf("соединение: %w", cause)
	}
	if s.shutdown != nil {
		s.shutdown()
	}
	return nil
}

func closeStream(stream any) {
	if closer, ok := stream.(io.Closer); ok {
		_ = closer.Close()
	}
}

func (s *Server) readLoop(ctx context.Context, cancel context.CancelCauseFunc) error {
	reader := wire.NewReader(s.stdin)
	for ctx.Err() == nil {
		frame, err := reader.Read()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("прочитать кадр: %w", err)
		}
		if ctx.Err() != nil {
			return nil
		}
		if err := s.handle(ctx, cancel, frame); err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) handle(ctx context.Context, cancel context.CancelCauseFunc, frame []byte) error {
	req, rpcErr := wire.Decode(frame)
	if rpcErr != nil {
		return s.reply(ctx, req, nil, rpcErr)
	}
	if req.IsNotification() {
		return nil
	}
	if req.Method == "initialize" {
		return s.handshake(ctx, cancel, req)
	}
	if !s.ready {
		rpcErr = &wire.Error{
			Code:    wire.CodeNotInitialized,
			Message: "initialize не выполнен",
			Data:    kind("not-initialized"),
		}
		return s.reply(ctx, req, nil, rpcErr)
	}
	return s.handleReady(ctx, cancel, req)
}

func (s *Server) handleReady(ctx context.Context, cancel context.CancelCauseFunc, req wire.Request) error {
	var action requestAction
	var rpcErr *wire.Error
	slots := s.gateSlots
	switch req.Method {
	case "step/run", "apply":
		slots = s.runSlots
		params, err := parseRun(req)
		rpcErr = err
		action = func(ctx context.Context) (any, *wire.Error) {
			return s.execute(ctx, params)
		}
	case "gate/comment":
		action, rpcErr = s.prepareComment(req)
	case "gate/accept", "gate/refine", "gate/rollback":
		action, rpcErr = s.prepareDecision(req)
	default:
		result, err := s.dispatch(ctx, req)
		return s.reply(ctx, req, result, err)
	}
	if rpcErr != nil {
		return s.reply(ctx, req, nil, rpcErr)
	}
	return s.startAction(ctx, cancel, req, slots, action)
}

func kind(value string) map[string]string { return map[string]string{"kind": value} }

func (s *Server) handshake(ctx context.Context, cancel context.CancelCauseFunc, req wire.Request) error {
	result, rpcErr := s.initialize(req)
	if err := s.reply(ctx, req, result, rpcErr); err != nil {
		return err
	}
	if rpcErr == nil && !s.ready {
		s.ready = true
		s.workers.Go(func() { s.observeChanges(ctx, cancel) })
	}
	return nil
}

// Keep the initial scan off the request path, then reconcile reads that could
// have happened before the first snapshot was taken.
func (s *Server) observeChanges(ctx context.Context, cancel context.CancelCauseFunc) {
	if err := s.observer.Baseline(ctx); err != nil && ctx.Err() == nil {
		s.logger.Warn("наблюдение: источник не прочитан", "error", err)
	}
	if ctx.Err() != nil {
		return
	}
	initial := wire.Notification{Method: "state/changed", Params: observe.StateChanged{Initial: true}}
	if err := s.send(ctx, initial); err != nil {
		cancel(err)
		return
	}
	watcher := s.observer.Service(func(ctx context.Context, events []observe.Event) error {
		for _, e := range events {
			params := s.notificationParams(e)
			if params == nil {
				continue
			}
			if err := s.send(ctx, wire.Notification{Method: e.Method, Params: params}); err != nil {
				cancel(err)
				break
			}
		}
		return nil
	}, s.logger)
	if err := watcher.Start(ctx); err != nil {
		cancel(err)
	}
}

func (s *Server) startAction(
	ctx context.Context, cancel context.CancelCauseFunc, req wire.Request, slots chan struct{}, action requestAction,
) error {
	select {
	case slots <- struct{}{}:
	default:
		rpcErr := &wire.Error{
			Code:    wire.CodeBusy,
			Message: "достигнут предел одновременных операций",
			Data:    kind("busy"),
		}
		return s.reply(ctx, req, nil, rpcErr)
	}
	// Wait for the change-lock outside the read loop so EOF can cancel the wait
	// or an active run. On shutdown, the server waits for the result to be saved.
	s.workers.Go(func() {
		result, rpcErr := action(ctx)
		s.writeMu.Lock()
		<-slots
		err := s.write(ctx, response(req, result, rpcErr))
		s.writeMu.Unlock()
		if err != nil {
			cancel(err)
		}
	})
	return nil
}

func (s *Server) reply(ctx context.Context, req wire.Request, result any, rpcErr *wire.Error) error {
	return s.send(ctx, response(req, result, rpcErr))
}

func response(req wire.Request, result any, rpcErr *wire.Error) any {
	if rpcErr != nil {
		return wire.Failure{ID: req.ID, Error: rpcErr}
	}
	return wire.Result{ID: req.ID, Result: result}
}

func (s *Server) send(ctx context.Context, msg any) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return s.write(ctx, msg)
}

func (s *Server) write(ctx context.Context, msg any) error {
	if ctx.Err() != nil {
		return nil
	}
	// If the client stops reading, don't let a blocked write prevent the read
	// loop from detecting EOF on stdin indefinitely.
	if out, ok := s.stdout.(interface{ SetWriteDeadline(time.Time) error }); ok {
		err := out.SetWriteDeadline(time.Now().Add(writeTimeout))
		if err != nil && !errors.Is(err, os.ErrNoDeadline) {
			return fmt.Errorf("установить срок записи кадра: %w", err)
		}
	}
	err := wire.Write(s.stdout, msg)
	if errors.Is(err, wire.ErrBodyTooLarge) {
		switch doc := msg.(type) {
		case wire.Result:
			err = wire.Write(s.stdout, wire.Failure{ID: doc.ID, Error: internalErr(err)})
		case wire.Failure:
			err = wire.Write(s.stdout, wire.Failure{ID: doc.ID, Error: internalErr(err)})
		}
	}
	if err != nil {
		return fmt.Errorf("записать кадр: %w", err)
	}
	return nil
}
