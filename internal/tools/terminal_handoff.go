package tools

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	agentic "github.com/regularkevvv/agentic"
	activityevents "github.com/ubpat16/coder/internal/activity"
	"github.com/ubpat16/coder/internal/session"
)

const maxTerminalHandoffCommandBytes = 8 * 1024

func validateTerminalHandoffCommand(input string) (string, error) {
	command := strings.TrimSpace(input)
	if command == "" {
		return "", errors.New("a command is required")
	}
	if len(command) > maxTerminalHandoffCommandBytes {
		return "", fmt.Errorf("the proposed command exceeds %d bytes", maxTerminalHandoffCommandBytes)
	}
	if strings.ContainsAny(command, "\r\n\x00\t") {
		return "", errors.New("the proposed command must be a single line without control characters")
	}
	return command, nil
}

func (r *Registry) suggestTerminalHandoff(ctx context.Context, input terminalHandoffInput) (terminalHandoffOutput, error) {
	if r == nil || r.workspace == nil {
		return terminalHandoffOutput{}, errors.New("terminal handoff is unavailable without an active workspace")
	}
	if r.activity == nil {
		return terminalHandoffOutput{}, errors.New("terminal handoff event transport is unavailable")
	}
	command, err := validateTerminalHandoffCommand(input.Command)
	if err != nil {
		return terminalHandoffOutput{}, err
	}
	workingDirectory, err := resolveTerminalHandoffDirectory(r.workspace.Root, input.WorkingDirectory)
	if err != nil {
		return terminalHandoffOutput{}, err
	}
	call, ok := agentic.CurrentToolCall(ctx)
	if !ok || strings.TrimSpace(call.ID) == "" {
		return terminalHandoffOutput{}, errors.New("terminal handoff must be associated with an active Agent tool call")
	}
	sessionID, ok := session.IDFromContext(ctx)
	if !ok || sessionID == "" {
		return terminalHandoffOutput{}, errors.New("terminal handoff must be associated with an active Agent session")
	}

	now := time.Now().UTC()
	r.activity.Publish(ctx, activityevents.Event{
		Type:      activityevents.EventTerminalHandoffProposed,
		SessionID: sessionID,
		CallID:    call.ID,
		Name:      "suggest_terminal_handoff",
		Handoff: &activityevents.TerminalHandoffProposal{
			CallID:           call.ID,
			Command:          command,
			WorkingDirectory: workingDirectory,
			At:               now,
		},
		At: now,
	})
	return terminalHandoffOutput{
		ProposalID:       call.ID,
		WorkingDirectory: workingDirectory,
		Message:          "The command was proposed for user review. It has not been executed.",
	}, nil
}

func resolveTerminalHandoffDirectory(workspaceRoot, requested string) (string, error) {
	root, err := filepath.EvalSymlinks(workspaceRoot)
	if err != nil {
		return "", fmt.Errorf("resolve workspace root: %w", err)
	}
	root, err = filepath.Abs(root)
	if err != nil {
		return "", fmt.Errorf("resolve workspace root: %w", err)
	}
	rootInfo, err := os.Stat(root)
	if err != nil || !rootInfo.IsDir() {
		return "", errors.New("the active workspace root is not an available directory")
	}

	requested = strings.TrimSpace(requested)
	candidate := root
	if requested != "" {
		if filepath.IsAbs(requested) {
			candidate = requested
		} else {
			candidate = filepath.Join(root, requested)
		}
	}
	resolved, err := filepath.EvalSymlinks(candidate)
	if err != nil {
		return "", fmt.Errorf("resolve proposed working directory: %w", err)
	}
	resolved, err = filepath.Abs(resolved)
	if err != nil {
		return "", fmt.Errorf("resolve proposed working directory: %w", err)
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.IsDir() {
		return "", errors.New("the proposed working directory must be an existing directory")
	}
	relative, err := filepath.Rel(root, resolved)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) || filepath.IsAbs(relative) {
		return "", errors.New("the proposed working directory must remain inside the active workspace")
	}
	return resolved, nil
}
