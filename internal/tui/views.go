package tui

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/zhiylee/ssh-use/internal/model"
	"github.com/zhiylee/ssh-use/internal/paths"
)

func (a app) header() string {
	live, pending, running := 0, 0, 0
	for _, name := range a.order {
		if a.servers[name].healthy {
			live++
		}
		for _, rec := range a.servers[name].commands {
			if rec.Status == model.StatusPendingApproval {
				pending++
			}
			if rec.Status == model.StatusRunning {
				running++
			}
		}
	}
	scope := "All servers"
	if a.scope != "" {
		scope = a.scope
	}
	line := fmt.Sprintf("ssh-use   %s   Live %d/%d   Review %d   Running %d", scope, live, len(a.order), pending, running)
	var states []string
	for _, name := range a.order {
		s := a.servers[name]
		text := name + " " + s.label()
		if name == a.scope {
			text = "[" + text + "]"
		}
		if s.healthy {
			text = a.styles.ok.Render(text)
		} else {
			text = a.styles.warn.Render(text)
		}
		states = append(states, text)
	}
	tabs := []string{"1 Review", "2 Activity", "3 Connections", "4 Policy", "5 Settings"}
	if a.width < 78 {
		tabs = []string{"1 Review", "2 Activity", "3 SSH", "4 Policy", "5 More"}
	}
	for i, t := range tabs {
		if page(i+1) == a.page {
			tabs[i] = a.styles.tabActive.Render(t)
		} else {
			tabs[i] = a.styles.tab.Render(t)
		}
	}
	return a.styles.header.Width(max(1, a.width)).Render(truncate(line, max(1, a.width-2))) + "\n" + truncate(strings.Join(states, "   "), a.width) + "\n" + truncate(strings.Join(tabs, " "), a.width)
}
func (a app) footer() string {
	hint := "[ / ] server filter  p pause  m mode  ! stop server  E stop all  ? help  q quit"
	if a.page == pageReview {
		hint = "a approve  r reject  x cancel  Enter details  / search  [ / ] server  ? help  q quit"
	}
	if a.page == pageConnections {
		hint = "d disconnect idle  D close idle on server  [ / ] server  Enter details  q quit"
	}
	if a.page == pagePolicy {
		hint = "j/k server  m mode  p pause  [/] filter  ! stop  ? help  q quit"
	}
	message := a.message
	if a.filtering {
		message = "Filter: " + a.filterDraft + "  • Enter apply  Esc cancel"
	} else if a.filter != "" {
		message = "Filter: " + a.filter + "  • " + message
	}
	return a.styles.footer.Width(max(1, a.width)).Render(truncate(safeText(message), max(1, a.width-2)) + "\n" + truncate(hint, max(1, a.width-2)))
}
func (a app) healthNote() string {
	var offline []string
	for _, name := range a.order {
		if (a.scope == "" || a.scope == name) && !a.servers[name].healthy {
			offline = append(offline, name)
		}
	}
	if len(offline) == 0 {
		return ""
	}
	return a.styles.warn.Render(wrapText("Partial view — waiting for fresh state from: "+strings.Join(offline, ", "), max(20, a.width-2))) + "\n\n"
}
func (a app) content() string {
	if a.confirm != nil {
		body := a.confirm.body
		if a.confirm.sending {
			body += "\n\nWorking… Ctrl+C closes the console; accepted work continues."
		}
		dialog := a.styles.dialog.Width(dialogWidth(a.width)).Render(a.styles.title.Render(a.confirm.title) + "\n\n" + wrapText(safeText(body), dialogWidth(a.width)-6))
		return strings.Repeat("\n", max(0, (a.viewport.Height-lipgloss.Height(dialog))/3)) + lipgloss.NewStyle().MarginLeft(max(0, (a.width-lipgloss.Width(dialog))/2)).Render(dialog)
	}
	if a.help {
		return a.helpView()
	}
	if a.detail {
		if a.page <= pageActivity {
			if rec, ok := a.selectedCommand(); ok {
				return commandDetail(rec, a.styles, max(24, a.width-4))
			}
		}
		if a.page == pageConnections {
			return a.connectionDetail()
		}
	}
	note := a.healthNote()
	switch a.page {
	case pageReview:
		rows := a.visibleCommands()
		if len(rows) == 0 {
			return note + a.emptyState("Review queue is clear", "No known commands match this view. New approvals appear automatically.")
		}
		if a.safe || a.width < 130 || a.height < 32 {
			return note + a.commandTable("Pending Review", rows, a.width)
		}
		leftWidth := a.width*3/5 - 2
		rightWidth := a.width - leftWidth - 2
		idx := min(max(0, a.selected), len(rows)-1)
		return note + lipgloss.JoinHorizontal(lipgloss.Top, lipgloss.NewStyle().Width(leftWidth).Render(a.commandTable("Pending Review", rows, leftWidth)), " ", commandDetail(rows[idx], a.styles, rightWidth))
	case pageActivity:
		return note + a.commandTable("Activity", a.visibleCommands(), a.width)
	case pageConnections:
		return note + a.connectionsView()
	case pagePolicy:
		return note + a.policyView()
	case pageSettings:
		return a.settingsView()
	}
	return ""
}
func (a app) emptyState(title, body string) string {
	return a.styles.panel.Width(max(20, min(a.width-6, 72))).Render(a.styles.title.Render(title) + "\n\n" + wrapText(body, max(16, min(a.width-12, 66))))
}
func (a app) commandTable(title string, rows []commandRow, width int) string {
	var b strings.Builder
	b.WriteString(a.styles.title.Render(title) + "\n\n")
	widths := commandTableWidths(width)
	b.WriteString(rowWithWidths(widths, "", "SERVER", "STATUS", "RISK", "HOST", "SOURCE", "AGE", "COMMAND"))
	if len(rows) == 0 {
		b.WriteString("\nNo matching commands.\n")
	}
	for i, rec := range rows {
		marker := " "
		if i == a.selected {
			marker = a.styles.selected.Render(">")
		}
		age := "-"
		if !rec.CreatedAt.IsZero() {
			age = time.Since(rec.CreatedAt).Round(time.Second).String()
		}
		b.WriteString(rowWithWidths(widths, marker, safeText(rec.server), a.styles.status(string(rec.Status)).Render(compactStatus(rec.Status)), a.styles.risk(rec.Risk).Render(strings.ToUpper(string(rec.Risk))), safeText(rec.Host), safeText(rec.Source), age, safeText(displayCommand(rec.CommandRecord))))
	}
	return b.String()
}
func (a app) connectionsView() string {
	var b strings.Builder
	b.WriteString(a.styles.title.Render("Connections") + "\n\n")
	widths := connectionTableWidths(a.width)
	b.WriteString(rowWithWidths(widths, "", "SERVER", "HOST", "STATUS", "USER", "SESS", "LAST COMMAND"))
	for i, r := range a.visibleConnections() {
		marker := " "
		if i == a.selected {
			marker = a.styles.selected.Render(">")
		}
		b.WriteString(rowWithWidths(widths, marker, safeText(r.server), safeText(r.Host), a.styles.status(r.Status).Render(safeText(r.Status)), safeText(r.User), fmt.Sprint(r.OpenSessions), safeText(r.LastCommand)))
	}
	return b.String()
}
func (a app) connectionDetail() string {
	rows := a.visibleConnections()
	if len(rows) == 0 {
		return a.emptyState("No connection selected", "Press Esc to return.")
	}
	r := rows[min(max(0, a.selected), len(rows)-1)]
	text := fmt.Sprintf("Server: %s\nHost: %s\nAddress: %s\nUser: %s\nStatus: %s\nOpen sessions: %d\n\nLast command:\n%s\n\n[Esc/Enter] Back    d disconnect when idle", safeText(r.server), safeText(r.Host), safeText(r.Addr), safeText(r.User), safeText(r.Status), r.OpenSessions, safeText(r.LastCommand))
	return a.styles.panel.Width(max(20, min(a.width-6, 90))).Render(a.styles.title.Render("Connection Detail") + "\n\n" + wrapText(text, max(18, min(a.width-12, 84))))
}
func (a app) policyView() string {
	var b strings.Builder
	b.WriteString(a.styles.title.Render("Policy") + "\n\n")
	selectedName, selected := a.selectedPolicyServer()
	if selected == nil {
		return b.String() + "No servers configured.\n"
	}
	widths := policyServerTableWidths(a.width)
	b.WriteString(rowWithWidths(widths, "", "SERVER", "STATUS", "MODE", "PAUSED"))
	for _, name := range a.visiblePolicyServers() {
		s := a.servers[name]
		marker := " "
		if name == selectedName {
			marker = a.styles.selected.Render(">")
		}
		b.WriteString(rowWithWidths(widths, marker, safeText(name), s.label(), a.styles.mode(s.mode()).Render(strings.ToUpper(s.mode())), yesNo(s.paused)))
	}
	b.WriteString("\n" + a.styles.section.Render(wrapText("Selected server: "+safeText(selectedName), max(1, a.width))) + "\n")
	if selected.settings != nil {
		b.WriteString(wrapText("Default "+selected.settings.PolicyDefaultAction+fmt.Sprintf("  Built-in rules %t", selected.settings.BuiltinRules), max(1, a.width)) + "\n")
	} else {
		b.WriteString("Waiting for server policy.\n")
	}
	b.WriteString("\n")
	widths = policyTableWidths(a.width)
	b.WriteString(rowWithWidths(widths, "RULE", "ACTION", "RISK", "MATCHES", "PATTERNS"))
	for _, rule := range selected.rules {
		b.WriteString(rowWithWidths(widths, safeText(rule.Name), strings.ToUpper(string(rule.Action)), a.styles.risk(rule.Risk).Render(strings.ToUpper(string(rule.Risk))), fmt.Sprint(rule.Matches), safeText(strings.Join(rule.Patterns, "; "))))
	}
	return b.String()
}
func (a app) settingsView() string {
	var b strings.Builder
	b.WriteString(a.styles.title.Render("Settings & Servers") + "\n\n")
	b.WriteString(fmt.Sprintf("Theme %s   Safe layout %s   Bell %s\n", a.ui.Theme, yesNo(a.safe), yesNo(a.ui.BellOnPending)))
	b.WriteString("Registry: " + safeText(paths.ServersPath()) + "\n\n")
	for _, name := range a.order {
		s := a.servers[name]
		b.WriteString(a.styles.section.Render(name) + "  " + s.label() + "\n")
		b.WriteString(wrapText("Endpoint: "+safeText(s.backend.Endpoint()), max(20, a.width-2)) + "\n")
		b.WriteString(fmt.Sprintf("Mode %s   Paused %s   Tasks %d\n", s.mode(), yesNo(s.paused), len(s.commands)))
		if s.settings != nil {
			b.WriteString(fmt.Sprintf("Audit: %s • %d days • redaction %t\n", s.settings.AuditStoreOutput, s.settings.AuditRetentionDays, s.settings.RedactSecrets))
		}
		if s.status != "" {
			b.WriteString(wrapText("Status: "+safeText(s.status), max(20, a.width-2)) + "\n")
		}
		if s.lastAction != "" {
			b.WriteString(wrapText("Last action: "+safeText(s.lastAction), max(20, a.width-2)) + "\n")
		}
		b.WriteString("\n")
	}
	return b.String()
}
func (a app) helpView() string {
	return a.styles.title.Render("Keyboard Help") + "\n\n" + wrapText("1–5 pages • j/k move • Enter details • PgUp/PgDn scroll\n[ / ] filter by server; other connections remain active\n/ search • Esc clear filter / close details\nReview: a approve • r reject • x cancel selected task\nPolicy: j/k or ↑/↓ select server • m change mode • p pause/resume\nControls: p pause selected server • m mode • ! emergency stop selected server\nE emergency stop ALL configured servers; each result is shown separately\nConnections: d disconnect selected idle connection • D close idle on selected server\n? help • q quit\n\nApprovals and cancellations always use the selected task's server. Running tasks survive console disconnection.", max(20, a.width-2))
}
