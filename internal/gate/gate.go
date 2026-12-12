package gate

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/djapy/spec-delivery/internal/change"
	"github.com/djapy/spec-delivery/internal/checks"
	"github.com/djapy/spec-delivery/internal/project"
	"github.com/djapy/spec-delivery/internal/vcs"
)

const (
	StateDir     = ".sdd"
	worktreeDir  = "wt"
	gatesDir     = "gates"
	gateFile     = "gate.yaml"
	commentsFile = "comments.yaml"
	lockFile     = "lock"

	PlaceSep    = ":"
	placeEnd    = PlaceSep + " "
	refPrefix   = "refs/sdd/"
	slash       = "/"
	listSep     = ", "
	gitDirName  = ".git"
	snapPre     = "pre"
	snapPost    = "post"
	snapIgnored = "ignored"
	snapDirs    = "dirs"
	shortHash   = 12

	StepReview = "review"
	StepFixes  = "fixes"

	RuleSectionOpen    = "section-open"
	RuleOutsideSection = "outside-section"
	RuleHiddenIgnore   = "hidden-ignore"

	openErr     = "шаги в %s: %w"
	attemptErr  = "попытка %d: %s"
	changeErr   = "change %s: %w"
	stepErr     = "шаг %s change'а %s: %w"
	worktreeErr = "worktree %s: %w"
	preDiffErr  = "сверить worktree с pre: %w"
	postDiffErr = "сверить worktree с post: %w"
	rulesErr    = "правила игнорирования после шага: %w"
)

type State string

const (
	StateRunning    State = "running"
	StatePending    State = "pending"
	StateAccepted   State = "accepted"
	StateRefined    State = "refined"
	StateRolledBack State = "rolled-back"
	StateAborted    State = "aborted"
)

var states = []State{StateRunning, StatePending, StateAccepted, StateRefined, StateRolledBack, StateAborted}

type Refine string

const (
	RefineDoc  Refine = "doc"
	RefineCode Refine = "code"
	RefineBoth Refine = "both"
)

var (
	refineKinds = []Refine{RefineDoc, RefineCode, RefineBoth}
	rules       = []string{RuleSectionOpen, RuleOutsideSection, RuleHiddenIgnore}
)

type Finding struct {
	Rule    string `yaml:"rule"`
	File    string `yaml:"file"`
	Line    int    `yaml:"line"`
	Message string `yaml:"message"`
}

// Attempt records the refine kind chosen in its own decision or carried
// forward from an earlier refined attempt.
type Attempt struct {
	Number   int       `yaml:"number"`
	State    State     `yaml:"state"`
	Refine   Refine    `yaml:"refine,omitempty"`
	Pre      string    `yaml:"pre"`
	Post     string    `yaml:"post,omitempty"`
	Findings []Finding `yaml:"findings,omitempty"`
	Started  time.Time `yaml:"started"`
	Decided  time.Time `yaml:"decided,omitempty"`
	Reason   string    `yaml:"reason,omitempty"`

	ignored string
	dirs    string
	stale   bool
}

// Gate stores Change and Step for human readers, but loads them from the path.
// Anyone could edit the file in .sdd/, and these names determine where writes go.
type Gate struct {
	Change   string    `yaml:"change"`
	Step     string    `yaml:"step"`
	Heading  string    `yaml:"heading"`
	Attempts []Attempt `yaml:"attempts"`
}

func (g Gate) Current() (Attempt, bool) {
	last := len(g.Attempts) - 1
	if last < 0 {
		return Attempt{}, false
	}
	return g.Attempts[last], true
}

func (g *Gate) setCurrent(a Attempt) {
	last := len(g.Attempts) - 1
	g.Attempts[last] = a
}

type Comment struct {
	Attempt int    `yaml:"attempt"`
	From    int    `yaml:"from,omitempty"`
	File    string `yaml:"file"`
	Line    int    `yaml:"line"`
	Text    string `yaml:"text"`
}

func (c Comment) String() string {
	at := Place(c.File, c.Line)
	return at + placeEnd + c.Text
}

func Place(file string, line int) string {
	number := strconv.Itoa(line)
	return file + PlaceSep + number
}

func ShortHash(hash string) string {
	if len(hash) > shortHash {
		return hash[:shortHash]
	}
	return hash
}

type View struct {
	Gate     Gate
	Attempt  Attempt
	Worktree string
	Files    []vcs.FileChange
	Comments []Comment
	Checks   CheckOutcomes
}

type CheckOutcomes struct {
	Fast checks.State
	Full checks.State
}

type PreflightError struct{ msg string }

func (e PreflightError) Error() string { return e.msg }

var (
	ErrBusy          = PreflightError{"change занят другой командой sdd"}
	ErrBrokenTasks   = PreflightError{"форма tasks.md не даёт вывести разделы: см. sdd lint"}
	ErrSectionClosed = PreflightError{"в разделе шага нет открытых задач"}
	ErrStepRunning   = PreflightError{"у change'а уже идёт шаг"}
	ErrNotStarted    = PreflightError{"шаг не запущен: сначала sdd step start"}
	ErrNotRunning    = PreflightError{
		"шаг не идёт: отменить можно попытку в running, а гейт pending — только если его worktree пропал",
	}
	ErrEmptyDiff       = PreflightError{"шаг ничего не изменил"}
	ErrOnlyMarks       = PreflightError{"шаг только отметил задачи, работа не изменилась"}
	ErrNotPending      = PreflightError{"гейт шага не ждёт решения"}
	ErrStateLink       = PreflightError{"каталог состояния sdd — символическая ссылка или не каталог"}
	ErrStateTracked    = PreflightError{"каталог .sdd отслеживается git: состояние шагов нельзя брать из коммита"}
	ErrUnsupported     = PreflightError{"шаги и гейты на этой ОС не поддерживаются"}
	ErrReportLink      = PreflightError{"report.md в worktree — ссылка или не обычный файл"}
	ErrTasksMissing    = PreflightError{"шаг удалил tasks.md change'а: верните файл или отмените шаг"}
	ErrForeignWorktree = PreflightError{
		"каталог лежит в .sdd/wt, но основной репозиторий не знает такого worktree",
	}
	ErrHeadMoved     = PreflightError{"ветка worktree сдвинута после step start (коммит или смена ветки в HEAD)"}
	ErrTasksLink     = PreflightError{"tasks.md change'а в worktree — ссылка или не обычный файл"}
	ErrTasksNotInPre = PreflightError{
		"tasks.md change'а нет в pre-снапшоте: шаг начат из другого корня проекта",
	}
	ErrUnlinkedDir = PreflightError{
		"каталог worktree на месте, но git его не знает: выполните git worktree repair с этим путём",
	}
	ErrStaleFinish = PreflightError{
		"post-снапшот новее состояния гейта: прошлый step finish прервался, повторите его",
	}
	ErrAcceptUnfinished = PreflightError{
		"accept уже дописал report.md, но решение не сохранено: повторите sdd gate accept",
	}
)

type PendingError struct {
	Change string
	Step   string
}

func (e PendingError) Error() string {
	return "у change'а " + e.Change + " нерешённый гейт шага " + e.Step
}

type NotFoundError struct {
	Step  string
	Steps []string
}

func (e NotFoundError) Error() string {
	msg := "шага " + e.Step + " нет"
	if len(e.Steps) > 0 {
		msg += "; есть: " + strings.Join(e.Steps, listSep)
	}
	return msg
}

type NoAttemptsError struct{ Step string }

func (e NoAttemptsError) Error() string {
	return "у шага " + e.Step + " ещё нет попыток"
}

type UsageError struct{ msg string }

func (e UsageError) Error() string { return e.msg }

var (
	ErrBadRefine   = UsageError{"вид правки — doc, code или both"}
	ErrBadDecision = UsageError{"решение — accepted, rolled-back или refined; вид правки — только у refined"}
	ErrBadPath     = UsageError{"путь комментария — относительный путь внутри worktree без управляющих символов"}
	ErrNoFile      = UsageError{"файла нет в снапшоте шага"}
	ErrLineRange   = UsageError{"строка за пределами файла"}
)

func ParseRefine(s string) (Refine, error) {
	for _, kind := range refineKinds {
		if string(kind) == s {
			return kind, nil
		}
	}
	return "", ErrBadRefine
}

// Workspace uses the repository's main worktree. Its .sdd/ holds state even
// when a command runs from a change's worktree. If openspec/ is in a subdirectory,
// prefix is the project path relative to the repository root (for example, proj/).
type Workspace struct {
	repo   vcs.Repo
	state  string
	prefix string
	now    func() time.Time
	chain  *chainScope
}

func Open(ctx context.Context, dir string) (Workspace, error) {
	loc, err := locate(ctx, dir)
	if err != nil {
		return Workspace{}, err
	}
	main := loc.repo.Dir()
	w := Workspace{
		repo:   loc.repo,
		state:  filepath.Join(main, StateDir),
		prefix: loc.prefix,
		now:    func() time.Time { return time.Now().UTC().Truncate(time.Second) },
	}
	if err := w.checkState(ctx); err != nil {
		return Workspace{}, err
	}
	return w, nil
}

type location struct {
	repo   vcs.Repo
	prefix string
}

func locate(ctx context.Context, dir string) (location, error) {
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return location{}, fmt.Errorf(openErr, dir, err)
	}
	owned, inside := insideWorktree(resolved)
	if !inside {
		return locateMain(ctx, resolved)
	}
	info, err := os.Lstat(filepath.Join(owned.main, gitDirName))
	if err != nil || !info.IsDir() {
		return location{}, ErrForeignWorktree
	}
	repo, err := vcs.Open(ctx, owned.main)
	if err != nil {
		return location{}, fmt.Errorf(openErr, dir, err)
	}
	_, err = repo.Worktree(ctx, owned.worktree)
	if errors.Is(err, vcs.ErrUnlinkedWorktree) {
		return location{}, ErrForeignWorktree
	}
	if err != nil {
		return location{}, fmt.Errorf(openErr, dir, err)
	}
	loc := location{repo: repo, prefix: owned.prefix}
	return loc, nil
}

func locateMain(ctx context.Context, dir string) (location, error) {
	repo, err := vcs.Open(ctx, dir)
	if err != nil {
		return location{}, fmt.Errorf(openErr, dir, err)
	}
	prefix, err := repo.Prefix(ctx)
	if err != nil {
		return location{}, fmt.Errorf(openErr, dir, err)
	}
	main, err := repo.MainTree(ctx)
	if err != nil {
		return location{}, fmt.Errorf(openErr, dir, err)
	}
	loc := location{repo: repo.At(main), prefix: prefix}
	return loc, nil
}

type ownedPath struct {
	main     string
	worktree string
	prefix   string
}

func insideWorktree(dir string) (ownedPath, bool) {
	var (
		owned ownedPath
		found bool
	)
	for d := dir; ; {
		wtDir := filepath.Dir(d)
		state := filepath.Dir(wtDir)
		if filepath.Base(wtDir) == worktreeDir && filepath.Base(state) == StateDir {
			owned.main = filepath.Dir(state)
			owned.worktree = d
			found = true
		}
		if wtDir == d {
			break
		}
		d = wtDir
	}
	if !found {
		return ownedPath{}, false
	}
	rel, err := filepath.Rel(owned.worktree, dir)
	if err == nil && rel != currentDir {
		owned.prefix = filepath.ToSlash(rel) + slash
	}
	return owned, true
}

func (w Workspace) Root() string { return w.repo.Dir() }

// .sdd/ must be a real, untracked directory in the main worktree. A symlink
// could put state, locks, and worktrees outside the repository, and a commit
// could supply someone else's gate state.
func (w Workspace) checkState(ctx context.Context) error {
	info, err := os.Lstat(w.state)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf(stateDirErr, w.state, err)
	}
	if !info.IsDir() {
		return fmt.Errorf(stateLinkErr, ErrStateLink, w.state)
	}
	tracked, err := w.repo.Tracked(ctx, StateDir)
	if err != nil {
		return fmt.Errorf(stateDirErr, w.state, err)
	}
	if tracked {
		return ErrStateTracked
	}
	return nil
}

func (w Workspace) worktreePath(name string) string {
	if w.chain != nil {
		return filepath.Join(w.chain.commonState, worktreeDir, ".chain-"+w.chain.key)
	}
	return filepath.Join(w.state, worktreeDir, name)
}

func (w Workspace) tasksPath(name string) string {
	artifact := project.ArtifactPath(name, change.TasksFile)
	return path.Join(w.prefix, artifact)
}

func (w Workspace) reportPath(name string) string {
	artifact := project.ArtifactPath(name, change.ReportFile)
	return path.Join(w.prefix, artifact)
}

func changeDir(name string) string {
	return filepath.Join(gatesDir, name)
}

func stepDir(name, step string) string {
	return filepath.Join(gatesDir, name, step)
}

func (w Workspace) snapshotRef(name, step string, attempt int, kind string) string {
	number := strconv.Itoa(attempt)
	parts := strings.Join([]string{name, step, number, kind}, slash)
	return w.snapshotPrefix() + parts
}

func snapshotMessage(name, step string, attempt int, kind string) string {
	return fmt.Sprintf("sdd %s %s #%d %s", name, step, attempt, kind)
}

// A person or agent may have edited the gate file. Values passed to Git,
// used in paths, or printed to the terminal must come from an allowlist
// or be validated hashes or paths.
func checkGate(g Gate) error {
	for _, a := range g.Attempts {
		problem := attemptProblem(a)
		if problem != "" {
			return fmt.Errorf(attemptErr, a.Number, problem)
		}
	}
	return nil
}

func attemptProblem(a Attempt) string {
	switch {
	case !slices.Contains(states, a.State):
		return "неизвестное состояние"
	case a.Refine != "" && !slices.Contains(refineKinds, a.Refine):
		return "неизвестный вид правки"
	case !vcs.ValidHash(a.Pre):
		return "pre — не хеш"
	case a.Post != "" && !vcs.ValidHash(a.Post):
		return "post — не хеш"
	case slices.ContainsFunc(a.Findings, func(f Finding) bool { return !slices.Contains(rules, f.Rule) }):
		return "неизвестная находка"
	default:
		return ""
	}
}

// Require real directories for the change's state and worktree. A symlink
// could redirect the lock, gates, or worktree outside the repository.
func (w Workspace) checkLinks(name string) error {
	gates := changeDir(name)
	wtDir := filepath.Join(worktreeDir, name)
	return w.checkDirs(gatesDir, gates, worktreeDir, wtDir)
}

func (w Workspace) checkDirs(rels ...string) error {
	for _, rel := range rels {
		full := filepath.Join(w.state, rel)
		info, err := os.Lstat(full)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf(stateDirErr, full, err)
		}
		if !info.IsDir() {
			return fmt.Errorf(stateLinkErr, ErrStateLink, full)
		}
	}
	return nil
}

func (w Workspace) worktreeRepo(ctx context.Context, name string) (vcs.Repo, error) {
	repo, err := w.repo.Worktree(ctx, w.worktreePath(name))
	if err != nil {
		return vcs.Repo{}, fmt.Errorf(worktreeErr, name, err)
	}
	return repo, nil
}

func (w Workspace) checkHead(ctx context.Context, repo vcs.Repo, name string, a Attempt) error {
	branch := vcs.BranchRef(name)
	if w.chain != nil {
		branch = vcs.ChainBranch(w.chain.key)
	}
	moved, err := repo.HeadMoved(ctx, a.Pre, branch)
	if err != nil {
		return fmt.Errorf("сверить HEAD worktree с pre: %w", err)
	}
	if moved {
		if w.chain != nil {
			return vcs.ErrHeadMovedByChain
		}
		return fmt.Errorf("%w; верните ветку, не трогая файлы: git switch %s, затем git reset --soft %s^",
			ErrHeadMoved, vcs.Branch(name), a.Pre)
	}
	return nil
}

func checkComments(list []Comment) error {
	for _, c := range list {
		if c.Attempt < 1 || c.Line < 1 || !validFile(c.File) {
			return errors.New("комментарий с неверным местом")
		}
	}
	return nil
}
