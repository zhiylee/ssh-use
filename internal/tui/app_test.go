package tui

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/zhiylee/ssh-use/internal/client"
	"github.com/zhiylee/ssh-use/internal/model"
	"github.com/zhiylee/ssh-use/internal/protocol"
	"github.com/zhiylee/ssh-use/internal/testutil"
)

type fakeBackend struct {
	name     string
	mu       sync.Mutex
	requests []protocol.Message
	err      error
	conn     protocol.Connection
}

func (s *fakeBackend) Name() string     { return s.name }
func (s *fakeBackend) Endpoint() string { return s.name + ":7443" }
func (s *fakeBackend) Request(_ context.Context, m protocol.Message) (protocol.Message, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests = append(s.requests, m)
	return protocol.Message{OK: s.err == nil}, s.err
}
func (s *fakeBackend) Connect(context.Context) (protocol.Connection, error) {
	if s.conn != nil {
		return s.conn, nil
	}
	return nil, errors.New("offline")
}
func fixture() (app, *fakeBackend, *fakeBackend) {
	a, b := &fakeBackend{name: "local"}, &fakeBackend{name: "office"}
	m := newApp(true, &client.Manager{Servers: []client.Server{a, b}, TUI: client.DefaultConsole()}, nil)
	m.width, m.height = 132, 40
	m.resizeViewport()
	return m, a, b
}
func snapshot(id, host string, revision uint64) protocol.Message {
	return protocol.Message{Type: "snapshot", OK: true, Revision: revision, Commands: []model.CommandRecord{{ID: id, Host: host, Status: model.StatusPendingApproval, Risk: model.RiskHigh, Command: "systemctl restart app"}}, RuntimeSettings: &protocol.RuntimeSettings{Generation: 1, Mode: "sensitive", ConfirmRisks: []string{"high"}}}
}
func TestSnapshotsAndIdentitiesAreScoped(t *testing.T) {
	a, _, _ := fixture()
	a.apply("local", snapshot("same", "prod", 1))
	a.apply("office", snapshot("same", "prod", 9))
	if len(a.visibleCommands()) != 2 {
		t.Fatal("same job ID merged across servers")
	}
	a.selectedID = resourceID{"office", "same"}
	a.restoreSelection()
	r, ok := a.selectedCommand()
	if !ok || r.server != "office" {
		t.Fatal(r)
	}
	a.apply("local", protocol.Message{Type: "snapshot", Revision: 2})
	if len(a.visibleCommands()) != 1 || a.visibleCommands()[0].server != "office" {
		t.Fatal("one snapshot erased another server")
	}
}
func TestApprovalPinsServerAndUsesItsPolicy(t *testing.T) {
	a, local, office := fixture()
	a.apply("local", snapshot("same", "prod", 1))
	a.apply("office", snapshot("same", "prod", 1))
	a.selectedID = resourceID{"office", "same"}
	a.restoreSelection()
	if cmd := a.decide("approve"); cmd != nil || a.confirm == nil || !strings.Contains(a.confirm.body, "office") {
		t.Fatal("approval missing origin/confirmation")
	}
	a.scope = "local" // In-flight dialog targets must remain immutable.
	cmd := a.handleConfirmKey(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("missing request")
	}
	_ = cmd()
	if len(local.requests) != 0 || len(office.requests) != 1 || office.requests[0].ID != "same" {
		t.Fatalf("local=%v office=%v", local.requests, office.requests)
	}
}
func TestOfflineServerDoesNotDisableOtherApproval(t *testing.T) {
	a, local, office := fixture()
	a.apply("local", snapshot("l", "dev", 1))
	a.apply("office", snapshot("o", "prod", 1))
	a.apply("office", protocol.Message{Type: "stream.error", Error: "revoked"})
	a.selectedID = resourceID{"local", "l"}
	a.restoreSelection()
	cmd := a.decide("reject")
	if cmd == nil {
		t.Fatal("healthy server was blocked")
	}
	_ = cmd()
	if len(local.requests) != 1 || len(office.requests) != 0 {
		t.Fatal("wrong server")
	}
	a.busy = false
	a.selectedID = resourceID{"office", "o"}
	a.restoreSelection()
	if cmd := a.decide("approve"); cmd != nil || a.confirm != nil {
		t.Fatal("approved stale command")
	}
}
func TestRevisionRecoveryAndLateSnapshotsAreIndependent(t *testing.T) {
	a, _, _ := fixture()
	a.apply("local", snapshot("same", "dev", 10))
	a.apply("office", snapshot("same", "prod", 2))
	cmd := a.apply("local", protocol.Message{Type: "command.running", Revision: 12, Record: &model.CommandRecord{ID: "same", Status: model.StatusRunning}})
	if cmd == nil || !a.servers["local"].refreshing || a.servers["office"].refreshing {
		t.Fatal("gap recovery affected another server")
	}
	a.applySnapshot("local", snapshot("same", "dev", 11), true)
	if a.servers["local"].commands["same"].Status != model.StatusRunning || a.servers["office"].revision != 2 {
		t.Fatal("late snapshot rolled back state")
	}
}
func TestServerRuntimeDoesNotOverrideConsolePreferences(t *testing.T) {
	a, _, _ := fixture()
	before := a.ui
	a.apply("local", snapshot("l", "dev", 1))
	msg := snapshot("o", "prod", 1)
	msg.RuntimeSettings.Mode = "approval"
	msg.RuntimeSettings.ConfirmRisks = []string{}
	a.apply("office", msg)
	if a.ui.Theme != before.Theme || a.ui.BellOnPending != before.BellOnPending {
		t.Fatal("server changed global UI preferences")
	}
}
func TestServerControlsRequireScopeAndAllStopReportsFailures(t *testing.T) {
	a, local, office := fixture()
	a.apply("local", snapshot("l", "dev", 1))
	a.apply("office", snapshot("o", "prod", 1))
	if cmd := a.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("p")}); cmd != nil {
		t.Fatal("unscoped pause broadcast")
	}
	office.err = errors.New("unavailable")
	a.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("E")})
	if a.confirm == nil || len(a.confirm.targets) != 2 {
		t.Fatal("all-server stop missing explicit confirmation")
	}
	cmd := a.handleConfirmKey(tea.KeyMsg{Type: tea.KeyEnter})
	result := cmd().(requestResult)
	next, _ := a.Update(result)
	a = next.(app)
	if len(local.requests) != 1 || len(office.requests) != 1 || a.confirm == nil || len(a.confirm.targets) != 0 || !strings.Contains(a.confirm.body, "unavailable") {
		t.Fatal("partial failure lost or retriable destructive dialog remained")
	}
	if cmd := a.handleConfirmKey(tea.KeyMsg{Type: tea.KeyEnter}); cmd != nil {
		t.Fatal("retried uncertain control request")
	}
}
func TestServerFilteringKeepsConnectionsAndSelectionDistinct(t *testing.T) {
	a, _, _ := fixture()
	for _, name := range a.order {
		a.servers[name].connections = []model.ConnectionStatus{{Host: "prod"}}
	}
	a.page = pageConnections
	a.selectedID = resourceID{"office", "prod"}
	a.restoreSelection()
	if a.selected != 1 {
		t.Fatal(a.selected)
	}
	a.cycleServer(1)
	if a.scope != "local" || len(a.visibleConnections()) != 1 || len(a.servers["office"].connections) != 1 {
		t.Fatal("filter disconnected/removed another server")
	}
}
func TestRenderFitsAndSanitizesRemoteText(t *testing.T) {
	a, _, _ := fixture()
	msg := snapshot("same", "prod\x1b[31m", 1)
	msg.Commands[0].Command = strings.Repeat("long command 世界 ", 40)
	a.apply("local", msg)
	for _, width := range []int{40, 60, 80, 132} {
		a.width = width
		a.resizeViewport()
		for _, p := range []page{pageReview, pageActivity, pageConnections, pagePolicy, pageSettings} {
			a.page = p
			for _, line := range strings.Split(a.View(), "\n") {
				if lipgloss.Width(line) > width {
					t.Fatalf("page=%d width=%d got=%d: %q", p, width, lipgloss.Width(line), line)
				}
			}
		}
	}
	if strings.Contains(safeText("x\x1b[31my\x1b]52;c;secret\a"), "secret") {
		t.Fatal("unsafe terminal control preserved")
	}
}
func TestSubscriptionFailuresDoNotBlockOtherServersAndClose(t *testing.T) {
	c, peer := testutil.Pipe()
	good := &fakeBackend{name: "good", conn: c}
	bad := &fakeBackend{name: "bad"}
	sub := subscribe([]client.Server{bad, good})
	defer sub.Close()
	defer peer.Close()
	go func() {
		if _, err := peer.Receive(); err == nil {
			_ = peer.Send(snapshot("j", "h", 1))
		}
	}()
	found := map[string]bool{}
	timer := time.NewTimer(time.Second)
	defer timer.Stop()
	for len(found) < 2 {
		select {
		case e := <-sub.events:
			found[e.server] = true
		case <-timer.C:
			t.Fatal("failed server blocked another subscription")
		}
	}
}
func TestUnicodeFilterEditing(t *testing.T) {
	a, _, _ := fixture()
	a.filtering = true
	a.filterDraft = "a界"
	a.handleFilterKey(tea.KeyMsg{Type: tea.KeyBackspace})
	if a.filterDraft != "a" {
		t.Fatal(a.filterDraft)
	}
	a.handleFilterKey(tea.KeyMsg{Type: tea.KeyEnter})
	if a.filter != "a" || a.filtering {
		t.Fatal(a)
	}
}

func TestUpdateCommitsKeyboardState(t *testing.T) {
	a, _, _ := fixture()
	next, _ := a.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("]")})
	a = next.(app)
	if a.scope != "local" {
		t.Fatal("server filter was lost during Update")
	}
	next, _ = a.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("2")})
	a = next.(app)
	if a.page != pageActivity {
		t.Fatal("page update was lost")
	}
	a.apply("local", snapshot(strings.Repeat("id", 35), "prod", 1))
	a.detail = true
	a.width = 40
	a.resizeViewport()
	for _, line := range strings.Split(a.View(), "\n") {
		if lipgloss.Width(line) > 40 {
			t.Fatalf("detail overflows: %q", line)
		}
	}
}

func TestRestartResetsOnlyItsPolicyGenerationAndInvalidatesOldRefresh(t *testing.T) {
	a, _, _ := fixture()
	a.apply("local", snapshot("l", "h", 30))
	a.apply("office", snapshot("o", "h", 20))
	a.servers["local"].settings.Generation = 9
	_ = a.refresh("local")
	oldSeq := a.servers["local"].refreshSeq
	fresh := snapshot("new", "h", 1)
	fresh.RuntimeSettings.Mode = "approval"
	a.apply("local", fresh)
	if a.servers["local"].mode() != "approval" || a.servers["local"].settings.Generation != 1 {
		t.Fatal("kept policy from previous server incarnation")
	}
	stale := snapshot("old", "h", 31)
	stale.RuntimeSettings.Generation = 10
	next, _ := a.Update(refreshResult{server: "local", seq: oldSeq, message: stale})
	a = next.(app)
	if _, ok := a.servers["local"].commands["old"]; ok || a.servers["office"].revision != 20 {
		t.Fatal("old refresh polluted restarted/other server")
	}
}

func TestTerminalChromeDoesNotWrapOrRenderRemoteControls(t *testing.T) {
	a, _, _ := fixture()
	for _, width := range []int{40, 60, 80, 132} {
		a.width = width
		if h := lipgloss.Height(a.header()); h != 3 {
			t.Fatalf("header wrapped at %d: height %d", width, h)
		}
		if h := lipgloss.Height(a.footer()); h != 2 {
			t.Fatalf("footer wrapped at %d: height %d", width, h)
		}
	}
	a.message = "failure\x1b]52;c;secret\a"
	if strings.Contains(a.footer(), "secret") {
		t.Fatal("remote error injected terminal controls")
	}
	a.confirm = &confirmation{title: "Result", body: a.message}
	if strings.Contains(a.content(), "secret") {
		t.Fatal("remote error injected dialog controls")
	}
}
