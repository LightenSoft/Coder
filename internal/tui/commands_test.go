package tui

import (
	"strings"
	"testing"
)

func TestApprovalsCommandReflectsNamedPolicies(t *testing.T) {
	for _, tc := range []struct {
		name           string
		policy         string
		autoSafe       bool
		allowlistCount int
		want           []string
		unwanted       []string
	}{
		{
			name:     "strict",
			policy:   "strict",
			autoSafe: true,
			want: []string{
				"Approval policy: strict.",
				"Every non-blocked Bash command requires explicit approval",
				"exact command allowlist is ignored",
				"SSH commands always require approval",
			},
			unwanted: []string{"auto-approved"},
		},
		{
			name:     "balanced",
			policy:   "balanced",
			autoSafe: true,
			want: []string{
				"Approval policy: balanced.",
				"Known low-risk read-only Bash commands are auto-approved",
				"medium-risk and unknown commands require approval",
			},
		},
		{
			name:     "balanced with safe auto approval disabled",
			policy:   "balanced",
			autoSafe: false,
			want: []string{
				"All non-high-risk Bash commands require approval except exact commands",
			},
			unwanted: []string{"Known low-risk read-only Bash commands are auto-approved"},
		},
		{
			name:     "trusted",
			policy:   "trusted",
			autoSafe: false,
			want: []string{
				"Approval policy: trusted.",
				"Simple literal single-command calls from the workspace working directory, including builds and tests, are auto-approved",
				"network, package-management, remote, infrastructure",
				"Clearly destructive or privilege-escalating commands are blocked",
			},
		},
		{
			name:           "allowlist count displayed",
			policy:         "balanced",
			autoSafe:       true,
			allowlistCount: 2,
			want:           []string{"2 exact command(s) are additionally trusted"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := New(Options{
				ApprovalPolicy:          tc.policy,
				AutoApproveSafeCommands: tc.autoSafe,
				AutoApproveCommandCount: tc.allowlistCount,
			})
			m.handleCommand("/approvals")
			if len(m.log) == 0 {
				t.Fatal("/approvals did not write a status message")
			}
			got := m.log[len(m.log)-1]
			for _, want := range tc.want {
				if !strings.Contains(got, want) {
					t.Fatalf("/approvals message = %q, want it to contain %q", got, want)
				}
			}
			for _, unwanted := range tc.unwanted {
				if strings.Contains(got, unwanted) {
					t.Fatalf("/approvals message = %q, should not contain %q", got, unwanted)
				}
			}
		})
	}
}
