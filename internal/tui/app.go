package tui

import (
	"flag"
	"fmt"
	"os"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/zhiylee/ssh-use/internal/client"
	"github.com/zhiylee/ssh-use/internal/model"
	"github.com/zhiylee/ssh-use/internal/protocol"
)

var loadManagerFn = client.Load

type page int

const (
	pageReview page = iota + 1
	pageActivity
	pageConnections
	pagePolicy
	pageSettings
)

type resourceID struct{ server, id string }
type commandRow struct {
	server string
	model.CommandRecord
}

func (r commandRow) key() resourceID { return resourceID{r.server, r.ID} }

type connectionRow struct {
	server string
	model.ConnectionStatus
}

func (r connectionRow) key() resourceID { return resourceID{r.server, r.Host} }

type serverState struct {
	backend                      client.Server
	commands                     map[string]model.CommandRecord
	versions                     map[string]uint64
	connections                  []model.ConnectionStatus
	rules                        []model.PolicyRuleView
	settings                     *protocol.RuntimeSettings
	paused, healthy, alive       bool
	status, lastAction           string
	revision, connectionRevision uint64
	refreshSeq                   int
	refreshing, refreshQueued    bool
}

func (s *serverState) mode() string {
	if s.settings == nil {
		return "unknown"
	}
	return s.settings.Mode
}
func (s *serverState) label() string {
	if s.healthy {
		if s.paused {
			return "PAUSED"
		}
		return "LIVE"
	}
	if s.status == "" {
		return "CONNECTING"
	}
	return "OFFLINE"
}

type confirmation struct {
	title, body, action string
	targets             []string
	payload             protocol.Message
	sending             bool
}
type app struct {
	safe                bool
	page                page
	selected            int
	selectedID          resourceID
	width, height       int
	scope               string
	order               []string
	servers             map[string]*serverState
	message             string
	help, detail        bool
	filter, filterDraft string
	filtering           bool
	confirm             *confirmation
	viewport            viewport.Model
	sub                 *subscription
	styles              styles
	ui                  client.ConsoleConfig
	busy                bool
	requestSeq          int
}

func Run(args []string) int {
	fs := flag.NewFlagSet("tui", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	safe := fs.Bool("safe", false, "conservative terminal layout")
	scope := fs.String("server", "", "initial server filter; all connections remain active")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return 2
	}
	manager, err := loadManagerFn("admin")
	if err != nil {
		fmt.Fprintf(os.Stderr, "ssh-use: %v\n", err)
		return 1
	}
	if _, err := manager.Select(*scope); err != nil {
		fmt.Fprintf(os.Stderr, "ssh-use: %v\n", err)
		return 1
	}
	sub := subscribe(manager.Servers)
	defer sub.Close()
	m := newApp(*safe, manager, sub)
	m.scope = *scope
	p := tea.NewProgram(m, tea.WithAltScreen())
	if _, err := p.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "ssh-use tui: %v\n", err)
		return 1
	}
	return 0
}
func newApp(safe bool, manager *client.Manager, sub *subscription) app {
	vp := viewport.New(80, 20)
	vp.KeyMap.Up.SetKeys("pgup", "ctrl+u")
	vp.KeyMap.Down.SetKeys("pgdown", "ctrl+d")
	a := app{safe: safe, page: pageReview, servers: map[string]*serverState{}, viewport: vp, sub: sub, ui: manager.TUI, styles: newStylesFor(manager.TUI.Theme, safe)}
	for _, backend := range manager.Servers {
		a.order = append(a.order, backend.Name())
		a.servers[backend.Name()] = &serverState{backend: backend, commands: map[string]model.CommandRecord{}, versions: map[string]uint64{}}
	}
	return a
}
func (a app) Init() tea.Cmd { return a.waitEvent() }
func (a app) waitEvent() tea.Cmd {
	return func() tea.Msg {
		select {
		case event := <-a.sub.events:
			return event
		case <-a.sub.ctx.Done():
			return nil
		}
	}
}
func (a app) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		a.width, a.height = msg.Width, msg.Height
		a.resizeViewport()
		return a, nil
	case tea.KeyMsg:
		cmd := a.handleKey(msg)
		return a, cmd
	case serverEvent:
		cmd := a.apply(msg.server, msg.message)
		a.restoreSelection()
		return a, tea.Batch(a.waitEvent(), cmd)
	case refreshResult:
		s := a.servers[msg.server]
		if s == nil || s.refreshSeq != msg.seq {
			return a, nil
		}
		s.refreshing = false
		if msg.err != nil {
			s.status = msg.err.Error()
		} else {
			a.applySnapshot(msg.server, msg.message, true)
			s.healthy = s.alive
		}
		var cmd tea.Cmd
		if s.refreshQueued {
			s.refreshQueued = false
			cmd = a.refresh(msg.server)
		}
		a.restoreSelection()
		return a, cmd
	case requestResult:
		if msg.seq != a.requestSeq {
			return a, nil
		}
		a.busy = false
		var summaries []string
		var cmds []tea.Cmd
		failed := false
		for _, r := range msg.results {
			s := a.servers[r.Server]
			if r.Error != "" {
				failed = true
				s.lastAction = r.Error
				summaries = append(summaries, r.Server+": "+r.Error)
			} else {
				s.lastAction = "accepted"
				summaries = append(summaries, r.Server+": accepted")
			}
			cmds = append(cmds, a.refresh(r.Server))
		}
		a.message = strings.Join(summaries, " • ")
		if a.confirm != nil {
			a.confirm.sending = false
			if !failed {
				a.confirm = nil
			} else {
				a.confirm.body = "Some outcomes require attention:\n\n" + strings.Join(summaries, "\n") + "\n\n[Esc] Close and inspect server state"
				a.confirm.targets = nil
			}
		}
		return a, tea.Batch(cmds...)
	}
	var cmd tea.Cmd
	a.viewport, cmd = a.viewport.Update(msg)
	return a, cmd
}
func (a *app) resizeViewport() {
	a.viewport.Width = max(1, a.width)
	a.viewport.Height = max(1, a.height-lipgloss.Height(a.header())-lipgloss.Height(a.footer()))
}
func (a app) View() string {
	if a.width == 0 {
		return "Connecting to servers…"
	}
	if a.width < 40 || a.height < 14 {
		return fmt.Sprintf("Terminal too small (%d×%d); minimum 40×14", a.width, a.height)
	}
	a.viewport.SetContent(a.content())
	return lipgloss.JoinVertical(lipgloss.Left, a.header(), a.viewport.View(), a.footer())
}
func (a *app) applySettings(s *serverState, settings *protocol.RuntimeSettings) {
	if settings != nil && (s.settings == nil || settings.Generation >= s.settings.Generation) {
		s.settings = settings
	}
}
func (a *app) applySnapshot(name string, msg protocol.Message, refresh bool) {
	s := a.servers[name]
	if !refresh {
		s.settings = nil
		s.refreshSeq++
		s.refreshing, s.refreshQueued = false, false
		s.commands = map[string]model.CommandRecord{}
		s.versions = map[string]uint64{}
	}
	for _, rec := range msg.Commands {
		if !refresh || s.versions[rec.ID] <= msg.Revision {
			s.commands[rec.ID] = rec
			s.versions[rec.ID] = msg.Revision
		}
	}
	if !refresh || s.connectionRevision <= msg.Revision {
		s.connections = msg.Connections
		s.connectionRevision = msg.Revision
	}
	if !refresh || s.revision <= msg.Revision {
		s.paused = msg.Paused
		s.rules = msg.PolicyRules
	}
	if msg.Revision > s.revision || !refresh {
		s.revision = msg.Revision
	}
	a.applySettings(s, msg.RuntimeSettings)
}
func (a *app) apply(name string, msg protocol.Message) tea.Cmd {
	s := a.servers[name]
	if s == nil {
		return nil
	}
	switch msg.Type {
	case "stream.error":
		s.alive = false
		s.healthy = false
		s.status = msg.Error
		return nil
	case "stream.reconnecting":
		s.alive = false
		s.healthy = false
		s.status = "reconnecting"
		return nil
	case "stream.connected":
		s.alive = true
		s.healthy = true
		s.status = ""
		return nil
	case "heartbeat":
		return nil
	case "snapshot":
		a.applySnapshot(name, msg, false)
		s.alive = true
		s.healthy = true
		s.status = ""
		return nil
	}
	var recovery tea.Cmd
	if msg.Revision > 0 {
		if s.revision > 0 && msg.Revision != s.revision+1 {
			s.healthy = false
			s.status = "event gap; refreshing"
			recovery = a.refresh(name)
		}
		s.revision = msg.Revision
	}
	a.applySettings(s, msg.RuntimeSettings)
	switch msg.Type {
	case "daemon.paused":
		s.paused = msg.Paused
	case "config.reloaded", "connection.updated":
		s.connectionRevision = msg.Revision
		recovery = a.refresh(name)
	case "config.reload_failed", "ui.error":
		s.status = msg.Error
	default:
		if msg.Record != nil {
			rec := *msg.Record
			old, exists := s.commands[rec.ID]
			s.commands[rec.ID] = rec
			s.versions[rec.ID] = msg.Revision
			if rec.Status == model.StatusPendingApproval && (!exists || old.Status != model.StatusPendingApproval) {
				if a.ui.FocusPending && (a.scope == "" || a.scope == name) && a.confirm == nil {
					a.page = pageReview
					a.filter = ""
					a.selectedID = resourceID{name, rec.ID}
				}
				if a.ui.BellOnPending {
					return tea.Batch(recovery, func() tea.Msg { fmt.Fprint(os.Stderr, "\a"); return nil })
				}
			}
		}
	}
	return recovery
}
func (a *app) activeServer() (string, *serverState) {
	if a.scope != "" {
		return a.scope, a.servers[a.scope]
	}
	if a.page == pagePolicy {
		return a.selectedPolicyServer()
	}
	if len(a.order) == 1 {
		return a.order[0], a.servers[a.order[0]]
	}
	a.message = "Select a server with [ / ] first"
	return "", nil
}
func (a *app) cycleServer(delta int) {
	names := append([]string{""}, a.order...)
	i := 0
	for j, name := range names {
		if name == a.scope {
			i = j
		}
	}
	a.scope = names[(i+delta+len(names))%len(names)]
	a.selected = 0
	a.selectedID = resourceID{}
	a.detail = false
	a.viewport.GotoTop()
}
func (a *app) handleKey(msg tea.KeyMsg) tea.Cmd {
	if a.confirm != nil {
		return a.handleConfirmKey(msg)
	}
	if a.filtering {
		return a.handleFilterKey(msg)
	}
	switch msg.String() {
	case "ctrl+c", "q":
		return tea.Quit
	case "esc":
		if a.help || a.detail {
			a.help = false
			a.detail = false
		} else {
			a.filter = ""
		}
		a.viewport.GotoTop()
	case "[":
		a.cycleServer(-1)
	case "]":
		a.cycleServer(1)
	case "1", "2", "3", "4", "5":
		a.page = page(msg.String()[0] - '0')
		a.selected = 0
		a.selectedID = resourceID{}
		a.detail = false
		a.help = false
		a.viewport.GotoTop()
		a.revealPolicySelection()
	case "j", "down":
		a.selected++
		a.clampSelection()
		a.rememberSelection()
		a.revealPolicySelection()
	case "k", "up":
		a.selected--
		a.clampSelection()
		a.rememberSelection()
		a.revealPolicySelection()
	case "g", "home":
		a.selected = 0
		a.rememberSelection()
		a.viewport.GotoTop()
		a.revealPolicySelection()
	case "G", "end":
		a.selected = a.itemCount() - 1
		a.clampSelection()
		a.rememberSelection()
		a.viewport.SetContent(a.content())
		a.viewport.GotoBottom()
		a.revealPolicySelection()
	case "pgup", "ctrl+u":
		a.viewport.SetContent(a.content())
		a.viewport.HalfViewUp()
	case "pgdown", "ctrl+d":
		a.viewport.SetContent(a.content())
		a.viewport.HalfViewDown()
	case "enter":
		if a.page <= pageConnections {
			a.detail = !a.detail
			a.viewport.GotoTop()
		}
	case "?":
		a.help = !a.help
		a.viewport.GotoTop()
	case "/":
		if a.page <= pageActivity {
			a.filtering = true
			a.filterDraft = a.filter
		}
	case "a", "r":
		if a.page == pageReview && !a.busy {
			decision := "approve"
			if msg.String() == "r" {
				decision = "reject"
			}
			return a.decide(decision)
		}
	case "x":
		if a.page <= pageActivity && !a.busy {
			a.confirmCancel()
		}
	case "p":
		if !a.busy {
			name, s := a.activeServer()
			if s != nil {
				return a.startRequest([]string{name}, protocol.Message{Type: "daemon.pause", Paused: !s.paused})
			}
		}
	case "m":
		if !a.busy {
			name, s := a.activeServer()
			if s != nil {
				if !s.healthy {
					a.message = "Server " + name + " is offline; wait for fresh state"
					return nil
				}
				if s.settings == nil {
					a.message = "Waiting for server policy"
					return nil
				}
				mode := nextMode(s.mode())
				a.confirm = &confirmation{title: "Switch execution mode?", body: fmt.Sprintf("Server: %s\n%s → %s\n\nBlock rules always apply.\n\n[Enter] Switch mode    [Esc] Back", name, s.mode(), mode), action: "mode change", targets: []string{name}, payload: protocol.Message{Type: "policy.set_mode", Mode: mode}}
			}
		}
	case "!":
		if !a.busy {
			name, s := a.activeServer()
			if s != nil {
				a.confirmStop([]string{name})
			}
		}
	case "E":
		if !a.busy {
			a.confirmStop(append([]string(nil), a.order...))
		}
	case "d":
		if a.page == pageConnections && !a.busy {
			return a.closeSelectedConnection()
		}
	case "D":
		if a.page == pageConnections && !a.busy {
			name, s := a.activeServer()
			if s != nil {
				a.confirm = &confirmation{title: "Close idle connections?", body: "Server: " + name + "\nActive sessions continue.\n\n[Enter] Close idle connections    [Esc] Back", action: "close idle connections", targets: []string{name}, payload: protocol.Message{Type: "connections.close_idle"}}
			}
		}
	}
	return nil
}
func (a *app) handleFilterKey(msg tea.KeyMsg) tea.Cmd {
	switch msg.String() {
	case "enter":
		a.filtering = false
		a.filter = strings.TrimSpace(a.filterDraft)
	case "esc":
		a.filtering = false
		a.filterDraft = a.filter
	case "backspace", "ctrl+h":
		if len(a.filterDraft) > 0 {
			_, size := utf8.DecodeLastRuneInString(a.filterDraft)
			a.filterDraft = a.filterDraft[:len(a.filterDraft)-size]
		}
	case "ctrl+u":
		a.filterDraft = ""
	default:
		for _, r := range msg.Runes {
			if unicode.IsPrint(r) {
				a.filterDraft += string(r)
			}
		}
	}
	a.selected = 0
	a.selectedID = resourceID{}
	return nil
}
func (a *app) handleConfirmKey(msg tea.KeyMsg) tea.Cmd {
	if a.confirm.sending {
		if msg.String() == "ctrl+c" {
			return tea.Quit
		}
		return nil
	}
	switch msg.String() {
	case "esc", "q", "n":
		a.confirm = nil
	case "enter":
		if !a.busy && len(a.confirm.targets) > 0 {
			a.confirm.sending = true
			return a.startRequest(a.confirm.targets, a.confirm.payload)
		}
	}
	return nil
}
func (a *app) decide(decision string) tea.Cmd {
	rec, ok := a.selectedCommand()
	if !ok {
		a.message = "No command selected"
		return nil
	}
	s := a.servers[rec.server]
	if !s.healthy {
		a.message = "Server " + rec.server + " is offline; wait for fresh state"
		return nil
	}
	if rec.Status != model.StatusPendingApproval {
		a.message = "Command is no longer pending"
		return nil
	}
	req := protocol.Message{Type: "approval.decide", ID: rec.ID, Decision: decision}
	confirm := false
	if decision == "approve" {
		if s.settings == nil {
			a.message = "Waiting for server policy"
			return nil
		}
		for _, risk := range s.settings.ConfirmRisks {
			if risk == string(rec.Risk) {
				confirm = true
			}
		}
	}
	if confirm {
		a.confirm = &confirmation{title: "APPROVE COMMAND?", body: fmt.Sprintf("Server: %s\nHost: %s  User: %s\nID: %s\nRisk: %s\n\n%s\n\n[Enter] Approve exact command    [Esc] Back", safeText(rec.server), safeText(rec.Host), safeText(rec.RemoteUser), safeText(rec.ID), rec.Risk, wrapText(safeText(displayCommand(rec.CommandRecord)), dialogWidth(a.width)-6)), action: "approve", targets: []string{rec.server}, payload: req}
		return nil
	}
	return a.startRequest([]string{rec.server}, req)
}
func (a *app) confirmCancel() {
	rec, ok := a.selectedCommand()
	if !ok || !rec.Status.Cancellable() {
		a.message = "No cancellable command selected"
		return
	}
	a.confirm = &confirmation{title: "Cancel command?", body: fmt.Sprintf("Server: %s\nHost: %s\nID: %s\n\n%s\n\n[Enter] Cancel command    [Esc] Back", safeText(rec.server), safeText(rec.Host), safeText(rec.ID), wrapText(safeText(displayCommand(rec.CommandRecord)), dialogWidth(a.width)-6)), action: "cancel", targets: []string{rec.server}, payload: protocol.Message{Type: "command.cancel", ID: rec.ID}}
}
func (a *app) confirmStop(names []string) {
	a.confirm = &confirmation{title: "Emergency stop?", body: "Servers: " + strings.Join(names, ", ") + "\n\nPause new work and cancel pending/queued tasks. Running tasks continue; cancel them individually.\n\n[Enter] Emergency stop    [Esc] Back", action: "emergency stop", targets: names, payload: protocol.Message{Type: "daemon.emergency_stop"}}
}
func (a *app) closeSelectedConnection() tea.Cmd {
	rows := a.visibleConnections()
	if len(rows) == 0 {
		return nil
	}
	a.clampSelection()
	r := rows[a.selected]
	if r.OpenSessions > 0 {
		a.message = "Connection has active sessions; cancel tasks first"
		return nil
	}
	return a.startRequest([]string{r.server}, protocol.Message{Type: "connections.close_host", Host: r.Host})
}
func (a app) visibleCommands() []commandRow {
	var rows []commandRow
	for _, name := range a.order {
		if a.scope != "" && a.scope != name {
			continue
		}
		for _, rec := range a.servers[name].commands {
			if a.page == pageReview && rec.Status != model.StatusPendingApproval {
				continue
			}
			row := commandRow{name, rec}
			if !matchesFilter(row, a.filter) {
				continue
			}
			rows = append(rows, row)
		}
	}
	sort.Slice(rows, func(i, j int) bool {
		x, y := rows[i], rows[j]
		if a.page == pageReview && riskRank(x.Risk) != riskRank(y.Risk) {
			return riskRank(x.Risk) > riskRank(y.Risk)
		}
		if !x.CreatedAt.Equal(y.CreatedAt) {
			if a.page == pageReview {
				return x.CreatedAt.Before(y.CreatedAt)
			}
			return x.CreatedAt.After(y.CreatedAt)
		}
		if x.server != y.server {
			return x.server < y.server
		}
		return x.ID < y.ID
	})
	return rows
}
func matchesFilter(rec commandRow, filter string) bool {
	filter = strings.ToLower(strings.TrimSpace(filter))
	if filter == "" {
		return true
	}
	return strings.Contains(strings.ToLower(strings.Join([]string{rec.server, rec.ID, rec.Host, rec.RemoteUser, rec.Source, rec.ClientCWD, rec.Command, rec.DisplayCommand, string(rec.Status), string(rec.Risk), rec.PolicyRule}, "\n")), filter)
}
func (a app) visibleConnections() []connectionRow {
	var rows []connectionRow
	for _, name := range a.order {
		if a.scope != "" && a.scope != name {
			continue
		}
		for _, r := range a.servers[name].connections {
			rows = append(rows, connectionRow{name, r})
		}
	}
	return rows
}
func (a app) visiblePolicyServers() []string {
	var names []string
	for _, name := range a.order {
		if a.scope == "" || a.scope == name {
			names = append(names, name)
		}
	}
	return names
}
func (a app) selectedPolicyServer() (string, *serverState) {
	names := a.visiblePolicyServers()
	if len(names) == 0 {
		return "", nil
	}
	name := names[min(max(0, a.selected), len(names)-1)]
	return name, a.servers[name]
}
func (a *app) revealPolicySelection() {
	if a.page != pagePolicy || a.help {
		return
	}
	a.viewport.SetContent(a.content())
	row := strings.Count(a.healthNote(), "\n") + 3 + a.selected
	a.viewport.SetYOffset(max(0, row-a.viewport.Height+1))
}
func (a *app) selectedCommand() (commandRow, bool) {
	rows := a.visibleCommands()
	if len(rows) == 0 {
		return commandRow{}, false
	}
	a.restoreSelection()
	return rows[a.selected], true
}
func (a app) itemCount() int {
	if a.page == pageConnections {
		return len(a.visibleConnections())
	}
	if a.page == pagePolicy {
		return len(a.visiblePolicyServers())
	}
	return len(a.visibleCommands())
}
func (a *app) clampSelection() {
	if a.selected >= a.itemCount() {
		a.selected = a.itemCount() - 1
	}
	if a.selected < 0 {
		a.selected = 0
	}
}
func (a *app) rememberSelection() {
	a.clampSelection()
	if a.itemCount() == 0 {
		a.selectedID = resourceID{}
		return
	}
	if a.page == pageConnections {
		a.selectedID = a.visibleConnections()[a.selected].key()
	} else if a.page == pagePolicy {
		a.selectedID = resourceID{server: a.visiblePolicyServers()[a.selected]}
	} else {
		a.selectedID = a.visibleCommands()[a.selected].key()
	}
}
func (a *app) restoreSelection() {
	if a.page == pageConnections {
		for i, r := range a.visibleConnections() {
			if r.key() == a.selectedID {
				a.selected = i
				return
			}
		}
	} else if a.page == pagePolicy {
		for i, name := range a.visiblePolicyServers() {
			if (resourceID{server: name}) == a.selectedID {
				a.selected = i
				return
			}
		}
	} else {
		for i, r := range a.visibleCommands() {
			if r.key() == a.selectedID {
				a.selected = i
				return
			}
		}
	}
	a.clampSelection()
	a.rememberSelection()
}
