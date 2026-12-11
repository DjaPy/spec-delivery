package gate

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/djapy/spec-delivery/internal/checks"
	"github.com/djapy/spec-delivery/internal/model"
	"github.com/djapy/spec-delivery/internal/vcs"
)

const ExecutionSchema = 1

type Phase string
type RunState string

const (
	PhaseStart  Phase = "start"
	PhaseAgent  Phase = "agent"
	PhaseFast   Phase = "fast"
	PhaseFix    Phase = "fix"
	PhaseFinish Phase = "finish"
	PhaseFull   Phase = "full"
	PhaseDone   Phase = "done"

	RunRunning     RunState = "running"
	RunPending     RunState = "pending"
	RunComplete    RunState = "complete"
	RunFailed      RunState = "failed"
	RunInterrupted RunState = "interrupted"
)

type CheckRef struct {
	State checks.State `yaml:"state" json:"state"`
	Tree  string       `yaml:"tree"  json:"tree"`
}

type RunRecord struct {
	Schema   int       `yaml:"schema"`
	ID       string    `yaml:"id"`
	Change   string    `yaml:"change"`
	Step     string    `yaml:"step,omitempty"`
	Attempt  int       `yaml:"attempt,omitempty"`
	Agent    string    `yaml:"agent"`
	Model    string    `yaml:"model,omitempty"`
	Phase    Phase     `yaml:"phase"`
	State    RunState  `yaml:"state"`
	Started  time.Time `yaml:"started"`
	Finished time.Time `yaml:"finished,omitempty"`
	Pre      string    `yaml:"pre,omitempty"`
	Post     string    `yaml:"post,omitempty"`
	Fixes    int       `yaml:"fixes"`
	Tail     string    `yaml:"tail,omitempty"`
	Pending  bool      `yaml:"gatePending"`
	Fast     *CheckRef `yaml:"fast,omitempty"`
	Full     *CheckRef `yaml:"full,omitempty"`
	Reason   string    `yaml:"reason,omitempty"`
	Review   bool      `yaml:"review,omitempty"`
}

var (
	executionID = regexp.MustCompile(`^[a-z2-7]{26}$`)
	runPhases   = []Phase{PhaseStart, PhaseAgent, PhaseFast, PhaseFix, PhaseFinish, PhaseFull, PhaseDone}
	runStates   = []RunState{RunRunning, RunPending, RunComplete, RunFailed, RunInterrupted}
)

type ExecutionNotFound struct{ ID string }

func (e ExecutionNotFound) Error() string {
	return "запись выполнения " + e.ID + " не найдена"
}

func NewRunRecord(change, step, agent, agentModel string) RunRecord {
	return RunRecord{
		Schema: ExecutionSchema, ID: strings.ToLower(rand.Text()), Change: change,
		Step: step, Agent: agent, Model: agentModel, Phase: PhaseStart, State: RunRunning, Started: time.Now().UTC(),
	}
}

func (w Workspace) SaveExecution(run RunRecord) error {
	if err := validateExecution(run); err != nil {
		return fmt.Errorf("неверная запись выполнения: %w", err)
	}
	if err := w.checkDirs(runsDir); err != nil {
		return err
	}
	file := executionFile(run.ID)
	return w.writeYAML(file, run)
}

func (w Workspace) ReadExecution(id string) (RunRecord, error) {
	if !executionID.MatchString(id) {
		return RunRecord{}, ExecutionNotFound{ID: id}
	}
	if err := w.checkDirs(runsDir); err != nil {
		return RunRecord{}, err
	}
	file := executionFile(id)
	var run RunRecord
	err := w.readStateYAML(file, &run)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return RunRecord{}, ExecutionNotFound{ID: id}
	case err != nil:
		return RunRecord{}, err
	case run.ID != id:
		return RunRecord{}, w.corruptRun(file, "идентификатор записи не совпадает с именем файла")
	}
	if err = validateExecution(run); err != nil {
		return RunRecord{}, w.corruptRun(file, err.Error())
	}
	return run, nil
}

func executionFile(id string) string {
	file := filepath.Join(runsDir, id+yamlExt)
	return file
}

func (w Workspace) attemptFast(change, step string, attempt Attempt) (*CheckRef, error) {
	record, err := w.latestExecution(func(r RunRecord) bool {
		return r.Fast != nil && r.matchesAttempt(change, step, attempt)
	})
	return record.Fast, err
}

func (w Workspace) latestExecution(include func(RunRecord) bool) (RunRecord, error) {
	if err := w.checkDirs(runsDir); err != nil {
		return RunRecord{}, err
	}
	root, err := w.openState()
	if err != nil || root == nil {
		return RunRecord{}, err
	}
	defer root.Close()
	files, err := fs.ReadDir(root.FS(), runsDir)
	if errors.Is(err, fs.ErrNotExist) {
		return RunRecord{}, nil
	}
	if err != nil {
		return RunRecord{}, fmt.Errorf("прочитать записи выполнения: %w", err)
	}
	var newest RunRecord
	for _, file := range files {
		id, ok := strings.CutSuffix(file.Name(), yamlExt)
		if !ok || file.IsDir() || !executionID.MatchString(id) {
			continue
		}
		record, readErr := w.ReadExecution(id)
		if readErr == nil && include(record) && record.Finished.After(newest.Finished) {
			newest = record
		}
	}
	return newest, nil
}

// RunHeader — краткая сводка сохранённого прогона: вид, этап и исход. Нужна
// наблюдателю и run/list, которым не требуется полная запись.
type RunHeader struct {
	ID    string
	Kind  string // "step" | "chain"
	Phase string
	State string
}

// ListRuns перечисляет сохранённые прогоны шагов и цепочек, отсортированные по id.
func (w Workspace) ListRuns() ([]RunHeader, error) {
	if err := w.checkDirs(runsDir); err != nil {
		return nil, err
	}
	root, err := w.openState()
	if err != nil || root == nil {
		return nil, err
	}
	defer root.Close()
	files, err := fs.ReadDir(root.FS(), runsDir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("прочитать записи выполнения: %w", err)
	}
	headers := make([]RunHeader, 0, len(files))
	for _, file := range files {
		id, ok := strings.CutSuffix(file.Name(), yamlExt)
		if !ok || file.IsDir() || !executionID.MatchString(id) {
			continue
		}
		header, readErr := w.readRunHeader(id)
		if readErr != nil {
			return nil, readErr
		}
		headers = append(headers, header)
	}
	slices.SortFunc(headers, func(a, b RunHeader) int { return strings.Compare(a.ID, b.ID) })
	return headers, nil
}

func (w Workspace) readRunHeader(id string) (RunHeader, error) {
	file := executionFile(id)
	var node yaml.Node
	if err := w.readStateYAML(file, &node); err != nil {
		return RunHeader{}, err
	}
	var head struct {
		Schema int    `yaml:"schema"`
		Kind   string `yaml:"kind"`
		Phase  string `yaml:"phase"`
		State  string `yaml:"state"`
	}
	if err := node.Decode(&head); err != nil {
		return RunHeader{}, w.corrupt(file, err)
	}
	kind := "step"
	if head.Kind == "chain" {
		kind = "chain"
	}
	return RunHeader{ID: id, Kind: kind, Phase: head.Phase, State: head.State}, nil
}

func (r RunRecord) matchesAttempt(change, step string, attempt Attempt) bool {
	return r.Change == change && r.Step == step && r.Attempt == attempt.Number && r.Post == attempt.Post
}

func validateExecution(run RunRecord) error {
	switch {
	case run.Schema != ExecutionSchema || !executionID.MatchString(run.ID):
		return errors.New("неизвестная версия или неверный идентификатор")
	case run.Change == "" || strings.ContainsAny(run.Change, "/\\") || run.Agent == "":
		return errors.New("неверное имя изменения или исполнителя")
	case run.Step != "" && !model.ValidStep(run.Step):
		return errors.New("неверный идентификатор шага")
	case !slices.Contains(runPhases, run.Phase) || !slices.Contains(runStates, run.State):
		return errors.New("неизвестный этап или исход")
	case run.Fixes < 0 || run.Fixes > 1 || run.Attempt < 0 || len(run.Tail) > 8<<10:
		return errors.New("неверные сведения о выполнении")
	}
	return validateRunProgress(run)
}

func validateRunProgress(run RunRecord) error {
	switch {
	case run.Started.IsZero() || (!run.Finished.IsZero() && run.Finished.Before(run.Started)):
		return errors.New("неверное время выполнения")
	case (run.State == RunRunning) != run.Finished.IsZero():
		return errors.New("время окончания не соответствует исходу")
	}
	return validateRunReferences(run)
}

// Ссылки нужны и для чтения старых записей, и для сохранения очередного этапа.
func validateRunReferences(run RunRecord) error {
	switch {
	case run.Pre != "" && !vcs.ValidHash(run.Pre), run.Post != "" && !vcs.ValidHash(run.Post):
		return errors.New("неверная ссылка на снимок")
	case run.Pending && (run.Attempt == 0 || run.Post == ""), run.State == RunPending && !run.Pending:
		return errors.New("приёмка не связана с итоговым снимком")
	}
	for _, ref := range []*CheckRef{run.Fast, run.Full} {
		if ref != nil && (!vcs.ValidHash(ref.Tree) || !slices.Contains(recordedStates, ref.State)) {
			return errors.New("неверная ссылка на проверки")
		}
	}
	return nil
}

// ExecutionRuntime создаёт каталог материалов рядом с записью запуска.
func (w Workspace) ExecutionRuntime(id string, assignment []byte) (string, error) {
	if !executionID.MatchString(id) {
		return "", errors.New("неверный идентификатор выполнения")
	}
	if err := w.checkDirs(runsDir); err != nil {
		return "", err
	}
	dir := filepath.Join(runsDir, id)
	root, err := os.OpenRoot(w.state)
	if err != nil {
		return "", fmt.Errorf("открыть каталог состояния: %w", err)
	}
	defer root.Close()
	if err = root.Mkdir(dir, 0o700); err != nil {
		return "", fmt.Errorf("создать служебный каталог выполнения: %w", err)
	}
	file := filepath.Join(dir, "context.json")
	if writeErr := writeAtomic(root, file, assignment); writeErr != nil {
		return "", writeErr
	}
	name := filepath.Join(w.state, file)
	return name, nil
}
