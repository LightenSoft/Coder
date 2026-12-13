package headless

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/ubpat16/coder/internal/engine"
	"github.com/ubpat16/coder/internal/protocol"
)

const (
	controlCapabilityHealth   = "health.get"
	controlCapabilityShutdown = "shutdown"
)

var controlCapabilities = []string{
	controlCapabilityHealth,
	controlCapabilityShutdown,
	"sessions.list",
	"sessions.create",
	"sessions.resume",
	"sessions.close",
	"sessions.recovery.get",
	"sessions.checkpoints.list",
	"sessions.checkpoints.restore",
	"sessions.checkpoints.review.acknowledge",
	"operations.submit",
	"operations.get",
	"operations.list",
	"terminal.output.preview",
	"operations.cancel",
	"operations.reconcile",
	"operations.events.subscribe",
	"operations.events.unsubscribe",
	"approvals.list_pending",
	"approvals.respond",
	"planning.get",
	"planning.recommendation.decide",
	"planning.plan.decide",
	"planning.plan.amend",
	"planning.plan.status.set",
	"models.get",
	"models.select",
	"usage.report.get",
	"usage.export.csv",
	"git.repositories.list",
	"git.status.get",
	"git.diff.get",
	"git.stage",
	"git.unstage",
	"git.discard",
	"git.commit",
	"git.reset.soft",
	"git.branches.list",
	"git.branch.create",
	"git.branch.switch",
	"git.history.list",
}

// serveControlProtocol owns process stdin/stdout after the bootstrap readiness
// record. It requires initialize before dispatching application requests.
func serveControlProtocol(
	ctx context.Context,
	cancel context.CancelFunc,
	input io.Reader,
	output io.Writer,
	service engine.EngineService,
	version string,
) error {
	if input == nil {
		return errors.New("control protocol requires stdin")
	}
	if output == nil {
		return errors.New("control protocol requires stdout")
	}
	if service == nil {
		return errors.New("control protocol requires an engine service")
	}

	incoming := make(chan controlInbound, maxControlInFlight)
	if closer, ok := input.(io.Closer); ok {
		go func() {
			<-ctx.Done()
			_ = closer.Close()
		}()
	}
	go func() {
		decoder := protocol.NewDecoder(input)
		for {
			message, err := decoder.Read()
			select {
			case incoming <- controlInbound{message: message, err: err}:
			case <-ctx.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()

	writer := &controlProtocolWriter{output: output}
	first, err := receiveControlMessage(ctx, incoming)
	if err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, context.Canceled) {
			cancel()
			return nil
		}
		return err
	}
	request, ok := first.(protocol.Request)
	if !ok {
		return errors.New("sidecar host message must be a request")
	}
	if request.Method != "initialize" {
		_ = writer.writeError(request.ID, "failed_precondition", "initialize must be the first sidecar request", false)
		return fmt.Errorf("sidecar received %q before initialize", request.Method)
	}
	params, err := protocol.DecodeInitializeParams(request.Params)
	if err != nil {
		_ = writer.writeError(request.ID, "invalid_argument", "initialize parameters are invalid", false)
		return fmt.Errorf("decode sidecar initialize request: %w", err)
	}
	result, err := protocol.Negotiate(params, protocol.ClientInfo{
		Name:    "coder-engine",
		Version: version,
	}, controlCapabilities)
	if err != nil {
		var protocolErr *protocol.ProtocolError
		if errors.As(err, &protocolErr) {
			_ = writer.writeError(request.ID, string(protocolErr.Code), protocolErr.Error(), false)
		} else {
			_ = writer.writeError(request.ID, "unsupported_version", "no compatible protocol version is available", false)
		}
		return fmt.Errorf("negotiate sidecar protocol: %w", err)
	}
	if err := writer.writeResponse(request.ID, result); err != nil {
		return fmt.Errorf("write sidecar initialize response: %w", err)
	}

	dispatcher := newControlDispatcher(ctx, cancel, service, writer)
	return dispatcher.serve(incoming)
}

func receiveControlMessage(ctx context.Context, incoming <-chan controlInbound) (protocol.Message, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case item := <-incoming:
		if item.err != nil {
			return nil, item.err
		}
		return item.message, nil
	}
}

func requireEmptyParams(raw json.RawMessage) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return errors.New("parameters must be an empty JSON object")
	}
	var params struct{}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&params); err != nil {
		return err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		if err == nil {
			return errors.New("multiple JSON values in parameters")
		}
		return err
	}
	return nil
}
