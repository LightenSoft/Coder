package instructions

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

var ignoredDirs = map[string]bool{
	".git": true, ".coder": true, "node_modules": true, "vendor": true,
	".venv": true, "venv": true, "dist": true, "build": true, "target": true,
}

// Load layers global instructions, workspace instructions, then nested instructions.
// At each directory, AGENTS.override.md is loaded after AGENTS.md.
func Load(workspaceRoot string) (string, error) {
	var sections []string

	home, err := os.UserHomeDir()
	if err == nil {
		globalDir := filepath.Join(home, ".coder")
		for _, name := range []string{"AGENTS.md", "AGENTS.override.md"} {
			path := filepath.Join(globalDir, name)
			if content, readErr := readIfExists(path); readErr != nil {
				return "", readErr
			} else if content != "" {
				sections = append(sections, "# Global instructions ("+name+")\n"+content)
			}
		}
	}

	rootFiles := map[string]bool{}
	for _, name := range []string{"AGENTS.md", "AGENTS.override.md"} {
		path := filepath.Join(workspaceRoot, name)
		rootFiles[path] = true
		if content, readErr := readIfExists(path); readErr != nil {
			return "", readErr
		} else if content != "" {
			sections = append(sections, "# Workspace instructions ("+name+")\n"+content)
		}
	}

	var nested []string
	err = filepath.WalkDir(workspaceRoot, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() && path != workspaceRoot && ignoredDirs[entry.Name()] {
			return filepath.SkipDir
		}
		if entry.IsDir() || rootFiles[path] {
			return nil
		}
		if entry.Name() == "AGENTS.md" || entry.Name() == "AGENTS.override.md" {
			nested = append(nested, path)
		}
		return nil
	})
	if err != nil {
		return "", fmt.Errorf("discover nested instructions: %w", err)
	}
	sort.Slice(nested, func(i, j int) bool {
		relI, _ := filepath.Rel(workspaceRoot, nested[i])
		relJ, _ := filepath.Rel(workspaceRoot, nested[j])
		depthI := strings.Count(relI, string(filepath.Separator))
		depthJ := strings.Count(relJ, string(filepath.Separator))
		if depthI != depthJ {
			return depthI < depthJ
		}
		return relI < relJ
	})

	for _, path := range nested {
		content, readErr := readIfExists(path)
		if readErr != nil {
			return "", readErr
		}
		if content == "" {
			continue
		}
		rel, _ := filepath.Rel(workspaceRoot, path)
		sections = append(sections, "# Nested instructions ("+filepath.ToSlash(rel)+")\n"+content)
	}
	return strings.Join(sections, "\n\n---\n\n"), nil
}

func readIfExists(path string) (string, error) {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read instructions %q: %w", path, err)
	}
	return strings.TrimSpace(string(data)), nil
}
