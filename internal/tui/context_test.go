package tui

import (
	"context"
	"testing"

	agentic "github.com/regularkevvv/agentic"
	"github.com/ubpat16/coder/internal/session"
)

type contextCaptureEngine struct {
	ctx            context.Context
	conversationID string
}

func (e *contextCaptureEngine) RunStream(ctx context.Context, conversationID string, _ string, _ []agentic.Message) (*agentic.StreamResult, []string, error) {
	e.ctx = ctx
	e.conversationID = conversationID
	return nil, nil, context.Canceled
}

type contextValueKey struct{}

func TestSubmitDerivesTurnContextFromApplicationContext(t *testing.T) {
	base, cancel := context.WithCancel(context.WithValue(context.Background(), contextValueKey{}, "trace-parent"))
	defer cancel()

	engine := &contextCaptureEngine{}
	m := New(Options{
		AppContext: base,
		Engine:     engine,
		Workspace:  t.TempDir(),
	})
	m.historyCache = []agentic.Message{agentic.NewTextMessage(agentic.RoleUser, "earlier context")}

	cmd := m.submit("inspect the project")
	if cmd == nil {
		t.Fatal("submit returned no command")
	}
	_ = cmd()

	if engine.ctx == nil {
		t.Fatal("agent engine did not receive a context")
	}
	if got := engine.ctx.Value(contextValueKey{}); got != "trace-parent" {
		t.Fatalf("turn context value = %v, want inherited app trace value", got)
	}

	cancel()
	if err := engine.ctx.Err(); err != context.Canceled {
		t.Fatalf("turn context error after app cancellation = %v, want context.Canceled", err)
	}
}

func TestSubmitKeepsLogicalSessionSeparateFromConversationGeneration(t *testing.T) {
	store, err := session.NewStore(t.TempDir(), "/workspace/generation-test")
	if err != nil {
		t.Fatal(err)
	}
	logicalSessionID, err := store.New("test/model")
	if err != nil {
		t.Fatal(err)
	}
	conversationID, err := store.ResetConversation(logicalSessionID)
	if err != nil {
		t.Fatal(err)
	}

	engine := &contextCaptureEngine{}
	m := New(Options{
		Workspace: "/workspace/generation-test", Sessions: store,
		SessionID: logicalSessionID, Engine: engine,
	})
	cmd := m.submit("continue the approved plan")
	if cmd == nil {
		t.Fatal("submit returned no command")
	}
	_ = cmd()

	if engine.conversationID != conversationID {
		t.Fatalf("Agentic conversation ID = %q, want generation ID %q", engine.conversationID, conversationID)
	}
	logicalID, ok := session.IDFromContext(engine.ctx)
	if !ok || logicalID != logicalSessionID {
		t.Fatalf("model context session ID = %q, valid=%t; want logical session %q", logicalID, ok, logicalSessionID)
	}
}
