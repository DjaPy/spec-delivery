package chains

import (
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"strings"
	"unicode"

	"github.com/djapy/spec-delivery/internal/feature"
	"github.com/djapy/spec-delivery/internal/mdscan"
)

const (
	Local  = "local"
	Origin = "origin"
	Free   = "free"
	Active = "active"
	Done   = "done"

	linksHeading = "Links"
	logHeading   = "Log"
	listPrefix   = "- "
	linkSep      = " - "
)

var executionID = regexp.MustCompile(`^[a-z2-7]{26}$`)

type Address struct {
	Feature string `json:"feature" yaml:"feature"`
	Name    string `json:"name"    yaml:"name"`
}

func ParseAddress(text string) (Address, error) {
	featureName, name, split := strings.Cut(text, "/")
	if !split || !fs.ValidPath(text) || strings.ContainsAny(name, "/\\") ||
		strings.ContainsRune(featureName, '\\') || strings.HasPrefix(name, ".") ||
		strings.HasPrefix(featureName, ".") || strings.ContainsFunc(text, unicode.IsControl) {
		return Address{}, fmt.Errorf("неверный адрес %q, ожидается <задача>/<цепочка>", text)
	}
	return Address{Feature: featureName, Name: name}, nil
}

func (a Address) String() string {
	return a.Feature + "/" + a.Name
}

func (a Address) Path() string {
	return path.Join("features", a.Feature, "chains", a.Name+".md")
}

type Claim struct {
	State string
	ID    string
}

type Link struct {
	Change  string `json:"change"  yaml:"change"`
	Handoff string `json:"handoff" yaml:"handoff"`
	Line    int    `json:"line"    yaml:"line"`
}

type Plan struct {
	Address      Address
	Base         string
	Coordination string
	Claim        Claim
	Block        string
	Links        []Link
	Log          []string
}

type PlanError struct {
	Path   string
	Line   int
	Reason string
}

func (e PlanError) Error() string {
	if e.Line == 0 {
		return e.Path + ": " + e.Reason
	}
	msg := fmt.Sprintf("%s:%d: %s", e.Path, e.Line, e.Reason)
	return msg
}

type planParser struct {
	plan    Plan
	section string
	fields  map[string]int
	links   map[string]int
	err     error
}

func ParsePlan(addr Address, data []byte) (Plan, error) {
	p := planParser{
		plan:   Plan{Address: addr, Coordination: Local},
		fields: make(map[string]int),
		links:  make(map[string]int),
	}
	unclosed := mdscan.Walk(data, p.line)
	if p.err != nil {
		return Plan{}, p.err
	}
	switch {
	case unclosed.Fence != 0:
		return Plan{}, p.problem(unclosed.Fence, "блок кода не закрыт")
	case unclosed.Comment != 0:
		return Plan{}, p.problem(unclosed.Comment, "комментарий не закрыт")
	}
	for _, required := range []string{"Base", "Claim", "Block", linksHeading, logHeading} {
		if p.fields[required] == 0 {
			return Plan{}, p.problem(0, "нет поля или раздела "+required)
		}
	}
	if len(p.plan.Links) == 0 {
		return Plan{}, p.problem(p.fields[linksHeading], "в цепочке нет звеньев")
	}
	return p.plan, nil
}

func (p *planParser) line(line mdscan.Line) {
	if p.err != nil || line.Comment || line.Fenced || line.HTML {
		return
	}
	if line.Heading != "" {
		p.section = line.Heading
		if p.section == linksHeading || p.section == logHeading {
			p.remember(p.section, line.Num)
		}
		return
	}
	text := strings.TrimSpace(line.Text)
	if text == "" {
		return
	}
	switch p.section {
	case "":
		p.field(text, line.Num)
	case linksHeading:
		p.link(text, line.Num)
	case logHeading:
		if entry, ok := strings.CutPrefix(text, listPrefix); ok {
			p.plan.Log = append(p.plan.Log, entry)
		}
	}
}

func (p *planParser) remember(field string, line int) bool {
	if first := p.fields[field]; first != 0 {
		p.err = p.problem(line, fmt.Sprintf("%s уже есть в строке %d", field, first))
		return false
	}
	p.fields[field] = line
	return true
}

func (p *planParser) field(text string, line int) {
	key, value, found := strings.Cut(text, ":")
	if !found {
		return
	}
	switch key {
	case "Base", "Coordination", "Claim", "Block":
	default:
		return
	}
	if !p.remember(key, line) {
		return
	}
	value = strings.TrimSpace(value)
	valid := true
	switch key {
	case "Base":
		valid = value != "" && !strings.HasPrefix(value, "-") && !strings.ContainsFunc(value, unicode.IsSpace)
		p.plan.Base = value
	case "Coordination":
		valid = value == Local || value == Origin
		p.plan.Coordination = value
	case "Claim":
		p.plan.Claim, valid = parseClaim(value)
	case "Block":
		valid = value != ""
		p.plan.Block = value
	}
	if !valid {
		p.err = p.problem(line, "неверное значение "+key)
	}
}

func parseClaim(value string) (Claim, bool) {
	fields := strings.Fields(value)
	switch {
	case len(fields) == 1 && fields[0] == Free:
		return Claim{State: Free}, true
	case len(fields) == 2 && (fields[0] == Active || fields[0] == Done) && executionID.MatchString(fields[1]):
		return Claim{State: fields[0], ID: fields[1]}, true
	default:
		return Claim{}, false
	}
}

func validLinkName(name string) bool {
	return feature.ValidChangeName(name)
}

func (p *planParser) link(text string, line int) {
	rest, list := strings.CutPrefix(text, listPrefix)
	name, handoff, split := strings.Cut(rest, linkSep)
	handoff = strings.TrimSpace(handoff)
	switch {
	case !list || !split || !validLinkName(name) || handoff == "":
		p.err = p.problem(line, "ожидалось «- <изменение> - <условие передачи результата>»")
	case p.links[name] != 0:
		p.err = p.problem(line, fmt.Sprintf("звено %q уже есть в строке %d", name, p.links[name]))
	default:
		p.links[name] = line
		p.plan.Links = append(p.plan.Links, Link{Change: name, Handoff: handoff, Line: line})
	}
}

func (p *planParser) problem(line int, reason string) PlanError {
	return PlanError{Path: p.plan.Address.Path(), Line: line, Reason: reason}
}
