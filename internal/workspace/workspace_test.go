package workspace

import (
	"os"
	"path/filepath"
	"testing"
)

func TestResolveRejectsTraversal(t *testing.T) {
	root := t.TempDir()
	w, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Resolve("../outside.txt", false); err == nil {
		t.Fatal("expected traversal to be rejected")
	}
}

func TestResolveAllowsWorkspaceFile(t *testing.T) {
	root := t.TempDir()
	name := filepath.Join(root, "a.txt")
	if err := os.WriteFile(name, []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	w, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	got, err := w.Resolve("a.txt", true)
	if err != nil {
		t.Fatal(err)
	}
	want, err := filepath.EvalSymlinks(name)
	if err != nil {
		t.Fatalf("resolve expected path: %v", err)
	}
	if got != want {
		t.Fatalf("got %q, want canonical path %q", got, want)
	}
}

func TestResolveRejectsSymlinkOutsideWorkspace(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "outside")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	w, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Resolve(filepath.Join("outside", "secret.txt"), true); err == nil {
		t.Fatal("expected symlink outside workspace to be rejected")
	}
}
