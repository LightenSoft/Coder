package tools

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/ubpat16/coder/internal/executil"
)

var skippedDirectories = map[string]bool{
	".git": true, "node_modules": true, "vendor": true, ".venv": true,
	"venv": true, "dist": true, "build": true, "target": true,
}

func (r *Registry) listFiles(in listFilesInput) (listFilesOutput, error) {
	start := r.workspace.Root
	if in.Path != "" {
		var err error
		start, err = r.workspace.Resolve(in.Path, true)
		if err != nil {
			return listFilesOutput{}, err
		}
	}
	limit := in.MaxEntries
	if limit < 1 || limit > 500 {
		limit = 200
	}
	var output listFilesOutput
	err := filepath.WalkDir(start, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if path != start && entry.IsDir() && skippedDirectories[entry.Name()] {
			return filepath.SkipDir
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return nil
		}
		if path == start {
			return nil
		}
		if len(output.Files) >= limit {
			output.Truncated = true
			return fs.SkipAll
		}
		rel, _ := filepath.Rel(r.workspace.Root, path)
		if entry.IsDir() {
			rel += string(filepath.Separator)
		}
		output.Files = append(output.Files, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		return listFilesOutput{}, err
	}
	return output, nil
}

func (r *Registry) searchFiles(ctx context.Context, in searchFilesInput) (searchFilesOutput, error) {
	query := strings.TrimSpace(in.Query)
	if query == "" {
		return searchFilesOutput{}, fmt.Errorf("search query is required")
	}
	start := r.workspace.Root
	if in.Path != "" {
		var err error
		start, err = r.workspace.Resolve(in.Path, true)
		if err != nil {
			return searchFilesOutput{}, err
		}
	}
	limit := in.MaxResults
	if limit < 1 || limit > 200 {
		limit = 80
	}
	needle := strings.ToLower(query)
	var output searchFilesOutput
	outputBytes := 0
	err := filepath.WalkDir(start, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if path != start && entry.IsDir() && skippedDirectories[entry.Name()] {
			return filepath.SkipDir
		}
		if entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		info, err := entry.Info()
		if err != nil || info.Size() > 2*1024*1024 {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil || bytes.IndexByte(data, 0) >= 0 {
			return nil
		}
		rel, _ := filepath.Rel(r.workspace.Root, path)
		for lineNo, line := range strings.Split(string(data), "\n") {
			if strings.Contains(strings.ToLower(line), needle) {
				match := fmt.Sprintf("%s:%d: %s", filepath.ToSlash(rel), lineNo+1, strings.TrimSpace(line))
				remaining := r.limits.MaxOutputBytes - outputBytes
				if remaining <= 0 {
					output.Truncated = true
					return fs.SkipAll
				}
				if len(match) > remaining {
					match = match[:remaining]
					output.Truncated = true
				}
				output.Matches = append(output.Matches, match)
				outputBytes += len(match)
				if output.Truncated || len(output.Matches) >= limit {
					output.Truncated = true
					return fs.SkipAll
				}
			}
		}
		return nil
	})
	if err != nil {
		return searchFilesOutput{}, err
	}
	return output, nil
}

func (r *Registry) readFile(in readFileInput) (readFileOutput, error) {
	path, err := r.workspace.Resolve(in.Path, true)
	if err != nil {
		return readFileOutput{}, err
	}
	info, err := os.Stat(path)
	if err != nil {
		return readFileOutput{}, err
	}
	if !info.Mode().IsRegular() {
		return readFileOutput{}, fmt.Errorf("%q is not a regular file", in.Path)
	}
	if in.Offset < 0 {
		return readFileOutput{}, fmt.Errorf("offset must be a positive 1-based line number")
	}
	if in.Limit < 0 {
		return readFileOutput{}, fmt.Errorf("limit must not be negative")
	}
	f, err := os.Open(path)
	if err != nil {
		return readFileOutput{}, err
	}
	defer f.Close()

	offset := in.Offset
	if offset == 0 {
		offset = 1
	}
	rel, _ := filepath.Rel(r.workspace.Root, path)
	relPath := filepath.ToSlash(rel)
	reader := bufio.NewReader(f)
	for line := 1; line < offset; {
		_, readErr := reader.ReadSlice('\n')
		switch readErr {
		case nil:
			line++
		case bufio.ErrBufferFull:
			// Continue draining a long line without buffering it in memory.
		case io.EOF:
			return readFileOutput{Path: relPath}, nil
		default:
			return readFileOutput{}, readErr
		}
	}

	maxBytes := r.limits.MaxOutputBytes
	var content strings.Builder
	linesRead := 0
	truncated := false
	for {
		if in.Limit > 0 && linesRead >= in.Limit {
			_, peekErr := reader.Peek(1)
			truncated = peekErr == nil
			if peekErr != nil && peekErr != io.EOF {
				return readFileOutput{}, peekErr
			}
			break
		}

		fragment, readErr := reader.ReadSlice('\n')
		if len(fragment) > 0 {
			remaining := maxBytes - content.Len()
			if len(fragment) > remaining {
				if remaining > 0 {
					_, _ = content.Write(fragment[:remaining])
				}
				truncated = true
				break
			}
			_, _ = content.Write(fragment)
		}

		switch readErr {
		case nil:
			linesRead++
		case bufio.ErrBufferFull:
			// The current logical line spans multiple buffer fragments.
			continue
		case io.EOF:
			if len(fragment) > 0 {
				linesRead++
			}
			break
		default:
			return readFileOutput{}, readErr
		}
		if readErr == io.EOF {
			break
		}
	}

	return readFileOutput{Path: relPath, Content: content.String(), Truncated: truncated}, nil
}

func (r *Registry) writeFile(in writeFileInput) (fileOutput, error) {
	path, err := r.workspace.Resolve(in.Path, true)
	if err != nil && os.IsNotExist(err) {
		path, err = r.workspace.Resolve(in.Path, false)
	}
	if err != nil {
		return fileOutput{}, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fileOutput{}, err
	}
	if err := atomicWrite(path, []byte(in.Content)); err != nil {
		return fileOutput{}, err
	}
	return fileOutput{Path: filepath.ToSlash(in.Path), Message: "file written"}, nil
}

func (r *Registry) editFile(in editFileInput) (fileOutput, error) {
	if in.OldText == "" {
		return fileOutput{}, fmt.Errorf("old_text must not be empty")
	}
	path, err := r.workspace.Resolve(in.Path, true)
	if err != nil {
		return fileOutput{}, err
	}
	info, err := os.Stat(path)
	if err != nil {
		return fileOutput{}, err
	}
	if !info.Mode().IsRegular() {
		return fileOutput{}, fmt.Errorf("%q is not a regular file", in.Path)
	}
	if info.Size() > 8*1024*1024 {
		return fileOutput{}, fmt.Errorf("%q is larger than the 8 MiB edit limit; use an approved patch or shell workflow", in.Path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return fileOutput{}, err
	}
	content := string(data)
	if !strings.Contains(content, in.OldText) {
		return fileOutput{}, fmt.Errorf("old_text was not found in %q", in.Path)
	}
	if in.ReplaceAll {
		content = strings.ReplaceAll(content, in.OldText, in.NewText)
	} else {
		content = strings.Replace(content, in.OldText, in.NewText, 1)
	}
	if err := atomicWrite(path, []byte(content)); err != nil {
		return fileOutput{}, err
	}
	return fileOutput{Path: filepath.ToSlash(in.Path), Message: "file edited"}, nil
}

func (r *Registry) moveFile(in moveFileInput) (fileOutput, error) {
	source, err := r.workspace.Resolve(in.Source, false)
	if err != nil {
		return fileOutput{}, err
	}
	sourceInfo, err := os.Lstat(source)
	if err != nil {
		return fileOutput{}, err
	}
	if !sourceInfo.Mode().IsRegular() {
		return fileOutput{}, fmt.Errorf("source %q is not a regular file", in.Source)
	}

	destination, err := r.workspace.Resolve(in.Destination, false)
	if err != nil {
		return fileOutput{}, err
	}
	if source == destination {
		return fileOutput{}, fmt.Errorf("source and destination refer to the same path")
	}
	if _, err := os.Lstat(destination); err == nil {
		return fileOutput{}, fmt.Errorf("destination %q already exists", in.Destination)
	} else if !os.IsNotExist(err) {
		return fileOutput{}, err
	}
	parentInfo, err := os.Stat(filepath.Dir(destination))
	if err != nil {
		return fileOutput{}, fmt.Errorf("destination directory: %w", err)
	}
	if !parentInfo.IsDir() {
		return fileOutput{}, fmt.Errorf("destination parent for %q is not a directory", in.Destination)
	}
	if err := os.Rename(source, destination); err != nil {
		return fileOutput{}, fmt.Errorf("move %q to %q: %w", in.Source, in.Destination, err)
	}

	sourceRel, _ := filepath.Rel(r.workspace.Root, source)
	destinationRel, _ := filepath.Rel(r.workspace.Root, destination)
	return fileOutput{
		Path:    filepath.ToSlash(destinationRel),
		Message: fmt.Sprintf("moved %s to %s", filepath.ToSlash(sourceRel), filepath.ToSlash(destinationRel)),
	}, nil
}

// atomicWrite keeps existing permissions and avoids exposing partially written files.
func atomicWrite(path string, data []byte) error {
	mode := os.FileMode(0o600)
	if info, err := os.Stat(path); err == nil {
		mode = info.Mode().Perm()
	} else if !os.IsNotExist(err) {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".coder-write-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}

var patchPath = regexp.MustCompile(`^(?:---|\+\+\+) [ab]/(.+?)(?:\t.*)?$`)

func (r *Registry) applyPatch(ctx context.Context, in applyPatchInput) (commandOutput, error) {
	if strings.TrimSpace(in.Patch) == "" {
		return commandOutput{}, fmt.Errorf("patch is required")
	}
	for _, line := range strings.Split(in.Patch, "\n") {
		match := patchPath.FindStringSubmatch(line)
		if len(match) != 2 {
			continue
		}
		name := match[1]
		if name == "/dev/null" {
			continue
		}
		if filepath.IsAbs(name) || strings.HasPrefix(filepath.Clean(name), ".."+string(filepath.Separator)) || filepath.Clean(name) == ".." {
			return commandOutput{}, fmt.Errorf("patch path %q escapes the workspace", name)
		}
		if _, err := r.workspace.Resolve(name, false); err != nil {
			return commandOutput{}, err
		}
	}
	check := exec.CommandContext(ctx, "git", "apply", "--check", "--whitespace=nowarn", "-")
	check.Dir, check.Stdin = r.workspace.Root, strings.NewReader(in.Patch)
	checkResult, err := runProcess(check, r.limits.MaxOutputBytes)
	if err != nil {
		return commandOutput{}, fmt.Errorf("patch validation failed: %w", err)
	}
	if !checkResult.Succeeded {
		checkResult.Error = prefixCommandError("patch validation failed", checkResult.Error)
		return checkResult, nil
	}
	apply := exec.CommandContext(ctx, "git", "apply", "--whitespace=nowarn", "-")
	apply.Dir, apply.Stdin = r.workspace.Root, strings.NewReader(in.Patch)
	result, err := runProcess(apply, r.limits.MaxOutputBytes)
	if err != nil {
		return commandOutput{}, fmt.Errorf("apply patch: %w", err)
	}
	if !result.Succeeded {
		result.Error = prefixCommandError("apply patch", result.Error)
		return result, nil
	}
	if result.Output == "" {
		result.Output = "patch applied"
	}
	return result, nil
}

func (r *Registry) fixedCommand(ctx context.Context, name string, args ...string) (commandOutput, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = r.workspace.Root
	return runProcess(cmd, r.limits.MaxOutputBytes)
}

func runProcess(cmd *exec.Cmd, limit int) (commandOutput, error) {
	result, err := executil.Run(cmd, limit)
	return commandOutcome(result, err, cmd.Path)
}

func prefixCommandError(prefix, message string) string {
	if message == "" {
		return prefix
	}
	return prefix + ": " + message
}
