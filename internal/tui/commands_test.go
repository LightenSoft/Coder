package tui

import (
	"strings"
	"testing"
)

func TestApprovalsCommandReflectsFileMutationPermission(t *testing.T) {
	for _, tc := range []struct {
		name        string
		autoApprove bool
		want        string
		unwanted    string
	}{
		{
			name:     "default approval",
			want:     "Every Bash, SSH, write_file, edit_file, apply_patch and move_file",
			unwanted: "automatically approved",
		},
		{
			name:        "file mutations auto-approved",
			autoApprove: true,
			want:        "write_file, edit_file, apply_patch and move_file are automatically approved",
			unwanted:    "Every Bash, SSH",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := New(Options{AutoApproveFileMutations: tc.autoApprove})
			m.handleCommand("/approvals")
			if len(m.log) == 0 {
				t.Fatal("/approvals did not write a status message")
			}
			got := m.log[len(m.log)-1]
			if !strings.Contains(got, tc.want) {
				t.Fatalf("/approvals message = %q, want it to contain %q", got, tc.want)
			}
			if strings.Contains(got, tc.unwanted) {
				t.Fatalf("/approvals message = %q, should not contain %q", got, tc.unwanted)
			}
		})
	}
}
