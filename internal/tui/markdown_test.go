package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func TestRenderMarkdownFormatsCommonMarkdown(t *testing.T) {
	input := "# Heading\n\nA **bold** statement.\n\n- first\n- second\n\n| Name | Status |\n| --- | --- |\n| Coder | ready |\n\n[documentation](https://example.com)\n\n```go\nfmt.Println(\"hello\")\n```"
	got, err := renderMarkdown(input, 72)
	if err != nil {
		t.Fatalf("renderMarkdown() error = %v", err)
	}
	plain := normalizeRenderedMarkdown(got)
	for _, want := range []string{"Heading", "bold", "first", "second", "Name", "Status", "Coder", "ready", "documentation", "fmt.Println"} {
		if !strings.Contains(plain, want) {
			t.Errorf("rendered Markdown does not contain %q:\n%s", want, got)
		}
	}
	if got == input {
		t.Fatal("renderMarkdown() returned the unformatted Markdown unchanged")
	}
}

func TestRenderMarkdownHandlesNarrowTerminals(t *testing.T) {
	got, err := renderMarkdown("A short paragraph.", 20)
	if err != nil {
		t.Fatalf("renderMarkdown() error = %v", err)
	}
	plain := normalizeRenderedMarkdown(got)
	if !strings.Contains(plain, "short paragraph") {
		t.Fatalf("rendered output = %q, want paragraph text", got)
	}
}

func TestRenderMarkdownEmptyInput(t *testing.T) {
	got, err := renderMarkdown(" \n\t", 80)
	if err != nil {
		t.Fatalf("renderMarkdown() error = %v", err)
	}
	if got != "" {
		t.Fatalf("renderMarkdown() = %q, want empty string", got)
	}
}

// Glamour intentionally inserts ANSI styling and terminal line wrapping. Strip
// styling and collapse whitespace before asserting on the rendered content.
func normalizeRenderedMarkdown(rendered string) string {
	return strings.Join(strings.Fields(ansi.Strip(rendered)), " ")
}
