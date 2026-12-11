package chains

import (
	"context"
	"errors"
	"fmt"

	"github.com/DjaPy/gokit-services/pkg/workerpool"
)

type Outcome struct {
	Record Record
	Err    error
}

func Independent(plans []Prepared) error {
	seen := map[string]Address{}
	for _, item := range plans {
		for _, link := range item.Plan.Links {
			if prior, exists := seen[link.Change]; exists {
				return fmt.Errorf("звено %s одновременно входит в %s и %s", link.Change, prior, item.Plan.Address)
			}
			seen[link.Change] = item.Plan.Address
		}
	}
	return nil
}

func (s Service) Run(ctx context.Context, plans []Prepared, settings Settings) ([]Outcome, error) {
	outcomes := make([]Outcome, len(plans))
	if len(plans) == 1 {
		outcomes[0] = s.runOne(ctx, plans[0], settings)
		return outcomes, nil
	}

	workerCtx, stopPool := context.WithCancel(context.WithoutCancel(ctx))
	pool := workerpool.New(len(plans), workerpool.WithDrainOnStop())
	stopped := make(chan error, 1)
	go func() { stopped <- pool.Start(workerCtx) }()
	var failure error
	for i, plan := range plans {
		err := pool.Submit(workerCtx, func(context.Context) {
			outcomes[i] = s.runOne(ctx, plan, settings)
		})
		if err != nil {
			failure = fmt.Errorf("поставить цепочку %s на выполнение: %w", plan.Plan.Address, err)
			break
		}
	}
	stopPool()
	if err := <-stopped; err != nil {
		failure = errors.Join(failure, fmt.Errorf("дождаться исполнения цепочек: %w", err))
	}
	return outcomes, failure
}

func (s Service) runOne(ctx context.Context, plan Prepared, settings Settings) Outcome {
	if err := ctx.Err(); err != nil {
		exit := Exit{Code: CodeInterrupted, Reason: "запуск цепочки прерван", Err: err}
		return Outcome{Record: Record{Address: plan.Plan.Address, State: Interrupted, Code: CodeInterrupted}, Err: exit}
	}
	record, err := s.Start(ctx, plan, settings)
	if record.ID == "" {
		record.Address = plan.Plan.Address
		record.State = Blocked
	}
	return Outcome{Record: record, Err: err}
}
