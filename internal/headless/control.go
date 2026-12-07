package headless

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"

	"github.com/ubpat16/coder/internal/engine"
	"github.com/ubpat16/coder/internal/protocol"
)

const (
	controlCapabilityHealth   = "health.get"
	controlCapabilityShutdown = "shutdown"
)

// serveControlProtocol owns the process stdin/stdout protocol after the
// bootstrap readiness line. This phase intentionally exposes only initialize,
// health and shutdown; operation RPCs are added with the dispatcher phase.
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

	type inbound struct {
		message protocol.Message
		err     error
	}
	incoming := make(chan inbound, 1)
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
			case incoming <- inbound{message: message, err: err}:
			case <-ctx.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()

	var writeMu sync.Mutex
	write := func(message protocol.Message) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		return protocol.WriteMessage(output, message)
	}
	respondError := func(id, code, message string, retryable bool) error {
		return write(protocol.ErrorMessage{
			Protocol: protocol.Name,
			Version:  protocol.CurrentVersion,
			Type:     protocol.MessageError,
			ID:       id,
			Error: protocol.ErrorBody{
				Code:      code,
				Message:   message,
				Retryable: retryable,
			},
		})
	}
	respond := func(id string, result any) error {
		encoded, err := json.Marshal(result)
		if err != nil {
			return fmt.Errorf("encode control response: %w", err)
		}
		return write(protocol.Response{
			Protocol: protocol.Name,
			Version:  protocol.CurrentVersion,
			Type:     protocol.MessageResponse,
			ID:       id,
			Result:   encoded,
		})
	}

	initialized := false
	for {
		select {
		case <-ctx.Done():
			return nil
		case event := <-incoming:
			if errors.Is(event.err, io.EOF) {
				cancel()
				return nil
			}
			if event.err != nil {
				return fmt.Errorf("read sidecar control frame: %w", event.err)
			}
			request, ok := event.message.(protocol.Request)
			if !ok {
				return fmt.Errorf("sidecar host message must be a request")
			}

			if !initialized {
				if request.Method != "initialize" {
					_ = respondError(request.ID, "failed_precondition", "initialize must be the first sidecar request", false)
					return fmt.Errorf("sidecar received %q before initialize", request.Method)
				}
				params, err := protocol.DecodeInitializeParams(request.Params)
				if err != nil {
					_ = respondError(request.ID, "invalid_argument", "initialize parameters are invalid", false)
					return fmt.Errorf("decode sidecar initialize request: %w", err)
				}
				result, err := protocol.Negotiate(params, protocol.ClientInfo{
					Name:    "coder-engine",
					Version: version,
				}, []string{controlCapabilityHealth, controlCapabilityShutdown})
				if err != nil {
					var protocolErr *protocol.ProtocolError
					if errors.As(err, &protocolErr) {
						code := string(protocolErr.Code)
						_ = respondError(request.ID, code, protocolErr.Error(), false)
					} else {
						_ = respondError(request.ID, "unsupported_version", "no compatible protocol version is available", false)
					}
					return fmt.Errorf("negotiate sidecar protocol: %w", err)
				}
				if err := respond(request.ID, result); err != nil {
					return fmt.Errorf("write sidecar initialize response: %w", err)
				}
				initialized = true
				continue
			}

			switch request.Method {
			case controlCapabilityHealth:
				if err := requireEmptyParams(request.Params); err != nil {
					if writeErr := respondError(request.ID, "invalid_argument", "health.get does not accept parameters", false); writeErr != nil {
						return writeErr
					}
					continue
				}
				health, err := service.Health(ctx)
				if err != nil {
					if writeErr := respondError(request.ID, "unavailable", "engine health is unavailable", true); writeErr != nil {
						return writeErr
					}
					continue
				}
				if err := respond(request.ID, health); err != nil {
					return fmt.Errorf("write health response: %w", err)
				}
			case controlCapabilityShutdown:
				if err := requireEmptyParams(request.Params); err != nil {
					if writeErr := respondError(request.ID, "invalid_argument", "shutdown does not accept parameters", false); writeErr != nil {
						return writeErr
					}
					continue
				}
				if err := respond(request.ID, map[string]bool{"stopping": true}); err != nil {
					return fmt.Errorf("write shutdown response: %w", err)
				}
				cancel()
				return nil
			default:
				if err := respondError(request.ID, "method_not_found", "sidecar method is not available in this protocol phase", false); err != nil {
					return fmt.Errorf("write unsupported method response: %w", err)
				}
			}
		}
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
	return nil
}

