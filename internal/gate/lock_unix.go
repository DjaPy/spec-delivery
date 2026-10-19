//go:build unix && !solaris

package gate

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// Блокировка не ждёт: вторая команда по тому же change'у получает ErrBusy, а не
// висит молча. flock снимает ядро, если процесс упал, поэтому «зависшего» замка нет.
func (w Workspace) lock(change string) (func(), error) {
	root, err := os.OpenRoot(w.state)
	if err != nil {
		return nil, fmt.Errorf(stateDirErr, w.state, err)
	}
	defer root.Close()
	dir := changeDir(change)
	err = root.MkdirAll(dir, dirPerm)
	if err != nil {
		return nil, fmt.Errorf(stateDirErr, dir, err)
	}
	file := filepath.Join(dir, lockFile)
	f, err := root.OpenFile(file, os.O_CREATE|os.O_RDWR, filePerm)
	if err != nil {
		return nil, fmt.Errorf(stateDirErr, file, err)
	}
	fd := int(f.Fd())
	err = syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		_ = f.Close()
		return nil, ErrBusy
	}
	if err != nil {
		_ = f.Close()
		return nil, fmt.Errorf(stateDirErr, file, err)
	}
	unlock := func() {
		_ = syscall.Flock(fd, syscall.LOCK_UN)
		_ = f.Close()
	}
	return unlock, nil
}
