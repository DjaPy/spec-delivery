package gate

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
)

var ErrScopeChanged = errors.New("область проекта изменилась; требуется новое подключение")

// GuardScope rechecks the caller's connection binding before and after obtaining a change lock.
func (w Workspace) GuardScope(verify func(context.Context) error) Workspace {
	w.verifyBinding = verify
	return w
}

func (w Workspace) stateIdentity() (fs.FileInfo, error) {
	root, err := w.requireState()
	if err != nil {
		return nil, err
	}
	defer root.Close()
	info, err := root.Stat(currentDir)
	if err != nil {
		return nil, fmt.Errorf(stateDirErr, w.state, err)
	}
	return info, nil
}

func (w Workspace) boundState() (fs.FileInfo, error) {
	if w.verifyBinding == nil {
		return nil, nil
	}
	state, err := w.stateIdentity()
	if err != nil {
		return nil, fmt.Errorf("до блокировки: %w: %w", ErrScopeChanged, err)
	}
	return state, nil
}

func (w Workspace) verifyBoundState(ctx context.Context, before fs.FileInfo) error {
	if before == nil {
		return nil
	}
	if err := w.verifyBinding(ctx); err != nil {
		return err
	}
	after, err := w.stateIdentity()
	if err != nil || !os.SameFile(before, after) {
		return ErrScopeChanged
	}
	return nil
}
