package main

import (
	"os"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/charmbracelet/x/ansi"
)

// SGR sequences. Colors come from the terminal's palette.
const (
	reset     = "\x1b[0m"
	bold      = "\x1b[1m"
	faint     = "\x1b[2m"
	normal    = "\x1b[22m" // neither bold nor faint
	success   = "\x1b[32m"
	warning   = "\x1b[33m"
	accent    = "\x1b[36m"
	defaultFG = "\x1b[39m"
	selected  = "\x1b[48;5;237m"
)

const (
	cursor  = "▏"
	maxRows = 12
)

func (m *picker) View() string {
	s := m.activeSearch()
	rows := m.rows()
	divider := faint + strings.Repeat("─", m.width) + reset
	lines := []string{m.inputLine(), divider}
	var keys []string
	if len(rows) == 0 {
		lines = append(lines, m.emptyMessage())
	} else {
		keys = append(keys, hint("↑↓", "Move"))
		lines = append(lines, m.visibleRows(rows)...)
		lines = append(lines, divider)
		switch {
		case s.index < 0:
			lines = append(lines, "Selection removed. Choose another.")
		case m.ownerMode:
			keys = append(keys, hint("Tab", "Select"))
		default:
			line, enter := preview(rows[s.index], m.width)
			lines = append(lines, line)
			if enter != "" {
				keys = append(keys, enter)
			}
		}
		if s.err != nil {
			lines = append(lines, errorText(s.err))
		}
	}
	if !m.ownerMode && s.query == "" {
		keys = append(keys, hint("⌫", "Back"))
	}
	keys = append(keys, hint("Esc", "Cancel"))
	lines = append(lines, strings.Join(keys, faint+" · "+reset))
	for i, line := range lines {
		lines[i] = ansi.Truncate(line, m.width, "")
	}
	return strings.Join(lines, "\n")
}

// inputLine renders the label of the list and the query, or a placeholder.
func (m *picker) inputLine() string {
	label, placeholder := m.owner, "Search repositories"
	if m.ownerMode {
		label, placeholder = "Owner", "Search or type an owner"
	}
	input := cursor + faint + placeholder + reset
	if query := m.activeSearch().query; query != "" {
		input = query + cursor
	}
	return accent + label + " ›" + reset + " " + input
}

// visibleRows renders the rows that fit the terminal, scrolled to keep the
// selection in view.
func (m *picker) visibleRows(rows []candidate) []string {
	s := m.activeSearch()
	// The input line, two dividers, the preview line, and the key hints take
	// five lines, and an error one more.
	reserved := 5
	if s.err != nil {
		reserved++
	}
	count := max(1, min(maxRows, m.height-reserved))
	start := max(0, s.index-count+1)
	end := min(len(rows), start+count)
	lines := make([]string, 0, end-start)
	for i := start; i < end; i++ {
		lines = append(lines, renderRow(rows[i], s.query, i == s.index, m.width))
	}
	return lines
}

// emptyMessage explains why the active list has no rows.
func (m *picker) emptyMessage() string {
	s := m.activeSearch()
	switch {
	case s.err != nil:
		return errorText(s.err)
	case s.loading && m.ownerMode:
		return "Loading owners…"
	case s.loading:
		return "Loading " + m.owner + " repositories…"
	case len(s.items) == 0 && !m.ownerMode:
		return "No repositories for " + m.owner
	default:
		return "No matches"
	}
}

// errorText returns the message of err on one line, without terminal escapes
// or control characters.
func errorText(err error) string {
	message := strings.Join(strings.Fields(ansi.Strip(err.Error())), " ")
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, message)
}

// renderRow renders one candidate. The selected row is highlighted across
// the full width.
func renderRow(row candidate, query string, current bool, width int) string {
	label := highlight(row.name, query)
	// Reset only the foreground, so a selected row keeps its background.
	switch row.state {
	case cloned:
		label += "  " + success + "✓ cloned" + defaultFG
	case conflict:
		label += "  " + warning + "! conflict" + defaultFG
	}
	if !current {
		return "  " + label
	}
	padding := strings.Repeat(" ", max(0, width-2-ansi.StringWidth(label)))
	return selected + accent + "› " + defaultFG + label + padding + reset
}

// highlight makes the first match of query in name bold, ignoring case.
func highlight(name, query string) string {
	if query == "" {
		return name
	}
	// GitHub names contain only ASCII characters, so offsets in the lowercase
	// name are offsets in name. Lowercasing can change the length of query.
	folded := strings.ToLower(query)
	i := strings.Index(strings.ToLower(name), folded)
	if i < 0 {
		return name
	}
	end := i + len(folded)
	return name[:i] + bold + name[i:end] + normal + name[end:]
}

// preview returns the line that shows where the selected repository is, or
// will be cloned to, and the key hint for Enter, if Enter does anything.
func preview(row candidate, width int) (line, enter string) {
	label := "Clone to"
	enter = accent + bold + "Enter" + normal + " Clone" + reset
	switch row.state {
	case cloned:
		label, enter = "Already at", hint("Enter", "Use")
	case conflict:
		label, enter = "Destination in use", ""
	}
	if width < len(label)+5 {
		return compactPath(row.path, width), enter
	}
	path := compactPath(row.path, width-len(label)-2)
	if row.state == missing {
		label = accent + label + reset
	}
	return label + "  " + path, enter
}

// compactPath fits path into width cells. It abbreviates the home directory
// and elides the middle, keeping the start and the last element.
func compactPath(path string, width int) string {
	if home, err := os.UserHomeDir(); err == nil && strings.HasPrefix(path, home+"/") {
		path = "~" + path[len(home):]
	}
	size := ansi.StringWidth(path)
	if size <= width {
		return path
	}
	if width <= 1 {
		return "…"
	}
	head := max(0, min(width/4, 8, width-1-ansi.StringWidth(filepath.Base(path))))
	return ansi.Truncate(path, head, "") + "…" + ansi.TruncateLeft(path, size-(width-head-1), "")
}

// hint renders a key binding with the key in bold and its action faint.
func hint(key, action string) string {
	return bold + key + normal + " " + faint + action + reset
}
