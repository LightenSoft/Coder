package tools

import (
	"context"

	agentic "github.com/regularkevvv/agentic"
	"github.com/ubpat16/coder/internal/toolbudget"
)

// budgetedToolHandler reserves a per-run tool-call slot before invoking the
// underlying handler. Wrapping the registered handler (rather than individual
// tool implementations) keeps enforcement consistent across all tools.
type budgetedToolHandler struct {
	inner agentic.ToolHandler
}

// configurableToolHandler mirrors Agentic's optional ToolConfig() contract.
// Agentic v0.8.0 keeps the interface in its internal core package rather than
// re-exporting the interface itself; structural typing preserves the contract
// without importing an internal package.
type configurableToolHandler interface {
	agentic.ToolHandler
	ToolConfig() *agentic.ToolConfig
}

func withToolBudget(handler agentic.ToolHandler) agentic.ToolHandler {
	wrapped := &budgetedToolHandler{inner: handler}
	configurable, hasConfig := handler.(configurableToolHandler)
	suspendable, canSuspend := handler.(agentic.SuspendableToolHandler)
	switch {
	case hasConfig && canSuspend:
		return &budgetedConfigurableSuspendableToolHandler{
			budgetedToolHandler: wrapped,
			configurable:        configurable,
			suspendable:         suspendable,
		}
	case hasConfig:
		return &budgetedConfigurableToolHandler{
			budgetedToolHandler: wrapped,
			configurable:        configurable,
		}
	case canSuspend:
		return &budgetedSuspendableToolHandler{
			budgetedToolHandler: wrapped,
			suspendable:         suspendable,
		}
	default:
		return wrapped
	}
}

type budgetedConfigurableToolHandler struct {
	*budgetedToolHandler
	configurable configurableToolHandler
}

func (h *budgetedConfigurableToolHandler) ToolConfig() *agentic.ToolConfig {
	return h.configurable.ToolConfig()
}

type budgetedSuspendableToolHandler struct {
	*budgetedToolHandler
	suspendable agentic.SuspendableToolHandler
}

func (h *budgetedSuspendableToolHandler) MaySuspendToolExecution() bool {
	return h.suspendable.MaySuspendToolExecution()
}

type budgetedConfigurableSuspendableToolHandler struct {
	*budgetedToolHandler
	configurable configurableToolHandler
	suspendable  agentic.SuspendableToolHandler
}

func (h *budgetedConfigurableSuspendableToolHandler) ToolConfig() *agentic.ToolConfig {
	return h.configurable.ToolConfig()
}

func (h *budgetedConfigurableSuspendableToolHandler) MaySuspendToolExecution() bool {
	return h.suspendable.MaySuspendToolExecution()
}

func (h *budgetedToolHandler) Name() string {
	return h.inner.Name()
}

func (h *budgetedToolHandler) Execute(ctx context.Context, input map[string]interface{}, deps any) (interface{}, error) {
	// Resuming a deferred handler continues the same model tool call. Count
	// its first dispatch, but do not charge the budget a second time on resume.
	if _, resumed := agentic.CurrentToolResume(ctx); !resumed {
		if budget, ok := toolbudget.FromContext(ctx); ok {
			if err := budget.TryStart(h.Name()); err != nil {
				return nil, err
			}
		}
	}
	return h.inner.Execute(ctx, input, deps)
}
