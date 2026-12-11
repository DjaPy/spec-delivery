package cliout

import (
	"fmt"
	"io"

	"github.com/djapy/spec-delivery/internal/chains"
)

type chainDoc struct {
	Schema int         `json:"schema"`
	Root   string      `json:"root"`
	Chains []chainView `json:"chains"`
}

type chainView struct {
	ID      nullable        `json:"id"`
	Address string          `json:"address"`
	State   nullable        `json:"state"`
	Phase   nullable        `json:"phase"`
	Current nullable        `json:"current"`
	Head    nullable        `json:"head"`
	Links   []chainLinkView `json:"links"`
	Reason  nullable        `json:"reason"`
	Code    int             `json:"code"`
}

type chainLinkView struct {
	Change   string   `json:"change"`
	Handoff  string   `json:"handoff"`
	Attempt  int      `json:"attempt"`
	Commit   nullable `json:"commit"`
	Decision nullable `json:"decision"`
}

func ChainJSON(out io.Writer, root string, records []chains.Record) error {
	doc := chainDoc{Schema: ChainSchema, Root: root, Chains: make([]chainView, 0, len(records))}
	for _, record := range records {
		view := chainView{
			ID: nullable(record.ID), Address: record.Address.String(), State: nullable(record.State),
			Phase: nullable(record.Phase), Current: nullable(currentLink(record)), Head: nullable(record.Head),
			Links: make([]chainLinkView, 0, len(record.Links)), Reason: nullable(record.Reason), Code: record.Code,
		}
		for _, link := range record.Links {
			view.Links = append(view.Links, chainLinkView{
				Change: link.Change, Handoff: link.Handoff, Attempt: link.Attempt,
				Commit: nullable(link.Commit), Decision: nullable(link.Decision),
			})
		}
		doc.Chains = append(doc.Chains, view)
	}
	return writeJSON(out, doc)
}

var chainStates = map[string]string{
	chains.Running: "выполняется", chains.Blocked: "остановлена", chains.Interrupted: "прервана",
	chains.Pending: "ждёт приёмки", chains.Complete: "принята",
}

func Chain(out io.Writer, records []chains.Record) error {
	for _, r := range records {
		if err := writeChain(out, r); err != nil {
			return err
		}
	}
	return nil
}

func writeChain(out io.Writer, r chains.Record) error {
	state := chainStates[r.State]
	if _, err := fmt.Fprintf(out, "%s — %s\n", OneLine(r.Address.String()), state); err != nil {
		return fmt.Errorf("вывести состояние цепочки: %w", err)
	}
	if r.ID != "" {
		if _, err := fmt.Fprintf(out, "  исполнение — %s\n", OneLine(r.ID)); err != nil {
			return fmt.Errorf("вывести исполнение цепочки: %w", err)
		}
	}
	for _, link := range r.Links {
		if err := writeChainLink(out, link, currentLink(r)); err != nil {
			return err
		}
	}
	if r.Reason != "" {
		if _, err := fmt.Fprintf(out, "  причина — %s\n", OneLine(r.Reason)); err != nil {
			return fmt.Errorf("вывести причину остановки: %w", err)
		}
	}
	return nil
}

func writeChainLink(out io.Writer, link chains.LinkResult, current string) error {
	state := "запланировано"
	switch {
	case link.Decision != "":
		state = "принято"
	case link.Commit != "":
		state = "готово к приёмке"
	case link.Change == current:
		state = "текущее звено"
	}
	if _, err := fmt.Fprintf(out, "  %s — %s\n", OneLine(link.Change), state); err != nil {
		return fmt.Errorf("вывести звено цепочки: %w", err)
	}
	return nil
}

func currentLink(r chains.Record) string {
	if r.Cursor >= 0 && r.Cursor < len(r.Links) {
		return r.Links[r.Cursor].Change
	}
	return ""
}
