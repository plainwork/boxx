package tui

import (
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	tea "github.com/charmbracelet/bubbletea"
)

func manyRows(n int) []row {
	var rows []row
	for i := range n {
		slug := fmt.Sprintf("app%02d", i)
		rows = append(rows, row{kind: "single", slug: slug, hostname: slug + ".localhost", hosts: []string{slug + ".localhost"}})
	}
	// a group last, so moving into it is tested at the bottom
	for _, a := range []string{"web", "admin", "api"} {
		rows = append(rows, row{kind: "group-app", slug: "nurun/" + a, path: "/" + a, groupSlug: "nurun", groupHost: "nurun.localhost", hosts: []string{"nurun.localhost"}})
	}
	return rows
}

func dashModel(rows []row, w, h int) model {
	m := initialModel()
	m.rows = rows
	m.width, m.height = w, h
	return m
}

func press(m model, k string) model {
	var msg tea.KeyMsg
	switch k {
	case "down":
		msg = tea.KeyMsg{Type: tea.KeyDown}
	case "up":
		msg = tea.KeyMsg{Type: tea.KeyUp}
	default:
		msg = tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)}
	}
	next, _ := m.Update(msg)
	return next.(model)
}

func TestDashboardFitsAndScrolls(t *testing.T) {
	m := dashModel(manyRows(20), 120, 40)
	view := ansi.Strip(m.View())
	lines := strings.Split(view, "\n")
	if len(lines) != 40 {
		t.Fatalf("view is %d lines, want 40", len(lines))
	}
	if !strings.Contains(lines[0], "boxx [") {
		t.Errorf("title bar not on the first line: %q", lines[0])
	}
	if !strings.Contains(view, "app00.localhost") || strings.Contains(view, "app19.localhost") {
		t.Error("on load the top of the list should show, not the bottom")
	}
	if !strings.Contains(view, "more below") || strings.Contains(view, "more above") {
		t.Error("expected only a 'more below' hint at the top")
	}

	// Walk to the last single: it scrolls into view, the header stays.
	for range 19 {
		m = press(m, "down")
	}
	view = ansi.Strip(m.View())
	lines = strings.Split(view, "\n")
	if len(lines) != 40 || !strings.Contains(lines[0], "boxx [") {
		t.Fatalf("header moved: %d lines, first %q", len(lines), lines[0])
	}
	if !strings.Contains(view, "CPU") {
		t.Error("stat boxes scrolled away")
	}
	if !strings.Contains(view, "app19.localhost") || strings.Contains(view, "app00.localhost") {
		t.Error("selection not scrolled into view")
	}
	if !strings.Contains(view, "more above") {
		t.Error("missing 'more above' hint")
	}

	// And back to the top.
	for range 19 {
		m = press(m, "up")
	}
	if m.listScroll != 0 {
		t.Errorf("scroll = %d back at the top", m.listScroll)
	}
}

func TestDashboardShortListDoesNotScroll(t *testing.T) {
	m := dashModel(manyRows(1), 120, 60)
	m = press(m, "down")
	view := ansi.Strip(m.View())
	if m.listScroll != 0 || strings.Contains(view, "more") {
		t.Errorf("scroll = %d, view has a hint:\n%s", m.listScroll, view)
	}
	if n := len(strings.Split(view, "\n")); n != 60 {
		t.Errorf("view is %d lines", n)
	}
}
