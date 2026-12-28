package persona

import (
	"strings"
	"testing"
)

func TestOneTurnRule_TextStatesNoContext(t *testing.T) {
	for _, want := range []string{"ONE TURN", "no memory", "SCENARIO"} {
		if !strings.Contains(OneTurnRule, want) {
			t.Errorf("OneTurnRule missing %q", want)
		}
	}
	if !strings.Contains(OneTurnReminder, "one turn") && !strings.Contains(OneTurnReminder, "ONE-TURN") {
		t.Errorf("OneTurnReminder must restate the one-turn rule: %q", OneTurnReminder)
	}
	if !strings.Contains(OneTurnReminder, "no prior context") {
		t.Errorf("OneTurnReminder must state no prior context: %q", OneTurnReminder)
	}
}

func TestBuildSystemPrompt_IncludesOneTurnRule(t *testing.T) {
	for _, p := range All() {
		prompt := BuildSystemPrompt(p)
		if !strings.Contains(prompt, OneTurnRule) {
			t.Errorf("%s system prompt missing OneTurnRule", p.Name)
		}
		if !strings.Contains(prompt, strings.Split(p.Body, "\n")[0]) {
			t.Errorf("%s system prompt missing persona body", p.Name)
		}
		if !strings.Contains(prompt, "PROTOCOL 111") {
			t.Errorf("%s system prompt missing Protocol 111 contract", p.Name)
		}
	}
}
