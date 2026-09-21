package mdscan

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
)

var (
	headingRe = regexp.MustCompile(`^##[ \t]+(.*?)(?:[ \t]+#+)?[ \t]*$`)
	fenceRe   = regexp.MustCompile("^[ \t]{0,3}(`{3,}|~{3,})(.*)$")
)

var ErrUnclosedFence = errors.New("файл закончился внутри блока кода")

const bom = "\ufeff"

type Line struct {
	Num     int
	Text    string
	Heading string
}

type fence struct {
	marker byte
	length int
}

func (f fence) closedBy(marker, info string) bool {
	return marker[0] == f.marker && len(marker) >= f.length && strings.TrimSpace(info) == ""
}

func Walk(r io.Reader, visit func(Line) bool) error {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)

	open := fence{}
	for num := 1; scanner.Scan(); num++ {
		text := strings.TrimRight(scanner.Text(), "\r")
		if num == 1 {
			text = strings.TrimPrefix(text, bom)
		}

		if m := fenceRe.FindStringSubmatch(text); m != nil {
			switch {
			case open.length == 0:
				open = fence{marker: m[1][0], length: len(m[1])}
				continue
			case open.closedBy(m[1], m[2]):
				open = fence{}
				continue
			}
		}
		if open.length > 0 {
			continue
		}

		line := Line{Num: num, Text: text}
		if m := headingRe.FindStringSubmatch(text); m != nil {
			line.Heading = strings.TrimSpace(m[1])
		}
		if !visit(line) {
			return nil
		}
	}
	if err := scanner.Err(); err != nil {
		return fmt.Errorf("читать markdown: %w", err)
	}
	if open.length > 0 {
		return ErrUnclosedFence
	}
	return nil
}
