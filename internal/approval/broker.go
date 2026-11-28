package approval

import (
	"context"
	"fmt"

	agentic "github.com/regularkevvv/agentic"
)

type Request struct {
	Call       agentic.ToolUse
	RiskLevel  string
	RiskReason string
	Reply      chan bool
}

type Broker struct {
	requests chan Request
}

func NewBroker() *Broker { return &Broker{requests: make(chan Request)} }

func (b *Broker) Requests() <-chan Request { return b.requests }

func (b *Broker) Ask(ctx context.Context, call agentic.ToolUse) (bool, error) {
	return b.AskWithRisk(ctx, call, "", "")
}

// AskWithRisk requests explicit approval and includes the deterministic
// command-risk assessment in the UI request.
func (b *Broker) AskWithRisk(ctx context.Context, call agentic.ToolUse, riskLevel, riskReason string) (bool, error) {
	// Agentic's ApprovalTool callback currently provides the tool name and
	// input but may omit ToolUse.ID. Restore the ID from the public invocation
	// metadata so the approval UI can correlate this request with lifecycle
	// and streamed-output events.
	if call.ID == "" && ctx != nil {
		if current, ok := agentic.CurrentToolCall(ctx); ok && current.ID != "" && current.Name == call.Name {
			call.ID = current.ID
		}
	}
	req := Request{Call: call, RiskLevel: riskLevel, RiskReason: riskReason, Reply: make(chan bool, 1)}
	select {
	case b.requests <- req:
	case <-ctx.Done():
		return false, ctx.Err()
	}
	select {
	case approved := <-req.Reply:
		return approved, nil
	case <-ctx.Done():
		return false, ctx.Err()
	}
}

func (b *Broker) Resolve(req Request, approved bool) error {
	if req.Reply == nil {
		return fmt.Errorf("approval request is no longer active")
	}
	select {
	case req.Reply <- approved:
		return nil
	default:
		return fmt.Errorf("approval request already resolved")
	}
}
