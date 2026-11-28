package tui

import (
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

// textField is a single-line editor shared by the wizard and command prompt.
type textField struct {
	value  []rune
	cursor int
}

func newTextField(value string) textField {
	runes := []rune(value)
	return textField{value: runes, cursor: len(runes)}
}

func (f *textField) String() string { return string(f.value) }

func (f *textField) Set(value string) { *f = newTextField(value) }

func (f *textField) Insert(value string) {
	value = strings.ReplaceAll(strings.ReplaceAll(value, "\r", ""), "\n", "")
	added := []rune(value)
	if len(added) == 0 {
		return
	}
	f.value = append(f.value[:f.cursor], append(added, f.value[f.cursor:]...)...)
	f.cursor += len(added)
}

func (f *textField) Key(key tea.Key) bool {
	switch {
	case key.Code == tea.KeyLeft || key.Mod.Contains(tea.ModCtrl) && key.Code == 'b':
		f.cursor = max(0, f.cursor-1)
	case key.Code == tea.KeyRight || key.Mod.Contains(tea.ModCtrl) && key.Code == 'f':
		f.cursor = min(len(f.value), f.cursor+1)
	case key.Code == tea.KeyHome || key.Mod.Contains(tea.ModCtrl) && key.Code == 'a':
		f.cursor = 0
	case key.Code == tea.KeyEnd || key.Mod.Contains(tea.ModCtrl) && key.Code == 'e':
		f.cursor = len(f.value)
	case key.Code == tea.KeyBackspace:
		if f.cursor > 0 {
			f.value = append(f.value[:f.cursor-1], f.value[f.cursor:]...)
			f.cursor--
		}
	case key.Code == tea.KeyDelete:
		if f.cursor < len(f.value) {
			f.value = append(f.value[:f.cursor], f.value[f.cursor+1:]...)
		}
	case key.Text != "" && !key.Mod.Contains(tea.ModCtrl) && !key.Mod.Contains(tea.ModAlt):
		f.Insert(key.Text)
	default:
		return false
	}
	return true
}

func (f textField) View(width int) string {
	width = max(1, width)
	contentWidth := max(1, width-2)
	start := max(0, f.cursor-contentWidth+1)
	end := min(len(f.value), start+contentWidth)
	var result strings.Builder
	if start > 0 {
		result.WriteString(mutedStyle.Render("‹"))
	}
	for i := start; i < end; i++ {
		char := string(f.value[i])
		if i == f.cursor {
			result.WriteString(lipgloss.NewStyle().Reverse(true).Foreground(colorAccent).Render(char))
		} else {
			result.WriteString(colorTextStyle.Render(char))
		}
	}
	if f.cursor == len(f.value) {
		result.WriteString(lipgloss.NewStyle().Foreground(colorAccent).Render("▌"))
	}
	if end < len(f.value) {
		result.WriteString(mutedStyle.Render("›"))
	}
	return result.String()
}

func clipboardPasteKey(key tea.Key) bool {
	return key.Mod.Contains(tea.ModCtrl) && (key.Code == 'v' || key.Code == 'V') ||
		key.Mod.Contains(tea.ModShift) && key.Code == tea.KeyInsert
}
