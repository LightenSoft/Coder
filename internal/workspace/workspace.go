package workspace

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type Workspace struct {
	Root string
}

func New(root string) (*Workspace, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("resolve workspace: %w", err)
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err == nil {
		abs = resolved
	}
	info, err := os.Stat(abs)
	if err != nil {
		return nil, fmt.Errorf("workspace %q: %w", abs, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("workspace %q is not a directory", abs)
	}
	return &Workspace{Root: abs}, nil
}

// Resolve rejects traversal and existing symlinks that escape the workspace.
func (w *Workspace) Resolve(name string, mustExist bool) (string, error) {
	if strings.TrimSpace(name) == "" {
		return "", fmt.Errorf("path must not be empty")
	}
	candidate := name
	if !filepath.IsAbs(candidate) {
		candidate = filepath.Join(w.Root, candidate)
	}
	candidate, err := filepath.Abs(filepath.Clean(candidate))
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(w.Root, candidate)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path %q is outside the workspace", name)
	}
	if mustExist {
		resolved, err := filepath.EvalSymlinks(candidate)
		if err != nil {
			return "", err
		}
		if !within(w.Root, resolved) {
			return "", fmt.Errorf("path %q resolves outside the workspace", name)
		}
		return resolved, nil
	}
	parent := filepath.Dir(candidate)
	for {
		resolvedParent, evalErr := filepath.EvalSymlinks(parent)
		if evalErr == nil {
			if !within(w.Root, resolvedParent) {
				return "", fmt.Errorf("parent of %q resolves outside the workspace", name)
			}
			break
		}
		next := filepath.Dir(parent)
		if next == parent {
			return "", fmt.Errorf("cannot resolve parent of %q", name)
		}
		parent = next
	}
	return candidate, nil
}

func within(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
