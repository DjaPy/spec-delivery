package chains

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"time"

	"github.com/djapy/spec-delivery/internal/agents"
	"github.com/djapy/spec-delivery/internal/gate"
	"github.com/djapy/spec-delivery/internal/model"
	"github.com/djapy/spec-delivery/internal/vcs"
)

const (
	schema = 1
	kind   = "chain"

	Running     = "running"
	Blocked     = "blocked"
	Interrupted = "interrupted"
	Pending     = "pending"
	Complete    = "complete"

	PhaseClaim   = "claim"
	PhaseLink    = "link"
	PhasePublish = "publish"
	PhaseStopped = "stopped"
	PhaseEnd     = "done"

	CodePending     = 16
	CodeInterrupted = 19
	CodeClaimLost   = 20
	CodeBlocked     = 21

	eventReady    = "ready"
	eventAccepted = "accepted"
	eventRollback = "rolled-back"
	eventBlocked  = "blocked"
)

type LinkResult struct {
	ReadyAt   time.Time `json:"-"                  yaml:"readyAt,omitempty"`
	ReadyTree string    `json:"-"                  yaml:"readyTree,omitempty"`
	Link      ` yaml:",inline"`
	Attempt   int    `json:"attempt"            yaml:"attempt"`
	Start     string `json:"start,omitempty"    yaml:"start,omitempty"`
	Commit    string `json:"commit,omitempty"   yaml:"commit,omitempty"`
	Decision  string `json:"decision,omitempty" yaml:"decision,omitempty"`
}

type Record struct {
	Step         *stepIntent   `json:"-"                yaml:"stepIntent,omitempty"`
	Report       *reportIntent `json:"-"                yaml:"reportIntent,omitempty"`
	BlockRule    string        `json:"-"                yaml:"blockRule,omitempty"`
	Kind         string        `json:"kind"             yaml:"kind"`
	Schema       int           `json:"-"                yaml:"schema"`
	ID           string        `json:"id"               yaml:"id"`
	Address      Address       `json:"address"          yaml:"address"`
	BaseRef      string        `json:"-"                yaml:"baseRef"`
	Base         string        `json:"base"             yaml:"base"`
	Prefix       string        `json:"-"                yaml:"prefix,omitempty"`
	Coordination string        `json:"coordination"     yaml:"coordination"`
	Agent        agents.ID     `json:"agent"            yaml:"agent"`
	Model        string        `json:"model,omitempty"  yaml:"model,omitempty"`
	Timeout      time.Duration `json:"-"                yaml:"timeout"`
	Phase        string        `json:"phase"            yaml:"phase"`
	State        string        `json:"state"            yaml:"state"`
	Started      time.Time     `json:"started"          yaml:"started"`
	Cursor       int           `json:"-"                yaml:"cursor"`
	Links        []LinkResult  `json:"links"            yaml:"links"`
	Head         string        `json:"head,omitempty"   yaml:"head,omitempty"`
	Tree         string        `json:"-"                yaml:"tree,omitempty"`
	ClaimFrom    string        `json:"-"                yaml:"claimFrom,omitempty"`
	ClaimTo      string        `json:"-"                yaml:"claimTo,omitempty"`
	Transition   *transition   `json:"-"                yaml:"transition,omitempty"`
	Reason       string        `json:"reason,omitempty" yaml:"reason,omitempty"`
	Code         int           `json:"code"             yaml:"code"`
}

type stepIntent struct {
	Step      string `yaml:"step"`
	Number    int    `yaml:"number"`
	Post      string `yaml:"post,omitempty"`
	Accept    bool   `yaml:"accept,omitempty"`
	Repeating bool   `yaml:"repeating,omitempty"`
}

type reportIntent struct {
	Commit string `yaml:"commit"`
	Tree   string `yaml:"tree"`
}

type transition struct {
	Event     string `yaml:"event"`
	Index     int    `yaml:"index"`
	Result    string `yaml:"result,omitempty"`
	To        string `yaml:"to"`
	Tree      string `yaml:"tree"`
	Restore   string `yaml:"restore,omitempty"`
	Snapshot  string `yaml:"snapshot,omitempty"`
	Restoring bool   `yaml:"restoring,omitempty"`
}

type Settings struct {
	Agent   agents.ID
	Model   string
	Timeout time.Duration
}

type Exit struct {
	Code   int
	Reason string
	Err    error
}

func (e Exit) Error() string {
	if e.Err == nil {
		return e.Reason
	}
	return e.Reason + ": " + e.Err.Error()
}

func (e Exit) Unwrap() error { return e.Err }

func newRecord(prepared Prepared, settings Settings) Record {
	links := make([]LinkResult, 0, len(prepared.Plan.Links))
	for _, link := range prepared.Plan.Links {
		links = append(links, LinkResult{Link: link, Attempt: 1})
	}
	return Record{
		Kind:         kind,
		Schema:       schema,
		ID:           strings.ToLower(rand.Text()),
		Address:      prepared.Plan.Address,
		BaseRef:      prepared.Plan.Base,
		Base:         prepared.Base,
		Prefix:       chainPrefix(prepared.scope),
		Coordination: prepared.Plan.Coordination,
		Agent:        settings.Agent,
		Model:        settings.Model,
		Timeout:      settings.Timeout,
		Phase:        PhaseClaim,
		State:        Running,
		Started:      time.Now().UTC(),
		Links:        links,
	}
}

func chainPrefix(scope gate.ProjectScope) string {
	if scope.ProjectPath == "." {
		return ""
	}
	return scope.ProjectPath + "/"
}

func Read(ws gate.Workspace, id string) (Record, error) {
	var record Record
	if err := ws.ReadChainExecution(id, &record); err != nil {
		return Record{}, fmt.Errorf("прочитать запись цепочки %q: %w", id, err)
	}
	if record.Prefix != chainPrefix(ws.Scope()) {
		return Record{}, gate.ErrNotChainExecution
	}
	if err := record.validate(id); err != nil {
		return Record{}, fmt.Errorf("испорченная запись цепочки %q: %w", id, err)
	}
	return record, nil
}

func (r Record) plan() Plan {
	links := make([]Link, 0, len(r.Links))
	for _, link := range r.Links {
		links = append(links, link.Link)
	}
	return Plan{Address: r.Address, Base: r.BaseRef, Coordination: r.Coordination, Links: links}
}

func (r Record) validate(id string) error {
	address, err := ParseAddress(r.Address.String())
	if err != nil || address != r.Address || r.ID != id || r.Kind != kind || r.Schema != schema {
		return errors.New("неверный адрес, идентификатор или схема")
	}
	if err := r.validateInputs(); err != nil {
		return err
	}
	if err := r.validateLinks(); err != nil {
		return err
	}
	if p := r.Transition; p != nil && (r.Head == "" || !p.valid(len(r.Links))) {
		return errors.New("неверный сохранённый переход")
	}
	return r.validateIntent()
}

func (r Record) validateInputs() error {
	if !vcs.ValidHash(r.Base) || r.BaseRef == "" || r.Timeout <= 0 || !slices.Contains(agents.IDs, r.Agent) ||
		(r.Prefix != "" && !fs.ValidPath(strings.TrimSuffix(r.Prefix, "/"))) {
		return errors.New("неверное основание, путь проекта или параметры исполнителя")
	}
	if (r.Coordination != Local && r.Coordination != Origin) || len(r.Links) == 0 ||
		r.Cursor < 0 || r.Cursor > len(r.Links) {
		return errors.New("неверное закрепление или текущее звено")
	}
	if !optionalHashes(r.Head, r.Tree, r.ClaimFrom, r.ClaimTo) || (r.Head == "") != (r.Tree == "") {
		return errors.New("неверные ссылки Git")
	}
	return r.validatePhase()
}

func (r Record) validatePhase() error {
	if !slices.Contains([]string{Running, Blocked, Interrupted, Pending, Complete}, r.State) ||
		!slices.Contains([]string{PhaseClaim, PhaseLink, PhasePublish, PhaseStopped, PhaseEnd}, r.Phase) {
		return errors.New("неверное состояние или стадия исполнения")
	}
	return nil
}

func (r Record) validateLinks() error {
	seen := make(map[string]bool, len(r.Links))
	for _, link := range r.Links {
		if !validLinkResult(link) || seen[link.Change] {
			return errors.New("неверное звено или результат")
		}
		seen[link.Change] = true
	}
	return nil
}

func (r Record) validateIntent() error {
	if r.Cursor == len(r.Links) && (r.Step != nil || r.Report != nil) {
		return errors.New("после завершения осталась незакрытая операция звена")
	}
	if s := r.Step; s != nil && (!model.ValidStep(s.Step) || s.Number < 1 || !optionalHashes(s.Post)) {
		return errors.New("неверная запись попытки шага")
	}
	if p := r.Report; p != nil && (!vcs.ValidHash(p.Commit) || !vcs.ValidHash(p.Tree)) {
		return errors.New("неверная запись отчёта звена")
	}
	return nil
}

func validLinkResult(link LinkResult) bool {
	return validLinkName(link.Change) && link.Attempt > 0 &&
		optionalHashes(link.Start, link.Commit, link.ReadyTree) &&
		(link.Decision == "" || link.Decision == eventAccepted)
}

func (p transition) valid(count int) bool {
	return p.Index >= 0 && p.Index < count && vcs.ValidHash(p.To) && vcs.ValidHash(p.Tree) &&
		optionalHashes(p.Result, p.Restore, p.Snapshot) && (!p.Restoring || p.Restore != "") &&
		slices.Contains([]string{eventReady, eventAccepted, eventRollback, eventBlocked}, p.Event)
}

func optionalHashes(hashes ...string) bool {
	for _, hash := range hashes {
		if hash != "" && !vcs.ValidHash(hash) {
			return false
		}
	}
	return true
}
