package agent

import (
	"os"
	"path/filepath"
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

func TestBuildSystemPromptAllowsNecessaryRereads(t *testing.T) {
	prompt := buildSystemPrompt("/workspace", "", config.Config{})
	for _, expected := range []string{
		"A reference is a navigation hint, not a cached snapshot",
		"Re-read whenever current contents matter",
		"Never refuse a read or re-read",
		"Do not treat an earlier read as authoritative",
	} {
		if !strings.Contains(prompt, expected) {
			t.Errorf("system prompt is missing reread guidance %q", expected)
		}
	}
	for _, forbidden := range []string{
		"so you never re-read what you already saw",
		"do not re-read them",
		"stop and re-anchor on the specific question",
	} {
		if strings.Contains(prompt, forbidden) {
			t.Errorf("system prompt still contains restrictive reread guidance %q", forbidden)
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
	if !strings.Contains(conservativePrompt, "Built-in file mutations (write_file, edit_file, apply_patch, and move_file) require individual user approval.") {
		t.Fatal("default system prompt should require approval for built-in file mutations")
	}

	cfg.Workspace.AutoApproveFileMutations = true
	autoPrompt := buildSystemPrompt("/workspace", "", cfg)
	for _, expected := range []string{
		"write_file, edit_file, apply_patch, and move_file) are pre-authorized",
		"Bash commands follow the configured local command-safety policy.",
		"SSH commands always require individual user approval.",
	} {
		if !strings.Contains(autoPrompt, expected) {
			t.Errorf("auto-approve system prompt is missing %q", expected)
		}
	}
}

func TestCommandApprovalInstructionsDescribeEnabledPythonProfile(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "pyproject.toml"), []byte("[project]\nname = \"example\"\n"), 0o600); err != nil {
		t.Fatalf("write Python project marker: %v", err)
	}
	cfg := config.Default()
	prompt := buildSystemPrompt(root, "", cfg)
	for _, expected := range []string{
		"Enabled command profile: python",
		"uv run --no-sync",
		"Arbitrary Python scripts",
		"shell pipelines, chaining, and redirections still require approval",
	} {
		if !strings.Contains(prompt, expected) {
			t.Errorf("system prompt is missing Python profile instruction %q", expected)
		}
	}
	cfg.Workspace.AutoDetectCommandProfiles = false
	cfg.Workspace.AutoApproveCommandProfiles = nil
	prompt = buildSystemPrompt(root, "", cfg)
	if strings.Contains(prompt, "Enabled command profile: python") {
		t.Fatal("system prompt described Python profile when it was disabled")
	}
}

func TestCommandApprovalInstructionsReflectNamedPolicies(t *testing.T) {
	for _, tc := range []struct {
		policy string
		want   []string
		avoid  []string
	}{
		{
			policy: config.ApprovalPolicyStrict,
			want: []string{
				"Policy: strict.",
				"Every Bash command requires explicit user approval",
				"exact allowlist",
				"blocked rather than offered for approval",
			},
			avoid: []string{"auto-approves"},
		},
		{
			policy: config.ApprovalPolicyBalanced,
			want: []string{
				"Policy: balanced.",
				"recognized low-risk, read-only command set",
				"auto_approve_command_allowlist",
			},
		},
		{
			policy: config.ApprovalPolicyTrusted,
			want: []string{
				"Policy: trusted.",
				"including normal build and test commands",
				"package managers, remote commands, infrastructure/cloud tools",
				"compound shell syntax",
			},
		},
	} {
		t.Run(tc.policy, func(t *testing.T) {
			cfg := config.Default()
			cfg.Workspace.ApprovalPolicy = tc.policy
			prompt := buildSystemPrompt("/workspace", "", cfg)
			for _, expected := range tc.want {
				if !strings.Contains(prompt, expected) {
					t.Errorf("%s prompt is missing %q", tc.policy, expected)
				}
			}
			for _, unwanted := range tc.avoid {
				if strings.Contains(prompt, unwanted) {
					t.Errorf("%s prompt unexpectedly contains %q", tc.policy, unwanted)
				}
			}
		})
	}
}
