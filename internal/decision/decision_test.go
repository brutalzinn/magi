package decision

import (
	"context"
	"errors"
	"testing"

	magipb "magi/gen"
	"magi/internal/consensus"
)

type fakeDecider struct {
	gotScenario string
	out         *consensus.Outcome
	err         error
	calls       int
}

func (f *fakeDecider) Run(_ context.Context, scenario string) (*consensus.Outcome, error) {
	f.calls++
	f.gotScenario = scenario
	return f.out, f.err
}

func TestDecide_MapsOutcome(t *testing.T) {
	d := &fakeDecider{out: &consensus.Outcome{
		Status: "consensus", Answer: "4", Summary: "The three agree.", Executed: true,
		Rounds: 1, Action: &magipb.ProposedAction{ToolName: "log_decision"},
	}}
	resp, err := NewServer(d).Decide(context.Background(), &magipb.DecideRequest{Scenario: "2+2?"})
	if err != nil {
		t.Fatalf("Decide: %v", err)
	}
	if d.gotScenario != "2+2?" {
		t.Errorf("scenario = %q, want passthrough", d.gotScenario)
	}
	if resp.Status != "consensus" || resp.Answer != "4" || resp.Summary != "The three agree." {
		t.Errorf("resp = %+v, want outcome mapped", resp)
	}
	if !resp.Executed || resp.Rounds != 1 || resp.Action != "log_decision" {
		t.Errorf("resp = %+v, want executed/rounds/action mapped", resp)
	}
}

func TestDecide_EmptyScenarioIsError(t *testing.T) {
	d := &fakeDecider{}
	_, err := NewServer(d).Decide(context.Background(), &magipb.DecideRequest{Scenario: ""})
	if err == nil {
		t.Fatal("want error for empty scenario")
	}
	if d.calls != 0 {
		t.Errorf("decider called %d times, want 0", d.calls)
	}
}

func TestDecide_DeliberationErrorSurfaces(t *testing.T) {
	d := &fakeDecider{err: errors.New("brains offline")}
	_, err := NewServer(d).Decide(context.Background(), &magipb.DecideRequest{Scenario: "x"})
	if err == nil {
		t.Fatal("want deliberation error surfaced")
	}
}
