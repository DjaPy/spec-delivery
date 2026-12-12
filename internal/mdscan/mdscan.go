package mdscan

import (
	"bytes"
	"regexp"
	"strings"
)

var (
	headingRe       = regexp.MustCompile(`^##[ \t]+(.*?)(?:[ \t]+#+)?[ \t]*$`)
	fenceRe         = regexp.MustCompile("^[ \t]{0,3}(`{3,}|~{3,})(.*)$")
	htmlRe          = regexp.MustCompile(`^[ \t]{0,3}</?[a-zA-Z][a-zA-Z0-9-]*(?:[ \t>/]|$)`)
	commentRe       = regexp.MustCompile(`^ {0,3}<!--`)
	inlineCommentRe = regexp.MustCompile(`<!--(?:-?>|.*?-->)`)
)

const (
	bom          = "\ufeff"
	commentOpen  = "<!--"
	commentClose = "-->"
)

type Unclosed struct {
	Fence   int
	Comment int
}

type Line struct {
	Num     int
	Text    string
	Heading string
	Fenced  bool
	Table   bool
	HTML    bool
	Comment bool
}

type fence struct {
	marker byte
	length int
}

func (f fence) closedBy(marker, info string) bool {
	return marker[0] == f.marker && len(marker) >= f.length && strings.TrimSpace(info) == ""
}

// Walk visits every line and lets the caller decide what to do with the Fenced,
// Comment, Table, and HTML flags. The scanner never discards lines, so callers
// can make rules such as ignoring code blocks and comments explicit.
func Walk(data []byte, visit func(Line)) Unclosed {
	var (
		w    walker
		line Line
		num  int
	)
	for raw := range bytes.Lines(data) {
		num++
		text := strings.TrimRight(string(raw), "\r\n")
		if num == 1 {
			text = strings.TrimPrefix(text, bom)
		}

		line, w = w.step(num, text)
		visit(line)
	}
	return w.unclosed()
}

type walker struct {
	open      fence
	openedAt  int
	html      htmlState
	commentAt int
}

func (w walker) unclosed() Unclosed {
	var u Unclosed
	if w.open.length > 0 {
		u.Fence = w.openedAt
	}
	if w.html.comment {
		u.Comment = w.commentAt
	}
	return u
}

// step takes the scanner state by value and returns the parsed line and the
// next state without mutating the caller's variables.
func (w walker) step(num int, text string) (Line, walker) {
	line := Line{Num: num, Text: text}

	if w.html.comment {
		line.Comment = true
		if strings.Contains(text, commentClose) {
			w.html = htmlState{}
		}
		return line, w
	}

	if line.Fenced, w = w.fenced(num, text); line.Fenced {
		w.html = htmlState{}
		return line, w
	}

	visible := stripComments(text)
	if m := headingRe.FindStringSubmatch(visible); m != nil {
		w.html = htmlState{}
		line.Text, line.Heading = visible, strings.TrimSpace(m[1])
		return line, w
	}

	var mark blockMark
	mark, w.html = htmlBlock(text, w.html)
	if w.html.comment {
		w.commentAt = num
	}
	line.Comment, line.HTML = mark.comment, mark.html
	if !line.Comment {
		line.Text = visible
	}
	line.Table = !line.HTML && !line.Comment && strings.HasPrefix(strings.TrimSpace(line.Text), "|")
	return line, w
}

// stripComments removes inline comments from the visible text. For example,
// `## Review <!-- three review perspectives -->` is still a Review heading,
// and a trailing comment does not change the list item.
func stripComments(text string) string {
	if !strings.Contains(text, commentOpen) {
		return text
	}
	return strings.TrimRight(inlineCommentRe.ReplaceAllString(text, ""), " \t")
}

func (w walker) fenced(num int, text string) (bool, walker) {
	m := fenceRe.FindStringSubmatch(text)
	if m == nil {
		return w.open.length > 0, w
	}

	switch {
	case w.open.length == 0:
		w.open, w.openedAt = fence{marker: m[1][0], length: len(m[1])}, num
	case w.open.closedBy(m[1], m[2]):
		w.open = fence{}
	}
	return true, w
}

type htmlState struct {
	inside  bool
	comment bool
}

type blockMark struct {
	comment bool
	html    bool
}

func htmlBlock(text string, state htmlState) (blockMark, htmlState) {
	if commentRe.MatchString(text) {
		open := !strings.Contains(text, commentClose)
		return blockMark{comment: true}, htmlState{inside: open, comment: open}
	}

	switch {
	case state.inside:
		if strings.TrimSpace(text) == "" {
			return blockMark{}, htmlState{}
		}
		return blockMark{html: true}, state
	case htmlRe.MatchString(text):
		return blockMark{html: true}, htmlState{inside: true}
	default:
		return blockMark{}, htmlState{}
	}
}
