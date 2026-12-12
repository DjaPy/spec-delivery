//go:build unix

package cli

import (
	"errors"
	"fmt"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

// ownedStdio duplicates the normally blocking stdin or stdout with O_NONBLOCK
// so Go can cancel pending I/O on close. EPIPE on the duplicate won't kill the
// process with SIGPIPE, giving the service time to save the interrupted run.
func ownedStdio(file *os.File) (stdioFile, error) {
	raw, err := file.SyscallConn()
	if err != nil {
		return stdioFile{}, fmt.Errorf("получить поток: %w", err)
	}
	descriptor := stdioDescriptor{fd: -1}
	if err := raw.Control(descriptor.dup); err != nil {
		return stdioFile{}, fmt.Errorf("дублировать поток: %w", err)
	}
	if descriptor.err != nil {
		return stdioFile{}, fmt.Errorf("дублировать поток: %w", descriptor.err)
	}
	owned := os.NewFile(uintptr(descriptor.fd), file.Name())
	cleanup := func() {
		_ = owned.Close()
		if descriptor.flags&unix.O_NONBLOCK == 0 {
			_ = raw.Control(func(fd uintptr) {
				_ = syscall.SetNonblock(int(fd), false)
			})
		}
	}
	return stdioFile{File: owned, cleanup: cleanup}, nil
}

type stdioDescriptor struct {
	fd    int
	flags int
	err   error
}

func (d *stdioDescriptor) dup(original uintptr) {
	d.flags, d.err = unix.FcntlInt(original, unix.F_GETFL, 0)
	if d.err != nil {
		return
	}
	d.fd, d.err = unix.FcntlInt(original, unix.F_DUPFD_CLOEXEC, 3)
	if d.err != nil {
		return
	}
	if err := syscall.SetNonblock(d.fd, true); err != nil {
		d.err = errors.Join(err, syscall.Close(d.fd))
	}
}
