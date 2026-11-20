package tui

import (
	"strings"

	"charm.land/glamour/v2"
)

const defaultMarkdownWidth = 80

func renderMarkdown(markdown string, width int) (string, error) {
	return renderMarkdownWithStyle(markdown, width, "dark")
}

func (m *Model) renderMarkdown(markdown string, width int) (string, error) {
	return renderMarkdownWithStyle(markdown, width, m.theme.markdown)
}

func renderMarkdownWithStyle(markdown string, width int, style string) (string, error) {
	if strings.TrimSpace(markdown) == "" {
		return "", nil
	}
	if width <= 0 {
		width = defaultMarkdownWidth
	}
	if width < 20 {
		width = 20
	}

	renderer, err := glamour.NewTermRenderer(
		glamour.WithStandardStyle(style),
		glamour.WithWordWrap(width),
		glamour.WithTableWrap(true),
	)
	if err != nil {
		return "", err
	}

	rendered, err := renderer.Render(markdown)
	if err != nil {
		return "", err
	}
	return strings.TrimRight(rendered, "\n"), nil
}
