package cli

import (
	"crypto/sha256"
	"fmt"
	"path/filepath"
)

func fixtureScopeKey(projectPath string) string {
	digest := sha256.Sum256([]byte(projectPath))
	return fmt.Sprintf("%x", digest)
}

// fixtureScopePath computes the expected path without opening or creating state.
func fixtureScopePath(repoRoot, projectPath string) string {
	key := fixtureScopeKey(projectPath)
	return filepath.Join(repoRoot, ".sdd", "projects-v2", key)
}

func fixtureChangeWorktree(repoRoot, change string) string {
	state := fixtureScopePath(repoRoot, ".")
	return filepath.Join(state, "wt", change)
}
