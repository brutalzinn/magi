package consensus

import (
	"context"
	"sync"
	"testing"
	"time"
)

type trackingDecider struct {
	mu      sync.Mutex
	running int
	max     int
	order   []string
}

func (d *trackingDecider) Run(ctx context.Context, scenario string) (*Outcome, error) {
	d.mu.Lock()
	d.running++
	if d.running > d.max {
		d.max = d.running
	}
	d.order = append(d.order, scenario)
	d.mu.Unlock()
	time.Sleep(20 * time.Millisecond)
	d.mu.Lock()
	d.running--
	d.mu.Unlock()
	return &Outcome{Status: "consensus", Answer: scenario}, nil
}

func TestScenarioQueueSerializesFIFO(t *testing.T) {
	d := &trackingDecider{}
	q := NewScenarioQueue(d, 8)

	var wg sync.WaitGroup
	for _, s := range []string{"first", "second", "third"} {
		wg.Add(1)
		s := s
		go func() {
			defer wg.Done()
			out, err := q.Run(context.Background(), s)
			if err != nil {
				t.Errorf("%s: %v", s, err)
				return
			}
			if out.Answer != s {
				t.Errorf("answer = %q, want %q", out.Answer, s)
			}
		}()
		time.Sleep(2 * time.Millisecond)
	}
	wg.Wait()

	if d.max != 1 {
		t.Fatalf("concurrent runs = %d, want 1 (serialized)", d.max)
	}
	if len(d.order) != 3 || d.order[0] != "first" || d.order[1] != "second" || d.order[2] != "third" {
		t.Fatalf("order = %v, want FIFO", d.order)
	}
}
