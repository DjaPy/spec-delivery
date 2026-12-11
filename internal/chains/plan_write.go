package chains

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/djapy/spec-delivery/internal/mdscan"
)

type journalEvent struct {
	Run     string
	Change  string
	Attempt int
	Event   string
	Commit  string
}

func (j journalEvent) String() string {
	return strings.Join([]string{j.Run, j.Change, strconv.Itoa(j.Attempt), j.Event, j.Commit}, " ")
}

func updatePlan(plan Plan, data []byte, claim Claim, block string, events []journalEvent) []byte {
	rows, at := updatePlanLines(data, claim, block)
	add := make([]string, 0, len(events))
	for _, event := range events {
		value := event.String()
		if !slices.Contains(plan.Log, value) {
			add = append(add, listPrefix+value)
		}
	}
	if len(add) > 0 {
		// Пустая строка завершает предшествующий HTML-блок Markdown.
		add = append([]string{""}, add...)
		rows = slices.Insert(rows, at, add...)
	}
	return []byte(strings.Join(rows, "\n"))
}

func updatePlanLines(data []byte, claim Claim, block string) (rows []string, at int) {
	rows = strings.Split(string(data), "\n")
	at = len(rows)
	if rows[at-1] == "" {
		at--
	}
	var section string
	mdscan.Walk(data, func(line mdscan.Line) {
		switch {
		case line.Comment || line.Fenced || line.HTML:
		case line.Heading != "":
			if section == logHeading {
				at = line.Num - 1
			}
			section = line.Heading
		case section == "":
			key, _, ok := strings.Cut(strings.TrimSpace(line.Text), ":")
			if ok {
				rows[line.Num-1] = updateHeader(rows[line.Num-1], key, claim, block)
			}
		}
	})
	return rows, at
}

func updateHeader(raw, key string, claim Claim, block string) string {
	switch key {
	case "Claim":
		value := claim.State
		if claim.ID != "" {
			value += " " + claim.ID
		}
		return "Claim: " + value
	case "Block":
		return fmt.Sprintf("Block: %s", strings.Join(strings.Fields(block), " "))
	default:
		return raw
	}
}
