package commandsafety

import (
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const (
	maxProfileScanEntries = 4096
	maxProfileScanDepth   = 4
)

var ignoredProfileScanDirectories = map[string]struct{}{
	".git": {}, ".hg": {}, ".svn": {},
	".venv": {}, "venv": {}, "env": {}, ".tox": {},
	"node_modules": {}, "vendor": {}, "site-packages": {},
	"__pycache__": {}, ".mypy_cache": {}, ".pytest_cache": {}, ".ruff_cache": {},
	".cache": {}, "dist": {}, "build": {}, "target": {}, "coverage": {},
	".next": {}, ".nuxt": {},
}

// ResolveProfiles chooses the active development command profiles for a
// workspace. Automatic detection is the default. Setting autoDetect to false
// switches to the explicit configured list, which can be used to pin profiles
// independently of the files in the workspace.
func ResolveProfiles(root string, configured []string, autoDetect bool) []string {
	profiles := configured
	if autoDetect {
		profiles = DetectProfiles(root)
	}
	if len(profiles) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(profiles))
	resolved := make([]string, 0, len(profiles))
	for _, profile := range profiles {
		profile = strings.ToLower(strings.TrimSpace(profile))
		if profile == "" {
			continue
		}
		if _, exists := seen[profile]; exists {
			continue
		}
		seen[profile] = struct{}{}
		resolved = append(resolved, profile)
	}
	sort.Strings(resolved)
	return resolved
}

// DetectProfiles performs a bounded scan of the workspace for known project
// markers. It intentionally detects only profiles that have an implemented
// command evaluator; a go.mod or package.json alone does not enable Python
// commands. The scan does not follow symlinks and skips dependency/build trees.
func DetectProfiles(root string) []string {
	root = strings.TrimSpace(root)
	if root == "" {
		return nil
	}
	absolute, err := filepath.Abs(root)
	if err != nil {
		return nil
	}
	absolute, err = filepath.EvalSymlinks(absolute)
	if err != nil {
		return nil
	}
	info, err := os.Stat(absolute)
	if err != nil || !info.IsDir() {
		return nil
	}

	visited := 0
	pythonFound := false
	_ = filepath.WalkDir(absolute, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			// Inaccessible or concurrently removed paths should not prevent
			// detection in other parts of the workspace.
			if entry != nil && entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		visited++
		if visited > maxProfileScanEntries {
			return fs.SkipAll
		}

		if entry.IsDir() {
			if path != absolute {
				name := strings.ToLower(entry.Name())
				if _, ignored := ignoredProfileScanDirectories[name]; ignored {
					return fs.SkipDir
				}
				relative, err := filepath.Rel(absolute, path)
				if err == nil && pathDepth(relative) > maxProfileScanDepth {
					return fs.SkipDir
				}
			}
			return nil
		}
		if entry.Type()&fs.ModeSymlink != 0 || !entry.Type().IsRegular() {
			return nil
		}
		if isPythonProjectMarker(path) {
			pythonFound = true
			return fs.SkipAll
		}
		return nil
	})
	if pythonFound {
		return []string{"python"}
	}
	return nil
}

func pathDepth(relative string) int {
	if relative == "." || relative == "" {
		return 0
	}
	return strings.Count(relative, string(os.PathSeparator)) + 1
}

func isPythonProjectMarker(path string) bool {
	name := strings.ToLower(filepath.Base(path))
	parent := strings.ToLower(filepath.Base(filepath.Dir(path)))
	if parent == "requirements" && strings.HasSuffix(name, ".txt") {
		return true
	}
	switch name {
	case "pyproject.toml", "pipfile", "pipfile.lock", "poetry.lock", "uv.lock",
		"manage.py", "setup.py", "setup.cfg", "tox.ini", "pytest.ini", ".python-version":
		return true
	case "requirements.txt":
		return true
	default:
		return strings.HasPrefix(name, "requirements-") && strings.HasSuffix(name, ".txt")
	}
}
