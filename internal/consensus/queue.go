package consensus

import (
	"context"
	"fmt"
)

// ScenarioQueue serializes deliberations one at a time in FIFO order.
// Multiple agents (focus-helper gRPC, dashboard HTTP) can submit scenarios
// concurrently without interleaving their telemetry or sharing brain state.
type ScenarioQueue struct {
	runner   Decider
	requests chan queuedRequest
}

type Decider interface {
	Run(ctx context.Context, scenario string) (*Outcome, error)
}

type queuedRequest struct {
	ctx      context.Context
	scenario string
	out      chan queuedResult
}

type queuedResult struct {
	out *Outcome
	err error
}

const defaultQueueCapacity = 32

// NewScenarioQueue starts a single worker that runs scenarios in arrival order.
func NewScenarioQueue(runner Decider, capacity int) *ScenarioQueue {
	if capacity < 1 {
		capacity = defaultQueueCapacity
	}
	q := &ScenarioQueue{
		runner:   runner,
		requests: make(chan queuedRequest, capacity),
	}
	go q.worker()
	return q
}

// Run queues scenario and waits for its result. It preserves FIFO order and
// returns context errors if the caller gives up while waiting.
func (q *ScenarioQueue) Run(ctx context.Context, scenario string) (*Outcome, error) {
	req := queuedRequest{
		ctx:      ctx,
		scenario: scenario,
		out:      make(chan queuedResult, 1),
	}
	select {
	case q.requests <- req:
	case <-ctx.Done():
		return nil, ctx.Err()
	default:
		return nil, fmt.Errorf("magi scenario queue full")
	}
	select {
	case res := <-req.out:
		return res.out, res.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (q *ScenarioQueue) worker() {
	for req := range q.requests {
		if err := req.ctx.Err(); err != nil {
			req.out <- queuedResult{err: err}
			continue
		}
		out, err := q.runner.Run(req.ctx, req.scenario)
		req.out <- queuedResult{out: out, err: err}
	}
}
