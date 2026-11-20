package tui

import (
	"fmt"

	"charm.land/lipgloss/v2"
)

const (
	ThemeAuto  = "auto"
	ThemeDark  = "dark"
	ThemeLight = "light"
)

// theme keeps every visual role together so rendering code describes intent
// rather than terminal color choices.
type theme struct {
	name        string
	auto        bool
	markdown    string
	title       lipgloss.Style
	user        lipgloss.Style
	assistant   lipgloss.Style
	muted       lipgloss.Style
	warning     lipgloss.Style
	error       lipgloss.Style
	progress    lipgloss.Style
	thinking    lipgloss.Style
	border      lipgloss.Style
	approval    lipgloss.Style
	activityOK  lipgloss.Style
	activityRun lipgloss.Style
}

func newTheme(name string) (theme, error) {
	if name == "" {
		name = ThemeAuto
	}
	if name != ThemeAuto && name != ThemeDark && name != ThemeLight {
		return theme{}, fmt.Errorf("unsupported TUI theme %q", name)
	}
	resolved := name
	if resolved == ThemeAuto {
		// Auto begins with the dark-safe palette and is updated when Bubble Tea
		// reports the terminal background color.
		resolved = ThemeDark
	}
	uiTheme := makeTheme(resolved)
	uiTheme.auto = name == ThemeAuto
	return uiTheme, nil
}

func makeTheme(name string) theme {
	if name == ThemeLight {
		return theme{
			name: ThemeLight, markdown: "light",
			title:       lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("26")),
			user:        lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("28")),
			assistant:   lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("26")),
			muted:       lipgloss.NewStyle().Foreground(lipgloss.Color("243")),
			warning:     lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("130")),
			error:       lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("160")),
			progress:    lipgloss.NewStyle().Foreground(lipgloss.Color("25")).Italic(true),
			thinking:    lipgloss.NewStyle().Foreground(lipgloss.Color("61")).Italic(true),
			border:      lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(lipgloss.Color("250")).Padding(0, 1),
			approval:    lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(lipgloss.Color("130")).Padding(0, 1),
			activityOK:  lipgloss.NewStyle().Foreground(lipgloss.Color("28")),
			activityRun: lipgloss.NewStyle().Foreground(lipgloss.Color("26")),
		}
	}
	return theme{
		name: ThemeDark, markdown: "dark",
		title:       lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("81")),
		user:        lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("42")),
		assistant:   lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("81")),
		muted:       lipgloss.NewStyle().Foreground(lipgloss.Color("245")),
		warning:     lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("214")),
		error:       lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("203")),
		progress:    lipgloss.NewStyle().Foreground(lipgloss.Color("117")).Italic(true),
		thinking:    lipgloss.NewStyle().Foreground(lipgloss.Color("141")).Italic(true),
		border:      lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(lipgloss.Color("240")).Padding(0, 1),
		approval:    lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(lipgloss.Color("214")).Padding(0, 1),
		activityOK:  lipgloss.NewStyle().Foreground(lipgloss.Color("42")),
		activityRun: lipgloss.NewStyle().Foreground(lipgloss.Color("81")),
	}
}
