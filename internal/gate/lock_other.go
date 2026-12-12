//go:build solaris

package gate

import "context"

// Without flock (on Solaris), step and gate decision commands are unsupported,
// but the binary still builds and the other commands work.
func (w Workspace) lock(string) (func(), error) {
	return nil, ErrUnsupported
}

func (w Workspace) lockStep(context.Context, string) (func(), error) {
	return nil, ErrUnsupported
}

func (w Workspace) waitDecisionLock(context.Context, string) (func(), error) {
	return nil, ErrUnsupported
}
