//go:build solaris

package gate

// Без flock (Solaris) шаги и решения не запускаются, но остальные команды
// бинаря собираются и работают.
func (w Workspace) lock(string) (func(), error) {
	return nil, ErrUnsupported
}
