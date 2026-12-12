package vcs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

const (
	GitBinary   = "git"
	headRev     = "HEAD"
	branchRefs  = "refs/heads/"
	branchSpace = "change/"
	colon       = ":"
	envSep      = "="
	argSep      = " "
	errSep      = colon + " "
	nul         = "\x00"
	empty       = ""
	lineSep     = "\n"
	hexDigits   = "0123456789abcdef"

	insideWorkTree = "true"
	notARepository = "not a git repository"
	stderrTailSize = 2 << 10
)

const projectBranchSpace = "sdd-v2/" + branchSpace

var hashLengths = []int{40, 64}

const (
	cmdAdd            = "add"
	cmdCatFile        = "cat-file"
	cmdCheckRefFormat = "check-ref-format"
	cmdCheckoutIndex  = "checkout-index"
	cmdCommitTree     = "commit-tree"
	CmdConfig         = "config"
	cmdForEachRef     = "for-each-ref"
	cmdHashObject     = "hash-object"
	cmdDiffTree       = "diff-tree"
	cmdList           = "list"
	cmdLsTree         = "ls-tree"
	CmdLsFiles        = "ls-files"
	cmdReadTree       = "read-tree"
	CmdRevParse       = "rev-parse"
	cmdSymbolicRef    = "symbolic-ref"
	CmdUpdateRef      = "update-ref"
	CmdWorktree       = "worktree"
	cmdWriteTree      = "write-tree"

	objBlob = "blob"

	flagAbsGitDir      = "--absolute-git-dir"
	flagAll            = "--all"
	flagBranch         = "-b"
	flagConfig         = "-c"
	flagEndOfOptions   = "--end-of-options"
	flagPathspecs      = "--"
	flagForce          = "--force"
	flagGet            = "--get"
	flagGlobal         = "--global"
	flagIncludes       = "--includes"
	flagSystem         = "--system"
	flagRefFormat      = "--format=%(objectname) %(refname) %(symref)"
	flagNoDeref        = "--no-deref"
	flagNoRecurse      = "--no-recurse"
	flagCommonDir      = "--git-common-dir"
	flagPathAbsolute   = "--path-format=absolute"
	flagOthers         = "--others"
	flagExcludeStd     = "--exclude-standard"
	flagIgnored        = "--ignored"
	flagDirectory      = "--directory"
	flagInsideWorkTree = "--is-inside-work-tree"
	flagMessage        = "-m"
	flagNameOnly       = "--name-only"
	flagNoGPGSign      = "--no-gpg-sign"
	flagNoRenames      = "--no-renames"
	flagObjectType     = "--format=%(objecttype)"
	flagObjectMode     = "--format=%(objectmode)"
	flagParent         = "-p"
	flagPorcelain      = "--porcelain"
	flagQuiet          = "--quiet"
	flagRaw            = "--raw"
	flagRecursive      = "-r"
	flagShowPrefix     = "--show-prefix"
	flagStdin          = "--stdin"
	flagVerify         = "--verify"
	flagWrite          = "-w"
	flagZ              = "-z"
)

// Disable hooks and fsmonitor for internal Git commands. An agent could write
// them into the worktree (for example, with a relative core.hooksPath), and they
// would run on the machine of the person making the gate decision.
var safeConfig = []string{
	flagConfig, "core.quotepath=off",
	flagConfig, "core.hooksPath=" + os.DevNull,
	flagConfig, "core.fsmonitor=false",
}

var userFiles = []struct{ key, file string }{
	{key: "core.excludesFile", file: "ignore"},
	{key: "core.attributesFile", file: "attributes"},
}

var userScopes = []string{flagGlobal, flagSystem}

// Git uses these variables to select the repository, index, and configuration
// (git rev-parse --local-env-vars). If inherited from a hook or IDE, they could
// cause a snapshot to capture the wrong tree.
var repoEnv = []string{
	"GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_CONFIG", "GIT_CONFIG_PARAMETERS", "GIT_CONFIG_COUNT",
	"GIT_OBJECT_DIRECTORY", "GIT_DIR", "GIT_WORK_TREE", "GIT_IMPLICIT_WORK_TREE", "GIT_GRAFT_FILE",
	"GIT_INDEX_FILE", "GIT_NO_REPLACE_OBJECTS", "GIT_REPLACE_REF_BASE", "GIT_PREFIX",
	"GIT_SHALLOW_FILE", "GIT_COMMON_DIR", "GIT_INTERNAL_SUPER_PREFIX",
}

// Treat paths as filenames, not pathspecs: :(top)a.go must not trigger pathspec magic.
var literalPaths = []string{envLiteral}

const (
	envLocale    = "LC_ALL=C"
	envNoPrompt  = "GIT_TERMINAL_PROMPT=0"
	envLiteral   = "GIT_LITERAL_PATHSPECS=1"
	envIndexFile = "GIT_INDEX_FILE="
	envGitDir    = "GIT_DIR="
	envWorkTree  = "GIT_WORK_TREE="
	envXDGConfig = "XDG_CONFIG_HOME"
	envHome      = "HOME"
	xdgDefault   = ".config"
	gitConfigDir = GitBinary

	envAuthorName     = "GIT_AUTHOR_NAME="
	envAuthorEmail    = "GIT_AUTHOR_EMAIL="
	envCommitterName  = "GIT_COMMITTER_NAME="
	envCommitterEmail = "GIT_COMMITTER_EMAIL="
	identityName      = "sdd"
	identityEmail     = "sdd@localhost"
)

type PreflightError struct{ msg string }

func (e PreflightError) Error() string { return e.msg }

var (
	ErrNoGit        = PreflightError{"git не найден в PATH"}
	ErrNotRepo      = PreflightError{"каталог не внутри рабочего дерева git"}
	ErrNoHead       = PreflightError{"в репозитории нет ни одного коммита"}
	ErrBadName      = PreflightError{"имя не годится для ветки git"}
	ErrNotCommitted = PreflightError{
		"change не закоммичен: его tasks.md нет в коммите, от которого строится worktree",
	}
	ErrBranchBusy          = PreflightError{"ветка change'а уже выбрана в другом рабочем дереве"}
	ErrWrongWorktreeBranch = PreflightError{"рабочая копия открыта вне ветки изменения"}
	ErrLostWorktree        = PreflightError{
		"каталога worktree change'а нет: незакрытую попытку закроет sdd step abort, " +
			"а git worktree prune освободит ветку для нового step start",
	}
	ErrUnlinkedWorktree = PreflightError{
		"git не знает worktree change'а: если репозиторий переносили, выполните git worktree repair " +
			"с путём каталога worktree; если worktree удалён, незакрытую попытку закроет sdd step abort",
	}
	ErrSwappedGit = PreflightError{
		"файл .git в worktree change'а ведёт не в его служебный каталог: выполните git worktree repair",
	}
	ErrSubmodule  = PreflightError{"шаг затронул подмодуль или вложенный репозиторий: откат не поддерживается"}
	ErrNestedRepo = PreflightError{
		"в worktree вложенный git-репозиторий без коммитов: удалите его или закоммитьте в нём работу",
	}
)

const worktreeErr = "worktree %s: %w"

type Error struct {
	Args   []string
	Stderr string
	Err    error
}

func (e Error) Error() string {
	args := strings.Join(e.Args, argSep)
	cause := e.Err.Error()
	msg := GitBinary + argSep + args + errSep + cause
	if e.Stderr != empty {
		msg += errSep + e.Stderr
	}
	return msg
}

func (e Error) Unwrap() error { return e.Err }

type Repo struct {
	bin        string
	dir        string
	env        []string
	config     []string
	projectKey string
}

func Open(ctx context.Context, dir string) (Repo, error) {
	bin, err := exec.LookPath(GitBinary)
	if err != nil {
		return Repo{}, ErrNoGit
	}
	r := Repo{bin: bin, dir: dir}

	out, err := r.output(ctx, nil, CmdRevParse, flagInsideWorkTree)
	gitErr, ok := errors.AsType[Error](err)
	if ok && strings.Contains(gitErr.Stderr, notARepository) {
		return Repo{}, ErrNotRepo
	}
	if err != nil {
		return Repo{}, err
	}
	inside := strings.TrimSpace(string(out))
	if inside != insideWorkTree {
		return Repo{}, ErrNotRepo
	}
	r.config, err = r.userConfig(ctx)
	if err != nil {
		return Repo{}, err
	}
	return r, nil
}

func (r Repo) userConfig(ctx context.Context) ([]string, error) {
	var args []string
	for _, f := range userFiles {
		value, err := r.userValue(ctx, f.key)
		if err != nil {
			return nil, err
		}
		if value == empty {
			value = defaultUserFile(f.file)
		}
		args = append(args, flagConfig, f.key+envSep+value)
	}
	return args, nil
}

func (r Repo) userValue(ctx context.Context, key string) (string, error) {
	for _, scope := range userScopes {
		out, err := r.output(ctx, nil, CmdConfig, scope, flagIncludes, flagGet, key)
		if missingOptionalValue(ctx, err) {
			continue
		}
		if err != nil {
			return empty, err
		}
		value := strings.TrimSpace(string(out))
		return value, nil
	}
	return empty, nil
}

func defaultUserFile(name string) string {
	base := os.Getenv(envXDGConfig)
	if base == empty {
		home := os.Getenv(envHome)
		if home == empty {
			return empty
		}
		base = filepath.Join(home, xdgDefault)
	}
	file := filepath.Join(base, gitConfigDir, name)
	return file
}

func (r Repo) Dir() string { return r.dir }

func (r Repo) At(dir string) Repo {
	r.dir = dir
	return r
}

// WithProject scopes change branches to a caller-supplied 64-digit hex project key.
func (r Repo) WithProject(key string) Repo {
	r.projectKey = key
	return r
}

// MainTree returns the first entry in the worktree list. --git-common-dir
// points to the .git directory, which need not be inside the main worktree.
func (r Repo) MainTree(ctx context.Context) (string, error) {
	trees, err := r.worktrees(ctx)
	if err != nil {
		return empty, err
	}
	if len(trees) == 0 || trees[0].path == empty {
		return empty, ErrNotRepo
	}
	main := trees[0].path
	return main, nil
}

func (r Repo) Prefix(ctx context.Context) (string, error) {
	out, err := r.output(ctx, nil, CmdRevParse, flagShowPrefix)
	if err != nil {
		return empty, err
	}
	prefix := strings.TrimSpace(string(out))
	return prefix, nil
}

func (r Repo) IgnoredBySnapshot(ctx context.Context, file string) (bool, error) {
	var ignored bool
	err := r.withHeadIndex(ctx, func(env []string) error {
		_, err := r.output(ctx, env, "check-ignore", flagQuiet, flagPathspecs, "./"+file)
		if err == nil {
			ignored = true
			return nil
		}
		if exit, ok := errors.AsType[*exec.ExitError](err); ok && exit.ExitCode() == 1 {
			return nil
		}
		return fmt.Errorf("проверить исключение Git для %q: %w", file, err)
	})
	return ignored, err
}

func (r Repo) Tracked(ctx context.Context, path string) (bool, error) {
	out, err := r.output(ctx, literalPaths, CmdLsFiles, flagZ, flagPathspecs, path)
	if err != nil {
		return false, err
	}
	tracked := len(out) > 0
	return tracked, nil
}

func (r Repo) CheckRefName(ctx context.Context, name string) error {
	if name == empty || strings.Contains(name, pathSep) {
		return ErrBadName
	}
	ref := r.ChangeBranchRef(name)
	_, err := r.output(ctx, nil, cmdCheckRefFormat, ref)
	if _, ok := errors.AsType[*exec.ExitError](err); ok {
		return ErrBadName
	}
	return err
}

func Branch(change string) string { return branchSpace + change }

func BranchRef(change string) string {
	branch := Branch(change)
	return branchRefs + branch
}

func (r Repo) ChangeBranch(name string) string {
	if r.projectKey == empty {
		return Branch(name)
	}
	return projectBranchSpace + r.projectKey + pathSep + name
}

func (r Repo) ChangeBranchRef(name string) string {
	branch := r.ChangeBranch(name)
	return branchRefs + branch
}

// ValidHash accepts only a hash because the value from the state file is passed
// to Git as an argument. An option such as --output=<file> must be rejected.
func ValidHash(hash string) bool {
	if !slices.Contains(hashLengths, len(hash)) {
		return false
	}
	for _, r := range hash {
		if !strings.ContainsRune(hexDigits, r) {
			return false
		}
	}
	return true
}

func (r Repo) Refs(ctx context.Context, prefix string) (map[string]string, error) {
	return r.listRefs(ctx, prefix, false)
}

// ObservedRefs is for change detection, not for resolving execution state.
func (r Repo) ObservedRefs(ctx context.Context, prefix string) (map[string]string, error) {
	return r.listRefs(ctx, prefix, true)
}

func (r Repo) listRefs(ctx context.Context, prefix string, allowSymbolic bool) (map[string]string, error) {
	out, err := r.output(ctx, nil, cmdForEachRef, flagRefFormat, flagEndOfOptions, prefix)
	if err != nil {
		return nil, err
	}
	lines := strings.Split(strings.TrimSuffix(string(out), lineSep), lineSep)
	refs := make(map[string]string, len(lines))
	for _, line := range lines {
		if line == empty {
			continue
		}
		fields := strings.Split(line, argSep)
		if len(fields) != 3 || !ValidHash(fields[0]) {
			return nil, errors.New("некорректный список ссылок Git")
		}
		if !allowSymbolic && fields[2] != empty {
			return nil, fmt.Errorf("%w: %s", ErrSymbolicRef, fields[1])
		}
		refs[fields[1]] = fields[0]
	}
	return refs, nil
}

func (r Repo) HasFile(ctx context.Context, rev, file string) (bool, error) {
	out, err := r.output(ctx, literalPaths, cmdLsTree, flagObjectType, flagEndOfOptions, rev, flagPathspecs, file)
	if err != nil {
		return false, err
	}
	kind := strings.TrimSpace(string(out))
	return kind == objBlob, nil
}

func (r Repo) ReadBlob(ctx context.Context, rev, file string) ([]byte, error) {
	object := rev + colon + file
	return r.output(ctx, nil, cmdCatFile, flagEndOfOptions, objBlob, object)
}

// ReadRegular reads a regular file from a saved tree, rejecting symlinks and directories.
func (r Repo) ReadRegular(ctx context.Context, tree, file string) ([]byte, error) {
	out, err := r.output(ctx, literalPaths, cmdLsTree, flagObjectMode, flagEndOfOptions, tree, flagPathspecs, file)
	if err != nil {
		return nil, err
	}
	switch strings.TrimSpace(string(out)) {
	case "":
		return nil, fs.ErrNotExist
	case "100644", "100755":
		data, readErr := r.ReadBlob(ctx, tree, file)
		return data, readErr
	default:
		return nil, fmt.Errorf("%s в дереве Git не обычный файл", file)
	}
}

func (r Repo) output(ctx context.Context, env []string, args ...string) ([]byte, error) {
	return r.outputIn(ctx, env, nil, args...)
}

func (r Repo) outputIn(ctx context.Context, env []string, stdin []byte, args ...string) ([]byte, error) {
	full := slices.Concat(safeConfig, r.config, args)
	cmd := exec.CommandContext(ctx, r.bin, full...) //nolint:gosec // LookPath binary; revisions validated
	cmd.Dir = r.dir
	cmd.Env = slices.Concat(cleanEnv(), []string{envLocale, envNoPrompt}, r.env, env)
	cmd.Stdin = bytes.NewReader(stdin)

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		shown := tail(stderr.String())
		return nil, Error{Args: args, Stderr: shown, Err: err}
	}
	out := stdout.Bytes()
	return out, nil
}

func cleanEnv() []string {
	env := slices.DeleteFunc(os.Environ(), func(kv string) bool {
		name, _, _ := strings.Cut(kv, envSep)
		return slices.Contains(repoEnv, name)
	})
	return env
}

func tail(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > stderrTailSize {
		start := len(s) - stderrTailSize
		s = s[start:]
	}
	return s
}

func splitZ(out []byte) []string {
	fields := strings.Split(string(out), nul)
	last := len(fields) - 1
	if last >= 0 && fields[last] == empty {
		fields = fields[:last]
	}
	return fields
}

func samePath(a, b string) bool {
	ra, errA := filepath.EvalSymlinks(a)
	rb, errB := filepath.EvalSymlinks(b)
	if errA != nil || errB != nil {
		ca := filepath.Clean(a)
		cb := filepath.Clean(b)
		return ca == cb
	}
	return ra == rb
}
