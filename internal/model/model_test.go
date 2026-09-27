package model

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestVocabularyIsComplete(t *testing.T) {
	seen := map[Kind]int{}
	for _, kind := range LiteralHeadings {
		seen[kind]++
	}
	kind, number := ClassifyHeading("1. Setup")
	require.Equal(t, KindImpl, kind)
	require.Equal(t, 1, number)
	seen[KindImpl]++

	for _, kind := range append(append([]Kind{}, AgentKinds...), HumanKinds...) {
		assert.Equal(t, 1, seen[kind], "kind %q должен иметь ровно один заголовок", kind)
	}
	assert.Zero(t, seen[KindUnclassified])
}

func TestClassifyHeading(t *testing.T) {
	cases := []struct {
		heading string
		kind    Kind
		number  int
	}{
		{"2. Parser", KindImpl, 2},
		{"10. CLI", KindImpl, 10},
		{"Review", KindReview, 0},
		{"open questions", KindQuestions, 0},
		{"ACCEPTANCE FIXES", KindFixes, 0},
		{"Questions from review", KindUnclassified, 0},
		{"Review notes", KindUnclassified, 0},
		{"0. Zero", KindUnclassified, 0},
		{"2.Parser", KindUnclassified, 0},
	}
	for _, c := range cases {
		t.Run(c.heading, func(t *testing.T) {
			kind, number := ClassifyHeading(c.heading)
			assert.Equal(t, c.kind, kind)
			assert.Equal(t, c.number, number)
		})
	}
}

func TestReadinessMarshalsAsTriState(t *testing.T) {
	cases := map[Readiness]string{
		ReadyYes:     `true`,
		ReadyNo:      `false`,
		ReadyUnknown: `null`,
	}
	for readiness, want := range cases {
		got, err := json.Marshal(Verdict{Ready: readiness})
		require.NoError(t, err)
		assert.JSONEq(t, `{"ready":`+want+`}`, string(got))
	}
}

func TestReady(t *testing.T) {
	impl := func(open int) Section {
		return Section{Heading: "1. Impl", Kind: KindImpl, Total: 3, Done: 3 - open, Open: open}
	}
	review := func(open int) Section {
		return Section{Heading: "Review", Kind: KindReview, Total: 1, Done: 1 - open, Open: open}
	}

	cases := []struct {
		name     string
		sections []Section
		ready    Readiness
		reason   string
		blamed   []string
	}{
		{
			name: "вся работа агента закрыта",
			sections: []Section{
				impl(0),
				review(0),
				{Heading: "Open questions", Kind: KindQuestions, Total: 2, Open: 2},
			},
			ready: ReadyYes,
		},
		{
			name: "открытые разделы человека не мешают",
			sections: []Section{impl(0), review(0),
				{Heading: "Acceptance", Kind: KindAcceptance, Total: 1, Open: 1},
				{Heading: "Manual", Kind: KindManual, Total: 2, Open: 2},
				{Heading: "Open questions", Kind: KindQuestions, Total: 1, Open: 1},
			},
			ready: ReadyYes,
		},
		{
			name:     "отсутствующий fixes считается закрытым",
			sections: []Section{impl(0), review(0)},
			ready:    ReadyYes,
		},
		{
			name:     "незнакомый раздел с открытой работой",
			sections: []Section{impl(0), review(0), {Heading: "Notes", Kind: KindUnclassified, Total: 1, Open: 1}},
			ready:    ReadyUnknown,
			reason:   ReasonUnclassifiedOpen,
			blamed:   []string{"Notes"},
		},
		{
			name:     "незнакомый раздел без задач",
			sections: []Section{impl(0), review(0), {Heading: "Context", Kind: KindUnclassified}},
			ready:    ReadyYes,
		},
		{
			name:     "пустой tasks.md",
			sections: []Section{{Heading: "1. Impl", Kind: KindImpl}},
			ready:    ReadyUnknown,
			reason:   ReasonNoTasks,
		},
		{
			name:     "нет разделов impl",
			sections: []Section{review(0), {Heading: "Manual", Kind: KindManual, Total: 1, Open: 1}},
			ready:    ReadyUnknown,
			reason:   ReasonNoImpl,
		},
		{
			name:     "нет раздела ревью",
			sections: []Section{impl(0)},
			ready:    ReadyNo,
			reason:   ReasonReviewMissing,
		},
		{
			name: "открытые правки с приёмки",
			sections: []Section{
				impl(0),
				review(0),
				{Heading: "Acceptance fixes", Kind: KindFixes, Total: 2, Done: 1, Open: 1},
			},
			ready:  ReadyNo,
			reason: ReasonOpenWork,
			blamed: []string{"Acceptance fixes"},
		},
		{
			name:     "открытая работа агента",
			sections: []Section{impl(1), review(1)},
			ready:    ReadyNo,
			reason:   ReasonOpenWork,
			blamed:   []string{"1. Impl", "Review"},
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := Ready(c.sections)
			assert.Equal(t, c.ready, got.Ready)
			assert.Equal(t, c.reason, got.Reason)
			assert.Equal(t, c.blamed, got.Sections)
		})
	}
}

func TestCountsForSeparatesAgentAndHuman(t *testing.T) {
	sections := []Section{
		{Kind: KindImpl, Total: 4, Done: 4},
		{Kind: KindReview, Total: 1, Done: 1},
		{Kind: KindQuestions, Total: 2, Open: 2},
	}
	assert.Equal(t, Counts{Total: 5, Done: 5}, CountsFor(sections, AgentKinds...))
	assert.Equal(t, Counts{Total: 2, Open: 2}, CountsFor(sections, HumanKinds...))
}
