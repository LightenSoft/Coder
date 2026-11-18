package agent

import (
	"strings"
	"testing"

	"github.com/ubpat16/coder/internal/config"
)

func TestBuildSystemPromptDefinesEngineeringWorkflow(t *testing.T) {
	prompt := buildSystemPrompt("/workspace", "", config.Config{})
	for _, step := range []string{
		"1. Inspect:",
		"2. Establish a baseline:",
		"3. Plan:",
		"4. Implement:",
		"5. Verify:",
		"6. Review:",
		"7. Report:",
		"go build -v ./...",
		"go test ./...",
		"go vet ./...",
		"Never claim a command, test, build, edit, or deployment succeeded unless its result confirms success.",
	} {
		if !strings.Contains(prompt, step) {
			t.Errorf("system prompt is missing workflow instruction %q", step)
		}
	}
}
