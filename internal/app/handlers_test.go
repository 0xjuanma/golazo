package app

import (
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func TestHandleMainViewKeys_DownStopsAtLastMenuItem(t *testing.T) {
	m := model{selected: 2}

	next, _ := m.handleMainViewKeys(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'j'}})

	if got := next.(model).selected; got != 2 {
		t.Errorf("selected = %d, want 2 (Settings is the last menu item)", got)
	}
}
