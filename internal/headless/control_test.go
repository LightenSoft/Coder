package headless

import (
	"encoding/json"
	"testing"
)

func TestRequireEmptyParams(t *testing.T) {
	for _, value := range []string{`{}`} {
		if err := requireEmptyParams(json.RawMessage(value)); err != nil {
			t.Errorf("requireEmptyParams(%s) error = %v", value, err)
		}
	}
	for _, value := range []string{`{"workspace":"/tmp"}`, `[]`, `null`, `"unexpected"`} {
		if err := requireEmptyParams(json.RawMessage(value)); err == nil {
			t.Errorf("requireEmptyParams(%s) unexpectedly succeeded", value)
		}
	}
}

func TestControlCapabilitiesIncludeProviderModelMethods(t *testing.T) {
	available := make(map[string]struct{}, len(controlCapabilities))
	for _, capability := range controlCapabilities {
		available[capability] = struct{}{}
	}
	for _, capability := range []string{"models.get", "models.select"} {
		if _, ok := available[capability]; !ok {
			t.Errorf("control capabilities do not include %q", capability)
		}
	}
}

func TestControlCapabilitiesIncludeUsageReportingMethods(t *testing.T) {
	available := make(map[string]struct{}, len(controlCapabilities))
	for _, capability := range controlCapabilities {
		available[capability] = struct{}{}
	}
	for _, capability := range []string{"usage.report.get", "usage.export.csv"} {
		if _, ok := available[capability]; !ok {
			t.Errorf("control capabilities do not include %q", capability)
		}
	}
}

func TestControlCapabilitiesIncludeTerminalOutputPreview(t *testing.T) {
	available := make(map[string]struct{}, len(controlCapabilities))
	for _, capability := range controlCapabilities {
		available[capability] = struct{}{}
	}
	if _, ok := available["terminal.output.preview"]; !ok {
		t.Fatal("control capabilities do not include terminal.output.preview")
	}
}

func TestControlCapabilitiesIncludeOperationTaskListing(t *testing.T) {
	available := make(map[string]struct{}, len(controlCapabilities))
	for _, capability := range controlCapabilities {
		available[capability] = struct{}{}
	}
	if _, ok := available["operations.list"]; !ok {
		t.Fatal("control capabilities do not include operations.list")
	}
}

func TestControlCapabilitiesIncludeGitBranchAndHistoryMethods(t *testing.T) {
	available := make(map[string]struct{}, len(controlCapabilities))
	for _, capability := range controlCapabilities {
		available[capability] = struct{}{}
	}
	for _, capability := range []string{
		"git.branches.list",
		"git.branch.create",
		"git.branch.switch",
		"git.history.list",
	} {
		if _, ok := available[capability]; !ok {
			t.Errorf("control capabilities do not include %q", capability)
		}
	}
}
