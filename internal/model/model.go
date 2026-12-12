package model

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
)

type Kind string

const (
	KindImpl         Kind = "impl"
	KindReview       Kind = "review"
	KindFixes        Kind = "fixes"
	KindAcceptance   Kind = "acceptance"
	KindQuestions    Kind = "questions"
	KindManual       Kind = "manual"
	KindUnclassified Kind = "unclassified"
)

var (
	AgentKinds = []Kind{KindImpl, KindReview, KindFixes}
	HumanKinds = []Kind{KindAcceptance, KindQuestions, KindManual}
)

// LiteralHeadings uses lowercase keys for case-insensitive, whole-heading
// matches; prefixes, suffixes, and synonyms are not accepted.
var LiteralHeadings = map[string]Kind{
	"review":           KindReview,
	"acceptance fixes": KindFixes,
	"acceptance":       KindAcceptance,
	"open questions":   KindQuestions,
	"manual":           KindManual,
}

var ImplHeading = regexp.MustCompile(`^(\d+)\.[ \t]+(\S.*)$`)

const PreambleHeading = "(preamble)"

const (
	ModeAutonomous  = "autonomous"
	ModeInteractive = "interactive"

	ReasonModeMissing      = "mode-missing"
	ReasonModeUnrecognized = "mode-unrecognized"

	ReasonNoTasks          = "no-tasks"
	ReasonUnclosedFence    = "unclosed-fence"
	ReasonUnclosedComment  = "unclosed-comment"
	ReasonUnclassifiedOpen = "unclassified-open"
	ReasonNoImpl           = "no-impl"
	ReasonReviewMissing    = "review-missing"
	ReasonOpenWork         = "open-work"

	ReasonChecksMissing = "checks-missing"
	ReasonTreeUnknown   = "tree-unknown"
	ReasonChecksStale   = "checks-stale"
	ReasonChecksInvalid = "checks-invalid"
	ReasonChecksFailed  = "checks-failed"
)

// FullCheck represents the state of checks.full for the current tree in a
// readiness verdict. It covers run results, missing configuration, and an
// unknown tree.
type FullCheck string

const (
	FullMissing     FullCheck = "missing"
	FullTreeUnknown FullCheck = "tree-unknown"
	FullUnchecked   FullCheck = "unchecked"
	FullInvalid     FullCheck = "invalid"
	FullFailed      FullCheck = "failed"
	FullPassed      FullCheck = "passed"
)

type Readiness string

const (
	ReadyUnknown Readiness = "unknown"
	ReadyNo      Readiness = "no"
	ReadyYes     Readiness = "yes"
)

// MarshalJSON encodes readiness as true, false, or null so clients can read
// it as a three-state value rather than a string.
func (r Readiness) MarshalJSON() ([]byte, error) {
	switch r {
	case ReadyYes:
		return []byte("true"), nil
	case ReadyNo:
		return []byte("false"), nil
	default:
		return []byte("null"), nil
	}
}

type Section struct {
	Heading string `json:"heading"`
	Kind    Kind   `json:"kind"`
	Number  int    `json:"number,omitempty"`
	Total   int    `json:"total"`
	Done    int    `json:"done"`
	Open    int    `json:"open"`
	Line    int    `json:"line"`
}

type Counts struct {
	Total int `json:"total"`
	Done  int `json:"done"`
	Open  int `json:"open"`
}

type Mode struct {
	Value  string `json:"-"`
	Reason string `json:"reason,omitempty"`
}

func (m Mode) MarshalJSON() ([]byte, error) {
	value := "null"
	if m.Value != "" {
		value = strconv.Quote(m.Value)
	}
	if m.Reason == "" {
		return []byte(`{"value":` + value + `}`), nil
	}
	return []byte(`{"value":` + value + `,"reason":` + strconv.Quote(m.Reason) + `}`), nil
}

type Verdict struct {
	Ready    Readiness `json:"ready"`
	Reason   string    `json:"readyReason,omitempty"`
	Sections []string  `json:"readySections,omitempty"`
}

type Change struct {
	Name     string    `json:"name"`
	Sections []Section `json:"sections,omitempty"`
	Mode     Mode      `json:"mode"`
	Verdict  Verdict   `json:"verdict"`
}

func ClassifyHeading(heading string) (kind Kind, number int) {
	if m := ImplHeading.FindStringSubmatch(heading); m != nil {
		if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
			return KindImpl, n
		}
	}
	if k, ok := LiteralHeadings[strings.ToLower(heading)]; ok {
		return k, 0
	}
	return KindUnclassified, 0
}

func StepID(kind Kind, number int) string {
	switch kind {
	case KindImpl:
		id := strconv.Itoa(number)
		return id
	case KindReview, KindFixes:
		return string(kind)
	default:
		return ""
	}
}

// ValidStep checks a step ID, which is used in both paths and Git refs.
func ValidStep(step string) bool {
	if step == string(KindReview) || step == string(KindFixes) {
		return true
	}
	n, err := strconv.Atoi(step)
	if err != nil || n <= 0 {
		return false
	}
	canonical := strconv.Itoa(n)
	return canonical == step
}

func CountsFor(sections []Section, kinds ...Kind) Counts {
	var c Counts
	for _, s := range sections {
		if !slices.Contains(kinds, s.Kind) {
			continue
		}
		c.Total += s.Total
		c.Done += s.Done
		c.Open += s.Open
	}
	return c
}

// Ready checks for unrecognized sections with open tasks before checking for
// an impl section. Otherwise, a change with nonstandard headings would get
// no-impl instead of unclassified-open.
func Ready(sections []Section) Verdict {
	total := 0
	for _, s := range sections {
		total += s.Total
	}
	if total == 0 {
		return Verdict{Ready: ReadyUnknown, Reason: ReasonNoTasks}
	}
	if names := openSections(sections, KindUnclassified); len(names) > 0 {
		return Verdict{Ready: ReadyUnknown, Reason: ReasonUnclassifiedOpen, Sections: names}
	}
	if !hasKind(sections, KindImpl) {
		return Verdict{Ready: ReadyUnknown, Reason: ReasonNoImpl}
	}
	if !hasKind(sections, KindReview) {
		return Verdict{Ready: ReadyNo, Reason: ReasonReviewMissing}
	}
	if names := openSections(sections, AgentKinds...); len(names) > 0 {
		return Verdict{Ready: ReadyNo, Reason: ReasonOpenWork, Sections: names}
	}
	return Verdict{Ready: ReadyYes}
}

// WithChecks applies the check rules only to a ready verdict: checks do not
// determine readiness while work is still open. An unrecognized check outcome
// is treated as a missing run, not a passing one.
func WithChecks(v Verdict, full FullCheck) Verdict {
	if v.Ready != ReadyYes {
		return v
	}
	switch full {
	case FullPassed:
		return v
	case FullMissing:
		return Verdict{Ready: ReadyUnknown, Reason: ReasonChecksMissing}
	case FullTreeUnknown:
		return Verdict{Ready: ReadyUnknown, Reason: ReasonTreeUnknown}
	case FullInvalid:
		return Verdict{Ready: ReadyUnknown, Reason: ReasonChecksInvalid}
	case FullFailed:
		return Verdict{Ready: ReadyNo, Reason: ReasonChecksFailed}
	default:
		return Verdict{Ready: ReadyUnknown, Reason: ReasonChecksStale}
	}
}

func hasKind(sections []Section, kind Kind) bool {
	return slices.ContainsFunc(sections, func(s Section) bool { return s.Kind == kind })
}

func openSections(sections []Section, kinds ...Kind) []string {
	var names []string
	for _, s := range sections {
		if s.Open > 0 && slices.Contains(kinds, s.Kind) {
			names = append(names, s.Heading)
		}
	}
	return names
}
