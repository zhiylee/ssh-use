package tui

import (
	"github.com/charmbracelet/x/ansi"
	"github.com/zhiylee/ssh-use/internal/config"
	"github.com/zhiylee/ssh-use/internal/model"
	"regexp"
	"strings"
)

func nextMode(mode string) string {
	switch mode {
	case config.ModeSensitive:
		return config.ModeApproval
	case config.ModeApproval:
		return config.ModeAuto
	default:
		return config.ModeSensitive
	}
}

func rowWithWidths(widths []int, cols ...string) string {
	var b strings.Builder
	for i, col := range cols {
		if i >= len(widths) {
			break
		}
		b.WriteString(pad(truncate(col, widths[i]), widths[i]))
		if i < len(cols)-1 {
			b.WriteByte(' ')
		}
	}
	b.WriteByte('\n')
	return b.String()
}

func compactStatus(status model.Status) string {
	if status == model.StatusPendingApproval {
		return "PENDING"
	}
	return string(status)
}

func riskRank(risk model.Risk) int {
	switch risk {
	case model.RiskCritical:
		return 4
	case model.RiskHigh:
		return 3
	case model.RiskMedium:
		return 2
	case model.RiskLow:
		return 1
	default:
		return 0
	}
}

func shortID(id string) string {
	if len(id) <= 8 {
		return id
	}
	return id[len(id)-8:]
}

func truncate(s string, maxLen int) string {
	s = strings.NewReplacer("\n", " ", "\r", " ", "\t", " ").Replace(s)
	if maxLen <= 0 {
		return ""
	}
	if ansi.StringWidth(s) <= maxLen {
		return s
	}
	if maxLen <= 3 {
		return ansi.Truncate(s, maxLen, "")
	}
	return ansi.Truncate(s, maxLen, "...")
}

func pad(s string, width int) string {
	visible := ansi.StringWidth(s)
	if visible >= width {
		return s
	}
	return s + strings.Repeat(" ", width-visible)
}

func commandTableWidths(width int) []int {
	return fitWidths(width, []int{1, 12, 13, 8, 16, 14, 8, 60}, []int{1, 4, 5, 4, 5, 3, 3, 4}, []int{7, 5, 4, 1, 2, 6, 3, 0})
}

func connectionTableWidths(width int) []int {
	return fitWidths(width, []int{1, 12, 18, 12, 12, 6, 64}, []int{1, 4, 5, 6, 4, 3, 5}, []int{6, 2, 1, 3, 4, 5, 0})
}

func policyTableWidths(width int) []int {
	return fitWidths(width, []int{22, 10, 10, 9, 90}, []int{6, 4, 4, 4, 8}, []int{4, 0, 1, 3, 2})
}

func policyServerTableWidths(width int) []int {
	return fitWidths(width, []int{1, 24, 12, 10, 6}, []int{1, 8, 7, 8, 6}, []int{1, 2, 3, 4, 0})
}

func fitWidths(width int, preferred, minimum, shrinkOrder []int) []int {
	widths := append([]int(nil), preferred...)
	if width <= 0 {
		return widths
	}
	available := max(len(widths), width-(len(widths)-1))
	current := 0
	for _, columnWidth := range widths {
		current += columnWidth
	}
	if current < available {
		widths[len(widths)-1] += available - current
		return widths
	}
	for current > available {
		shrunk := false
		for _, idx := range shrinkOrder {
			if widths[idx] > minimum[idx] {
				widths[idx]--
				current--
				shrunk = true
				break
			}
		}
		if !shrunk {
			break
		}
	}
	return widths
}

func safeText(s string) string {
	s = controlSequencePattern.ReplaceAllStringFunc(s, func(match string) string {
		if match == "\n" || match == "\t" {
			return match
		}
		return ""
	})
	return strings.Map(func(r rune) rune {
		if r >= 0x80 && r <= 0x9f {
			return -1
		}
		return r
	}, s)
}

var controlSequencePattern = regexp.MustCompile(`\x1b(?:\[[0-?]*[ -/]*[@-~]|\][^\x07\x1b]*(?:\x07|\x1b\\)?|.)|[\x00-\x08\x0b-\x1f\x7f]`)

func wrapText(s string, width int) string {
	if width <= 1 {
		return truncate(s, max(1, width))
	}
	return ansi.Hardwrap(s, width, true)
}

func displayCommand(rec model.CommandRecord) string {
	if strings.TrimSpace(rec.DisplayCommand) != "" {
		return rec.DisplayCommand
	}
	return rec.Command
}

func dialogWidth(width int) int {
	return max(28, min(width-8, 76))
}

func healthLabel(healthy bool, s styles) string {
	if healthy {
		return s.ok.Render("LIVE")
	}
	return s.danger.Render("STALE")
}

func yesNo(value bool) string {
	if value {
		return "YES"
	}
	return "NO"
}

func tail(s string, lines int) string {
	if s == "" {
		return ""
	}
	parts := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(parts) <= lines {
		return strings.Join(parts, "\n")
	}
	return strings.Join(parts[len(parts)-lines:], "\n")
}

func emptyDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "-"
	}
	return s
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}
