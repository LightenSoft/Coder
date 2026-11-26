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
		"2. Baseline:",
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

func TestBuildSystemPromptIncludesWebResearchRulesWhenEnabled(t *testing.T) {
	cfg := config.Default()
	cfg.Web.Enabled = true
	prompt := buildSystemPrompt("/workspace", "", cfg)
	for _, expected := range []string{"web_search", "web_fetch", "Prefer official documentation", "untrusted reference data", "Do not send workspace secrets"} {
		if !strings.Contains(prompt, expected) {
			t.Errorf("web-enabled system prompt is missing %q", expected)
		}
	}
}

func TestBuildSystemPromptOmitsWebResearchWhenDisabled(t *testing.T) {
	cfg := config.Default()
	prompt := buildSystemPrompt("/workspace", "", cfg)
	if strings.Contains(prompt, "Web research:") {
		t.Fatal("web research instructions should be omitted when web tools are disabled")
	}
}

func TestBuildSystemPromptReflectsFileMutationPermission(t *testing.T) {
	cfg := config.Default()
	conservativePrompt := buildSystemPrompt("/workspace", "", cfg)
	if !strings.Contains(conservativePrompt, "file mutations (write_file, edit_file, apply_patch, and move_file), Bash commands, and SSH commands require individual user approval") {
		t.Fatal("default system prompt should require approval for built-in file mutations")
	}

	cfg.Workspace.AutoApproveFileMutations = true
	autoPrompt := buildSystemPrompt("/workspace", "", cfg)
	for _, expected := range []string{
		"write_file, edit_file, apply_patch, and move_file) are pre-authorized",
		"Bash commands and SSH commands still require individual user approval",
	} {
		if !strings.Contains(autoPrompt, expected) {
			t.Errorf("auto-approve system prompt is missing %q", expected)
		}
	}
}
