package commandsafety

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func writeMarker(t *testing.T, root, relative string) {
	t.Helper()
	path := filepath.Join(root, relative)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("create marker directory: %v", err)
	}
	if err := os.WriteFile(path, []byte("# project marker\n"), 0o600); err != nil {
		t.Fatalf("write marker: %v", err)
	}
}

func TestDetectProfilesRecognizesPythonAndDjangoMarkers(t *testing.T) {
	for _, marker := range []string{
		"pyproject.toml",
		"requirements.txt",
		"requirements-dev.txt",
		"backend/requirements-test.txt",
		"requirements/base.txt",
		"services/api/manage.py",
		"packages/core/uv.lock",
	} {
		t.Run(marker, func(t *testing.T) {
			root := t.TempDir()
			writeMarker(t, root, marker)
			if got := DetectProfiles(root); !reflect.DeepEqual(got, []string{"python"}) {
				t.Fatalf("DetectProfiles() = %#v, want [python]", got)
			}
		})
	}
}

func TestDetectProfilesDoesNotEnablePythonForOtherLanguages(t *testing.T) {
	root := t.TempDir()
	writeMarker(t, root, "go.mod")
	writeMarker(t, root, "package.json")
	if got := DetectProfiles(root); len(got) != 0 {
		t.Fatalf("DetectProfiles() = %#v, want no supported profiles", got)
	}
}

func TestDetectProfilesSkipsDependencyAndGeneratedDirectories(t *testing.T) {
	root := t.TempDir()
	for _, marker := range []string{
		".venv/lib/python3.12/site-packages/example/pyproject.toml",
		"node_modules/some-package/pyproject.toml",
		"vendor/example/requirements.txt",
		"build/generated/manage.py",
	} {
		writeMarker(t, root, marker)
	}
	if got := DetectProfiles(root); len(got) != 0 {
		t.Fatalf("DetectProfiles() = %#v, want no profiles from ignored trees", got)
	}
}

func TestResolveProfilesUsesDetectionOrExplicitManualOverride(t *testing.T) {
	root := t.TempDir()
	writeMarker(t, root, "pyproject.toml")

	if got := ResolveProfiles(root, nil, true); !reflect.DeepEqual(got, []string{"python"}) {
		t.Fatalf("automatic profiles = %#v, want [python]", got)
	}
	if got := ResolveProfiles(root, []string{"python"}, false); !reflect.DeepEqual(got, []string{"python"}) {
		t.Fatalf("manual profiles = %#v, want [python]", got)
	}
	if got := ResolveProfiles(root, nil, false); len(got) != 0 {
		t.Fatalf("disabled detection profiles = %#v, want none", got)
	}

	goOnly := t.TempDir()
	writeMarker(t, goOnly, "go.mod")
	if got := ResolveProfiles(goOnly, []string{"python"}, true); len(got) != 0 {
		t.Fatalf("auto-detected profiles should take precedence over manual list: %#v", got)
	}
}

func TestDetectProfilesRejectsMissingOrNonDirectoryRoot(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file.txt")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, root := range []string{"", filepath.Join(t.TempDir(), "missing"), file} {
		if got := DetectProfiles(root); len(got) != 0 {
			t.Fatalf("DetectProfiles(%q) = %#v, want none", root, got)
		}
	}
}
