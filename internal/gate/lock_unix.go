//go:build unix && !solaris

package gate

import (
	"context"
	"errors"
	"fmt"
	"os"
	"syscall"
	"time"
)

type changeLock struct {
	dir  *os.Root
	file *os.File
}

// Keep one opened lock across retries, and reject replacement before using it.
func (w Workspace) lock(change string) (func(), error) {
	return w.lockStep(context.Background(), change)
}

func (w Workspace) lockStep(ctx context.Context, change string) (func(), error) {
	return w.acquireChangeLock(ctx, change, false)
}

func (w Workspace) waitDecisionLock(ctx context.Context, change string) (func(), error) {
	return w.acquireChangeLock(ctx, change, true)
}

func (w Workspace) acquireChangeLock(ctx context.Context, change string, wait bool) (func(), error) {
	state, err := w.boundState()
	if err != nil {
		return nil, err
	}
	lock, err := w.openChangeLock(change)
	if err != nil {
		return nil, err
	}
	verify := func() error { return w.verifyChangeLock(change, lock) }
	if acquireErr := lock.acquire(ctx, wait, verify); acquireErr != nil {
		lock.close()
		return nil, acquireErr
	}
	if state != nil {
		if bindErr := w.verifyBoundState(ctx, state); bindErr != nil {
			lock.close()
			return nil, bindErr
		}
		if verifyErr := verify(); verifyErr != nil {
			lock.close()
			return nil, verifyErr
		}
	}
	return lock.close, nil
}

func (w Workspace) openChangeLock(change string) (changeLock, error) {
	root, err := w.requireState()
	if err != nil {
		return changeLock{}, err
	}
	defer root.Close()
	dir, err := openStatePath(root, changeDir(change), true)
	if err != nil {
		return changeLock{}, err
	}
	file, err := dir.OpenFile(lockFile, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, filePerm)
	if err != nil {
		_ = dir.Close()
		return changeLock{}, fmt.Errorf(stateDirErr, dir.Name(), err)
	}
	return changeLock{dir: dir, file: file}, nil
}

func (w Workspace) verifyChangeLock(change string, held changeLock) error {
	root, err := w.requireState()
	if err != nil {
		return fmt.Errorf("проверить блокировку: %w: %w", ErrScopeChanged, err)
	}
	defer root.Close()
	dir, err := openStatePath(root, changeDir(change), false)
	if err != nil || dir == nil {
		return ErrScopeChanged
	}
	defer dir.Close()
	if !held.matches(dir) {
		return ErrScopeChanged
	}
	return nil
}

func (l changeLock) matches(dir *os.Root) bool {
	wasDir, err := l.dir.Stat(currentDir)
	if err != nil {
		return false
	}
	isDir, err := dir.Stat(currentDir)
	if err != nil || !os.SameFile(wasDir, isDir) {
		return false
	}
	wasFile, err := l.file.Stat()
	if err != nil || !wasFile.Mode().IsRegular() {
		return false
	}
	isFile, err := dir.Lstat(lockFile)
	return err == nil && os.SameFile(wasFile, isFile)
}

func (l changeLock) acquire(ctx context.Context, wait bool, verify func() error) error {
	const retryInterval = 20 * time.Millisecond
	ticker := time.NewTicker(retryInterval)
	defer ticker.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("ожидание блокировки гейта: %w", err)
		}
		if err := verify(); err != nil {
			return err
		}
		err := syscall.Flock(int(l.file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		switch {
		case err == nil:
			return verify()
		case !errors.Is(err, syscall.EWOULDBLOCK):
			return fmt.Errorf(stateDirErr, l.file.Name(), err)
		case !wait:
			return ErrBusy
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("ожидание блокировки гейта: %w", ctx.Err())
		case <-ticker.C:
		}
	}
}

func (l changeLock) close() {
	_ = l.file.Close()
	_ = l.dir.Close()
}
