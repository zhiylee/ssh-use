package tui

import (
	"fmt"
	"strings"
	"time"
)

func commandDetail(rec commandRow, s styles, width int) string {
	innerWidth := max(18, min(width-8, 100))
	stdout := safeText(tail(rec.Stdout, 12))
	stderr := safeText(tail(rec.Stderr, 12))
	exitCode := "-"
	if rec.RemoteExitCode != nil {
		exitCode = fmt.Sprint(*rec.RemoteExitCode)
	}
	duration := "-"
	if rec.DurationMS > 0 {
		duration = (time.Duration(rec.DurationMS) * time.Millisecond).Round(time.Millisecond).String()
	}
	lines := []string{
		s.title.Render("Command Detail"), "",
		"Server: " + safeText(rec.server),
		"ID: " + safeText(rec.ID),
		"Target: " + safeText(rec.Host) + "  •  User: " + emptyDash(safeText(rec.RemoteUser)),
		"Source: " + emptyDash(safeText(rec.Source)),
		"Workspace: " + emptyDash(safeText(rec.ClientCWD)),
		"Status: " + s.status(string(rec.Status)).Render(string(rec.Status)) + "  •  Risk: " + s.risk(rec.Risk).Render(strings.ToUpper(string(rec.Risk))),
		"Exit: " + exitCode + "  •  Duration: " + duration,
		"Policy: " + emptyDash(safeText(rec.PolicyRule)) + "  •  Action: " + emptyDash(string(rec.PolicyAction)),
		"Matched: " + emptyDash(safeText(rec.MatchedPattern)),
		"Reason: " + emptyDash(safeText(rec.PolicyReason)),
	}
	if rec.Error != "" || rec.SSHUseErrorCode != "" {
		lines = append(lines, "Error: "+emptyDash(safeText(rec.SSHUseErrorCode))+" "+safeText(rec.Error))
	}
	lines = append(lines, "", s.section.Render("Command"), wrapText(safeText(displayCommand(rec.CommandRecord)), innerWidth))
	stdoutTitle := "stdout tail"
	if rec.StdoutTruncated {
		stdoutTitle += " • truncated"
	}
	stderrTitle := "stderr tail"
	if rec.StderrTruncated {
		stderrTitle += " • truncated"
	}
	lines = append(lines, "", s.section.Render(stdoutTitle), wrapText(emptyDash(stdout), innerWidth), "", s.section.Render(stderrTitle), wrapText(emptyDash(stderr), innerWidth), "", "[Esc/Enter] Back    PgUp/PgDn scroll")
	return s.panel.Width(max(20, min(width-4, 106))).Render(wrapText(strings.Join(lines, "\n"), innerWidth))
}
