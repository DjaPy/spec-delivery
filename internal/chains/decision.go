package chains

import (
	"context"
	"errors"
	"fmt"
	"slices"
)

func (r *session) decide(ctx context.Context, change string, rollback bool) error {
	if r.record.Head == "" {
		return errors.New("цепочка ещё не получила рабочую копию")
	}
	if err := r.openWorkspace(ctx); err != nil {
		return err
	}
	if err := r.verifyHead(ctx); err != nil {
		return err
	}
	index := slices.IndexFunc(r.record.Links, func(link LinkResult) bool { return link.Change == change })
	if index < 0 {
		return Exit{Code: 12, Reason: "звено " + change + " не найдено"}
	}
	if rollback {
		return r.rollback(ctx, index)
	}
	return r.accept(ctx, index)
}

func (r *session) accept(ctx context.Context, index int) error {
	link := r.record.Links[index]
	if link.Decision == eventAccepted {
		return nil
	}
	if link.Commit == "" {
		return Exit{Code: 15, Reason: "у звена нет проверенного результата"}
	}
	for _, earlier := range r.record.Links[:index] {
		if earlier.Decision != eventAccepted {
			return Exit{Code: 15, Reason: "сначала примите звено " + earlier.Change}
		}
	}
	state := Active
	block := "none"
	if r.record.Cursor < len(r.record.Links) {
		block = r.record.BlockRule + " " + r.record.Links[r.record.Cursor].Change
	}
	if index == len(r.record.Links)-1 {
		state = Done
	}
	event := journalEvent{
		Run:     r.record.ID,
		Change:  link.Change,
		Attempt: link.Attempt,
		Event:   eventAccepted,
		Commit:  link.Commit,
	}
	pending := transition{Event: eventAccepted, Index: index, Result: link.Commit}
	return r.queueTransition(ctx, pending, r.record.Head, state, block, []journalEvent{event})
}

func (r *session) rollback(ctx context.Context, index int) error {
	link := r.record.Links[index]
	if link.Start == "" {
		return Exit{Code: 15, Reason: "исполнение звена ещё не началось"}
	}
	tree, err := r.repo.CommitTree(ctx, link.Start)
	if err != nil {
		return fmt.Errorf("прочитать исходное дерево звена: %w", err)
	}
	parent, err := r.repo.NewCommit(ctx, r.record.Head, tree, "sdd: вернуть состояние до "+link.Change)
	if err != nil {
		return fmt.Errorf("сохранить восстановленное дерево: %w", err)
	}
	post, err := r.repo.NewCommit(ctx, r.record.Head, r.record.Tree, "sdd: файлы перед откатом")
	if err != nil {
		return fmt.Errorf("сохранить границу отката: %w", err)
	}
	events := make([]journalEvent, 0, len(r.record.Links)-index)
	for _, row := range r.record.Links[index:] {
		if row.Start == "" {
			continue
		}
		commit := row.Commit
		if commit == "" {
			commit = "none"
		}
		event := journalEvent{
			Run:     r.record.ID,
			Change:  row.Change,
			Attempt: row.Attempt,
			Event:   eventRollback,
			Commit:  commit,
		}
		events = append(events, event)
	}
	pending := transition{Event: eventRollback, Index: index, Restore: link.Start, Snapshot: post}
	return r.queueTransition(ctx, pending, parent, Active, "возврат к звену "+link.Change, events)
}
