package tui

import (
	"context"
	"testing"

	agentic "github.com/regularkevvv/agentic"
)

type contextCaptureEngine struct {
	ctx context.Context
}

func (e *contextCaptureEngine) RunStream(ctx context.Context, _ string, _ string, _ []agentic.Message) (*agentic.StreamResult, []string, error) {
	e.ctx = ctx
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
