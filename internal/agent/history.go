package agent

import (
	"context"
	"fmt"
	"reflect"
	"strings"

	agentic "github.com/regularkevvv/agentic"
)

// preserveLatestUserTurn wraps the configured history processors so context
// trimming cannot remove the most recent real user request. If the processors
// remove it, the original current-turn suffix is restored in chronological
// order. Tool calls/results in the resulting history are then kept as complete
// pairs only; dangling calls and orphaned results are not sent to providers.
func preserveLatestUserTurn(next agentic.HistoryProcessor) agentic.HistoryProcessor {
	return agentic.HistoryProcessorFunc(func(ctx context.Context, messages []agentic.Message) ([]agentic.Message, error) {
		processed := messages
		var err error
		if next != nil {
			processed, err = next.Process(ctx, messages)
			if err != nil {
				return nil, err
			}
		}

		latestUser := -1
		for i := range messages {
			if messages[i].Role == agentic.RoleUser && strings.TrimSpace(messages[i].GetTextContent()) != "" {
				latestUser = i
			}
		}

		// An empty history is valid for a brand-new run: Agentic supplies the
		// current RunStream prompt separately. There is nothing to preserve yet.
		if latestUser < 0 {
			return repairToolPairs(processed), nil
		}

		latestQuery := strings.TrimSpace(messages[latestUser].GetTextContent())
		if !containsUserQuery(processed, latestQuery) {
			processed = restoreLatestTurnSuffix(processed, messages[latestUser:])
		}

		processed = repairToolPairs(processed)
		if !containsUserQuery(processed, latestQuery) {
			return nil, fmt.Errorf("history processing removed the latest user request; refusing to send an invalid provider conversation")
		}
		return processed, nil
	})
}

func containsUserQuery(messages []agentic.Message, query string) bool {
	for _, message := range messages {
		if message.Role == agentic.RoleUser && strings.TrimSpace(message.GetTextContent()) == query {
			return true
		}
	}
	return false
}

// restoreLatestTurnSuffix preserves the most recent user message and every
// subsequent assistant/tool message from the original history. Before adding
// the suffix, it removes the largest trailing overlap already retained by the
// processor, preventing duplicated tool calls/results.
func restoreLatestTurnSuffix(processed, latestTurn []agentic.Message) []agentic.Message {
	if len(latestTurn) == 0 {
		return append([]agentic.Message(nil), processed...)
	}

	maxOverlap := min(len(processed), len(latestTurn))
	overlap := 0
	for size := maxOverlap; size > 0 && overlap == 0; size-- {
		processedTail := processed[len(processed)-size:]
		for start := 0; start+size <= len(latestTurn); start++ {
			match := true
			for i := 0; i < size; i++ {
				if !sameMessage(processedTail[i], latestTurn[start+i]) {
					match = false
					break
				}
			}
			if match {
				overlap = size
				break
			}
		}
	}

	prefix := processed
	if overlap > 0 {
		prefix = processed[:len(processed)-overlap]
	}
	restored := make([]agentic.Message, 0, len(prefix)+len(latestTurn))
	restored = append(restored, prefix...)
	restored = append(restored, latestTurn...)
	return restored
}

func sameMessage(a, b agentic.Message) bool {
	// Message contains slices and maps; the structural comparison avoids
	// serializing provider-specific payloads merely to detect overlap.
	return reflect.DeepEqual(a, b)
}

func repairToolPairs(messages []agentic.Message) []agentic.Message {
	callIDs := make(map[string]struct{})
	resultIDs := make(map[string]struct{})
	for _, message := range messages {
		for _, call := range message.GetToolUses() {
			if call.ID != "" {
				callIDs[call.ID] = struct{}{}
			}
		}
		for _, result := range message.GetToolResults() {
			if result.ToolUseID != "" {
				resultIDs[result.ToolUseID] = struct{}{}
			}
		}
	}

	repaired := make([]agentic.Message, 0, len(messages))
	for _, message := range messages {
		switch message.Role {
		case agentic.RoleAssistant:
			parts := make([]agentic.Part, 0, len(message.Content))
			for _, part := range message.Content {
				if part.Type == agentic.ContentToolUse {
					if part.ToolUse == nil {
						continue
					}
					if _, ok := resultIDs[part.ToolUse.ID]; !ok {
						continue
					}
				}
				parts = append(parts, part)
			}
			message.Content = parts
			if len(parts) > 0 {
				repaired = append(repaired, message)
			}

		case agentic.RoleTool:
			parts := make([]agentic.Part, 0, len(message.Content))
			for _, part := range message.Content {
				if part.Type == agentic.ContentToolResult {
					if part.ToolResult == nil {
						continue
					}
					if _, ok := callIDs[part.ToolResult.ToolUseID]; !ok {
						continue
					}
				}
				parts = append(parts, part)
			}
			message.Content = parts
			if len(parts) > 0 {
				repaired = append(repaired, message)
			}

		default:
			repaired = append(repaired, message)
		}
	}
	return repaired
}
