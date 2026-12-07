package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/zhiylee/ssh-use/internal/model"
)

func TestPolicySelectsServersWithoutCommandsAndPinsModeChange(t *testing.T) {
	a, local, office := fixture()
	for _, name := range a.order {
		msg := snapshot("", "", 1)
		msg.Commands = nil
		msg.PolicyRules = []model.PolicyRuleView{{Name: name + "-rule", Action: model.ActionAllow, Risk: model.RiskLow}}
		a.apply(name, msg)
	}
	for _, key := range []tea.KeyMsg{
		{Type: tea.KeyRunes, Runes: []rune("4")},
		{Type: tea.KeyDown},
	} {
		next, _ := a.Update(key)
		a = next.(app)
	}
	if a.selectedID != (resourceID{server: "office"}) || a.itemCount() != 2 {
		t.Fatalf("policy selection follows commands instead of servers: selected=%+v count=%d", a.selectedID, a.itemCount())
	}
	view := a.policyView()
	if !strings.Contains(view, "Selected server: office") || !strings.Contains(view, "office-rule") || strings.Contains(view, "local-rule") {
		t.Fatalf("policy does not show the selected server's rules:\n%s", view)
	}
	a.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("m")})
	if a.confirm == nil || len(a.confirm.targets) != 1 || a.confirm.targets[0] != "office" || a.confirm.payload.Mode != "approval" {
		t.Fatalf("mode change did not target the highlighted server: %+v", a.confirm)
	}
	a.scope = "local"
	a.selected = 0
	cmd := a.handleConfirmKey(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("mode change did not submit a request")
	}
	_ = cmd()
	if len(local.requests) != 0 || len(office.requests) != 1 || office.requests[0].Type != "policy.set_mode" {
		t.Fatalf("mode change lost its target: local=%v office=%v", local.requests, office.requests)
	}
}

func TestPolicySelectionSurvivesTaskUpdatesAndRespectsServerFilter(t *testing.T) {
	a, _, _ := fixture()
	a.page = pagePolicy
	a.filter = "no matching commands"
	a.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("j")})
	if a.selectedID != (resourceID{server: "office"}) {
		t.Fatalf("command filter prevented server selection: %+v", a.selectedID)
	}
	next, _ := a.Update(serverEvent{server: "local", message: snapshot("new-task", "dev", 1)})
	a = next.(app)
	name, _ := a.activeServer()
	if name != "office" || a.selectedID != (resourceID{server: "office"}) {
		t.Fatalf("task update changed selected policy server: %q %+v", name, a.selectedID)
	}
	for _, want := range []string{"local", "office", "local"} {
		a.cycleServer(1)
		a.handleKey(tea.KeyMsg{Type: tea.KeyUp})
		name, _ := a.activeServer()
		if name != want {
			t.Fatalf("server filter and policy target disagree: scope=%q target=%q want=%q", a.scope, name, want)
		}
	}
}

func TestPolicyControlsUseHighlightedServer(t *testing.T) {
	for _, key := range []string{"p", "!"} {
		t.Run(key, func(t *testing.T) {
			a, local, office := fixture()
			a.page = pagePolicy
			a.handleKey(tea.KeyMsg{Type: tea.KeyDown})
			cmd := a.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(key)})
			if key == "!" {
				if a.confirm == nil || len(a.confirm.targets) != 1 || a.confirm.targets[0] != "office" {
					t.Fatalf("stop did not target the highlighted server: %+v", a.confirm)
				}
				cmd = a.handleConfirmKey(tea.KeyMsg{Type: tea.KeyEnter})
			}
			if cmd == nil {
				t.Fatalf("%s ignored the highlighted server", key)
			}
			_ = cmd()
			if len(local.requests) != 0 || len(office.requests) != 1 {
				t.Fatalf("control used the wrong server: local=%v office=%v", local.requests, office.requests)
			}
		})
	}
}

func TestPolicyModeRequiresFreshSettings(t *testing.T) {
	for _, state := range []string{"offline", "Waiting for server policy"} {
		t.Run(state, func(t *testing.T) {
			a, _, _ := fixture()
			a.page = pagePolicy
			a.servers["local"].healthy = state != "offline"
			if cmd := a.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("m")}); cmd != nil || a.confirm != nil || !strings.Contains(a.message, state) {
				t.Fatalf("mode change needs fresh settings and an explanation: confirm=%+v message=%q", a.confirm, a.message)
			}
		})
	}
}

func TestPolicyNavigationKeepsSelectedServerVisible(t *testing.T) {
	a, _, _ := fixture()
	a.page = pagePolicy
	a.width, a.height = 40, 14
	for i := 0; i < 20; i++ {
		name := fmt.Sprintf("server%02d", i)
		a.order = append(a.order, name)
		a.servers[name] = &serverState{healthy: true}
	}
	a.resizeViewport()
	for _, step := range []struct {
		key  tea.KeyType
		want string
	}{
		{tea.KeyEnd, "> server19"},
		{tea.KeyHome, "> local"},
		{tea.KeyPgDown, ""},
		{tea.KeyDown, "> office"},
	} {
		a.handleKey(tea.KeyMsg{Type: step.key})
		if step.want != "" && !strings.Contains(safeText(a.View()), step.want) {
			t.Fatalf("selected server is hidden after %s:\n%s", step.key, safeText(a.View()))
		}
	}
}
