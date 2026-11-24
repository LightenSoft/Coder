package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"

	agentic "github.com/regularkevvv/agentic"
)

const completionToolName = "coder_finish"

type completionToolInput struct {
	FinalMessage string `json:"final_message" description:"The final user-facing response or execution handoff. When the tool-call budget is reached, summarize completed work, verification, unfinished work, blockers, and the next action truthfully."`
}

type completionContextKey struct{}

type completionState struct {
	mu        sync.Mutex
	completed bool
}

func withCompletionState(ctx context.Context) (context.Context, *completionState) {
	state := &completionState{}
	return context.WithValue(ctx, completionContextKey{}, state), state
}

func completionStateFromContext(ctx context.Context) *completionState {
	state, _ := ctx.Value(completionContextKey{}).(*completionState)
	return state
}

func (s *completionState) markCompleted() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.completed = true
	s.mu.Unlock()
}

func (s *completionState) isCompleted() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.completed
}

func completionToolDefinition() agentic.Tool {
	return agentic.MustNewToolFromStruct(
		completionToolName,
		"Explicitly finish the current Coder turn. Put the final user-facing response or execution handoff in final_message. Use this when the request is complete, or when Coder instructs you that the tool-call budget is reached and you must hand control back with unfinished work clearly summarized. A budget handoff does not mean the overall task is complete; /continue can resume it. Do not call this merely to announce work you are about to do.",
		completionToolInput{},
	)
}

func withCompletionTool(tools []agentic.Tool) []agentic.Tool {
	result := append([]agentic.Tool(nil), tools...)
	for _, tool := range result {
		if tool.Function.Name == completionToolName {
			return result
		}
	}
	return append(result, completionToolDefinition())
}

func validateCompletionSignal(ctx context.Context, output string) error {
	state := completionStateFromContext(ctx)
	if state == nil || !state.isCompleted() {
		return errors.New("Coder turn is not complete: ordinary assistant text is progress, not a completion signal; continue with tools while the budget remains, or call coder_finish with a truthful handoff when TOOL-CALL BUDGET REACHED is present")
	}
	if strings.TrimSpace(output) == "" {
		return errors.New("coder_finish must include a non-empty final_message")
	}
	return nil
}

func parseCompletionInput(input map[string]interface{}) (string, error) {
	value, ok := input["final_message"].(string)
	if !ok {
		return "", fmt.Errorf("%s requires a string final_message", completionToolName)
	}
	value = strings.TrimSpace(value)
	if value == "" {
		return "", fmt.Errorf("%s requires a non-empty final_message", completionToolName)
	}
	return value, nil
}

func parseCompletionArguments(raw string) (string, error) {
	var input completionToolInput
	if err := json.Unmarshal([]byte(raw), &input); err != nil {
		return "", fmt.Errorf("decode %s arguments: %w", completionToolName, err)
	}
	message := strings.TrimSpace(input.FinalMessage)
	if message == "" {
		return "", fmt.Errorf("%s requires a non-empty final_message", completionToolName)
	}
	return message, nil
}

// completionToolMessage extracts the explicit finish message when the model
// called coder_finish as its only tool in the response. Mixing a completion
// signal with other tool calls is deliberately not accepted: the model must
// finish those operations first, then signal completion in a separate call.
func completionToolMessage(message agentic.Message) (string, bool, error) {
	calls := message.GetToolUses()
	finishCount := 0
	var finish *agentic.ToolUse
	for index := range calls {
		if calls[index].Name == completionToolName {
			finishCount++
			finish = &calls[index]
		}
	}
	if finishCount == 0 {
		return "", false, nil
	}
	if len(calls) != 1 || finishCount != 1 {
		return "", true, fmt.Errorf("%s must be the only tool call in the completion response", completionToolName)
	}
	finalMessage, err := parseCompletionInput(finish.Input)
	if err != nil {
		return "", true, err
	}
	return finalMessage, true, nil
}

// normalizeCompletionMessages replaces the internal completion-tool protocol
// with an ordinary assistant message before replaying history to a provider.
// This keeps a synthetic control tool from leaking into future model context.
func normalizeCompletionMessages(messages []agentic.Message) []agentic.Message {
	if len(messages) == 0 {
		return nil
	}
	result := make([]agentic.Message, 0, len(messages))
	for _, message := range messages {
		if message.Role != agentic.RoleAssistant {
			result = append(result, message)
			continue
		}

		calls := message.GetToolUses()
		finishCount := 0
		var finish *agentic.ToolUse
		for index := range calls {
			if calls[index].Name == completionToolName {
				finishCount++
				finish = &calls[index]
			}
		}
		if finishCount == 0 {
			result = append(result, message)
			continue
		}

		if len(calls) == 1 && finishCount == 1 {
			if finalMessage, err := parseCompletionInput(finish.Input); err == nil {
				result = append(result, completionAssistantMessage(message, finalMessage))
				continue
			}
		}

		// A malformed or premature finish call is not part of the durable
		// conversation protocol. Keep ordinary tools and their narration only.
		filtered := agentic.Message{Role: message.Role, Content: make([]agentic.Part, 0, len(message.Content))}
		for _, part := range message.Content {
			if part.Type == agentic.ContentToolUse && part.ToolUse != nil && part.ToolUse.Name == completionToolName {
				continue
			}
			filtered.Content = append(filtered.Content, part)
		}
		if len(filtered.Content) > 0 {
			result = append(result, filtered)
		}
	}
	return result
}

type streamedCompletionCall struct {
	name        string
	initialArgs map[string]interface{}
	args        strings.Builder
}

func (c *streamedCompletionCall) finalMessage() (string, error) {
	if c.args.Len() > 0 {
		return parseCompletionArguments(c.args.String())
	}
	return parseCompletionInput(c.initialArgs)
}

func applyCompletionResponse(ctx context.Context, response *agentic.ChatResponse) *agentic.ChatResponse {
	if response == nil {
		return nil
	}
	finalMessage, present, err := completionToolMessage(response.Message)
	if !present {
		return response
	}

	calls := response.Message.GetToolUses()
	text := strings.TrimSpace(response.Message.GetTextContent())
	switch {
	case len(calls) == 1 && err == nil && text == "":
		if state := completionStateFromContext(ctx); state != nil {
			state.markCompleted()
		}
		response.Message = completionAssistantMessage(response.Message, finalMessage)
	case len(calls) == 1 && err != nil && text == "":
		response.Message = agentic.NewTextMessage(agentic.RoleAssistant, completionRetryMessage(err))
	default:
		response.Message = stripCompletionToolUse(response.Message)
	}
	return response
}

func applyCompletionStream(ctx context.Context, source *agentic.StreamResult) *agentic.StreamResult {
	out := make(chan agentic.StreamEvent, 64)
	result := agentic.NewStreamResult(out)
	go func() {
		defer close(out)

		calls := make(map[string]*streamedCompletionCall)
		finishIDs := make([]string, 0, 1)
		normalToolCalls := 0
		sawText := false

		for event := range source.Events {
			switch event.Type {
			case agentic.StreamEventToolCallStart:
				if event.ToolUse == nil {
					out <- event
					continue
				}
				call := &streamedCompletionCall{
					name:        event.ToolUse.Name,
					initialArgs: event.ToolUse.Input,
				}
				calls[event.ToolUse.ID] = call
				if call.name == completionToolName {
					finishIDs = append(finishIDs, event.ToolUse.ID)
					continue // The internal finish call is not a workspace tool.
				}
				normalToolCalls++
				out <- event

			case agentic.StreamEventToolCallDelta:
				if call := calls[event.ToolCallID]; call != nil && call.name == completionToolName {
					call.args.WriteString(event.Delta)
					continue
				}
				out <- event

			case agentic.StreamEventTextDelta:
				sawText = sawText || strings.TrimSpace(event.Delta) != ""
				out <- event

			case agentic.StreamEventDone:
				if len(finishIDs) > 0 && normalToolCalls == 0 {
					if len(finishIDs) == 1 && !sawText {
						call := calls[finishIDs[0]]
						finalMessage, parseErr := call.finalMessage()
						if parseErr == nil {
							if state := completionStateFromContext(ctx); state != nil {
								state.markCompleted()
							}
							out <- agentic.StreamEvent{Type: agentic.StreamEventTextDelta, Delta: finalMessage}
						} else {
							out <- agentic.StreamEvent{Type: agentic.StreamEventTextDelta, Delta: completionRetryMessage(parseErr)}
						}
					} else {
						out <- agentic.StreamEvent{Type: agentic.StreamEventTextDelta, Delta: completionRetryMessage(fmt.Errorf("%s must be called exactly once", completionToolName))}
					}
				}
				out <- event

			default:
				out <- event
			}
		}
	}()
	return result
}

func completionRetryMessage(err error) string {
	return fmt.Sprintf("The completion signal was not accepted: %v. Continue with ordinary tools if the tool-call budget remains. When TOOL-CALL BUDGET REACHED is present, call %s alone with a non-empty, truthful handoff that identifies unfinished work.", err, completionToolName)
}

func completionAssistantMessage(original agentic.Message, finalMessage string) agentic.Message {
	content := make([]agentic.Part, 0, len(original.Content))
	for _, part := range original.Content {
		// Keep non-text provider metadata (especially signed reasoning blocks)
		// while replacing visible text and removing the internal control tool.
		if part.Type == agentic.ContentText || part.Type == agentic.ContentToolUse {
			continue
		}
		content = append(content, part)
	}
	content = append(content, agentic.Part{Type: agentic.ContentText, Text: finalMessage})
	return agentic.Message{Role: agentic.RoleAssistant, Content: content}
}

func stripCompletionToolUse(message agentic.Message) agentic.Message {
	filtered := agentic.Message{Role: message.Role, Content: make([]agentic.Part, 0, len(message.Content))}
	for _, part := range message.Content {
		if part.Type == agentic.ContentToolUse && part.ToolUse != nil && part.ToolUse.Name == completionToolName {
			continue
		}
		filtered.Content = append(filtered.Content, part)
	}
	return filtered
}
