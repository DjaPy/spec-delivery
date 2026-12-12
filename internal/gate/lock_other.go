//go:build solaris

package gate

// Without flock (on Solaris), step and gate decision commands are unsupported,
// but the binary still builds and the other commands work.
func (w Workspace) lock(string) (func(), error) {
	return nil, ErrUnsupported
}
