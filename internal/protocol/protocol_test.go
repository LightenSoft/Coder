package protocol

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
)

func requestMessage() Request {
	return Request{
		Protocol: Name,
		Version:  CurrentVersion,
		Type:     MessageRequest,
		ID:       "req-1",
		Method:   "initialize",
		Params:   json.RawMessage("{\"client\":{\"name\":\"coder-ide\",\"version\":\"dev\"},\"supported_versions\":[{\"major\":1,\"minor\":0}],\"capabilities\":[]}"),
	}
}

func TestMessageRoundTrips(t *testing.T) {
	messages := []Message{
		requestMessage(),
		Response{
			Protocol: Name, Version: CurrentVersion, Type: MessageResponse,
			ID: "req-1", Result: json.RawMessage("{\"ready\":true}"),
		},
		ErrorMessage{
			Protocol: Name, Version: CurrentVersion, Type: MessageError,
			ID: "req-1", Error: ErrorBody{Code: "invalid_argument", Message: "bad input"},
		},
		Event{
			Protocol: Name, Version: CurrentVersion, Type: MessageEvent,
			Name: "engine.state", Sequence: 1, Payload: json.RawMessage("{\"state\":\"ready\"}"),
		},
	}
	for _, message := range messages {
		t.Run(string(message.messageType()), func(t *testing.T) {
			encoded, err := MarshalMessage(message)
			if err != nil {
				t.Fatalf("MarshalMessage() error = %v", err)
			}
			decoded, err := DecodeMessage(encoded)
			if err != nil {
				t.Fatalf("DecodeMessage() error = %v", err)
			}
			if decoded.messageType() != message.messageType() {
				t.Fatalf("decoded type = %q, want %q", decoded.messageType(), message.messageType())
			}
		})
	}
}

func TestDecodeMessageRejectsMalformedAndUnknownSemantics(t *testing.T) {
	tests := []struct {
		name string
		data string
	}{
		{"malformed JSON", "{\"type\":\"request\""},
		{"unknown type", "{\"protocol\":\"coder.engine\",\"version\":{\"major\":1,\"minor\":0},\"type\":\"hello\"}"},
		{"unknown envelope field", "{\"protocol\":\"coder.engine\",\"version\":{\"major\":1,\"minor\":0},\"type\":\"request\",\"id\":\"1\",\"method\":\"health.get\",\"params\":{},\"surprise\":true}"},
		{"missing id", "{\"protocol\":\"coder.engine\",\"version\":{\"major\":1,\"minor\":0},\"type\":\"request\",\"method\":\"health.get\",\"params\":{}}"},
		{"non-object params", "{\"protocol\":\"coder.engine\",\"version\":{\"major\":1,\"minor\":0},\"type\":\"request\",\"id\":\"1\",\"method\":\"health.get\",\"params\":[] }"},
		{"invalid protocol", "{\"protocol\":\"other\",\"version\":{\"major\":1,\"minor\":0},\"type\":\"request\",\"id\":\"1\",\"method\":\"health.get\",\"params\":{}}"},
		{"empty payload", "{\"protocol\":\"coder.engine\",\"version\":{\"major\":1,\"minor\":0},\"type\":\"event\",\"name\":\"health.changed\",\"sequence\":1}"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, err := DecodeMessage([]byte(test.data)); err == nil {
				t.Fatal("DecodeMessage() unexpectedly succeeded")
			}
		})
	}
}

func TestDecodeMessageRejectsUnsupportedVersions(t *testing.T) {
	for _, version := range []string{"{\"major\":2,\"minor\":0}", "{\"major\":1,\"minor\":1}"} {
		data := []byte("{\"protocol\":\"coder.engine\",\"version\":" + version + ",\"type\":\"request\",\"id\":\"1\",\"method\":\"health.get\",\"params\":{}}")
		if _, err := DecodeMessage(data); err == nil {
			t.Fatalf("accepted version %s", version)
		}
	}
	if err := ValidateVersion(Version{Major: 2, Minor: 0}); !errors.Is(err, ErrUnsupportedMajor) {
		t.Fatalf("ValidateVersion() error = %v, want unsupported major", err)
	}
	if err := ValidateVersion(Version{Major: 1, Minor: 1}); !errors.Is(err, ErrUnsupportedMinor) {
		t.Fatalf("ValidateVersion() error = %v, want unsupported minor", err)
	}
}

func TestDecodeInitializeParamsRejectsUnknownNestedFields(t *testing.T) {
	valid := json.RawMessage("{\"client\":{\"name\":\"coder-ide\",\"version\":\"dev\"},\"supported_versions\":[{\"major\":1,\"minor\":0}],\"capabilities\":[]}")
	params, err := DecodeInitializeParams(valid)
	if err != nil {
		t.Fatalf("DecodeInitializeParams() error = %v", err)
	}
	if params.Client.Name != "coder-ide" || len(params.SupportedVersions) != 1 {
		t.Fatalf("decoded initialize params = %+v", params)
	}

	unknown := json.RawMessage("{\"client\":{\"name\":\"coder-ide\",\"version\":\"dev\",\"future\":true},\"supported_versions\":[{\"major\":1,\"minor\":0}],\"capabilities\":[]}")
	if _, err := DecodeInitializeParams(unknown); !errors.Is(err, ErrInvalidMessage) {
		t.Fatalf("DecodeInitializeParams() error = %v, want ErrInvalidMessage", err)
	}
}

func TestNegotiateVersionsAndCapabilities(t *testing.T) {
	params := InitializeParams{
		Client:            ClientInfo{Name: "coder-ide", Version: "dev"},
		SupportedVersions: []Version{{Major: 2, Minor: 0}, {Major: 1, Minor: 0}},
		Capabilities:      []Capability{{Name: "events.basic", Required: true}, {Name: "future.optional"}},
	}
	result, err := Negotiate(params, ClientInfo{Name: "coder-engine", Version: "dev"}, []string{"events.basic"})
	if err != nil {
		t.Fatalf("Negotiate() error = %v", err)
	}
	if result.ProtocolVersion != CurrentVersion {
		t.Fatalf("selected version = %+v", result.ProtocolVersion)
	}
	if len(result.Capabilities) != 1 || result.Capabilities[0] != "events.basic" {
		t.Fatalf("negotiated capabilities = %#v", result.Capabilities)
	}
}

func TestNegotiateRejectsUnsupportedMajorAndRequiredCapability(t *testing.T) {
	params := InitializeParams{
		Client:            ClientInfo{Name: "coder-ide", Version: "dev"},
		SupportedVersions: []Version{{Major: 2}},
	}
	_, err := Negotiate(params, ClientInfo{Name: "coder-engine", Version: "dev"}, nil)
	if !errors.Is(err, ErrUnsupportedMajor) {
		t.Fatalf("error = %v, want unsupported major", err)
	}

	params.SupportedVersions = []Version{CurrentVersion}
	params.Capabilities = []Capability{{Name: "operations.cancel", Required: true}}
	_, err = Negotiate(params, ClientInfo{Name: "coder-engine", Version: "dev"}, nil)
	var protocolErr *ProtocolError
	if !errors.As(err, &protocolErr) || protocolErr.Code != CodeUnsupportedCapability {
		t.Fatalf("error = %v, want unsupported capability", err)
	}
}

func TestNegotiateRejectsDuplicateVersionsAndCapabilities(t *testing.T) {
	params := InitializeParams{
		Client:            ClientInfo{Name: "coder-ide", Version: "dev"},
		SupportedVersions: []Version{CurrentVersion, CurrentVersion},
	}
	_, err := Negotiate(params, ClientInfo{Name: "coder-engine", Version: "dev"}, nil)
	if err == nil {
		t.Fatal("duplicate versions were accepted")
	}

	params.SupportedVersions = []Version{CurrentVersion}
	params.Capabilities = []Capability{{Name: "events.basic"}, {Name: "events.basic"}}
	_, err = Negotiate(params, ClientInfo{Name: "coder-engine", Version: "dev"}, []string{"events.basic"})
	if err == nil {
		t.Fatal("duplicate capabilities were accepted")
	}
}

func TestDecoderReadsConsecutiveFrames(t *testing.T) {
	var stream bytes.Buffer
	for i := 0; i < 2; i++ {
		message := requestMessage()
		message.ID = string(rune('1' + i))
		if err := WriteMessage(&stream, message); err != nil {
			t.Fatal(err)
		}
	}
	decoder := NewDecoder(&stream)
	for i := 0; i < 2; i++ {
		message, err := decoder.Read()
		if err != nil {
			t.Fatalf("Read() #%d error = %v", i, err)
		}
		if message.(Request).ID != string(rune('1'+i)) {
			t.Fatalf("unexpected ID on frame %d", i)
		}
	}
	if _, err := decoder.Read(); !errors.Is(err, io.EOF) {
		t.Fatalf("final Read() error = %v, want EOF", err)
	}
}

func TestDecoderRejectsEmptyMalformedAndTruncatedFrames(t *testing.T) {
	tests := []struct {
		name string
		data string
		want error
	}{
		{"blank", "\n", ErrEmptyFrame},
		{"malformed", "{bad json}\n", ErrInvalidMessage},
		{"truncated", "{\"type\":\"request\"}", ErrTruncatedFrame},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			decoder := NewDecoder(strings.NewReader(test.data))
			_, err := decoder.Read()
			if !errors.Is(err, test.want) {
				t.Fatalf("Read() error = %v, want %v", err, test.want)
			}
		})
	}
}

func TestDecoderRejectsOversizedFrameAndRecoversAtNextLine(t *testing.T) {
	valid, err := MarshalMessage(requestMessage())
	if err != nil {
		t.Fatal(err)
	}
	if len(valid) >= 512 {
		t.Fatalf("test request unexpectedly large: %d bytes", len(valid))
	}
	stream := strings.Repeat("x", 600) + "\n" + string(valid) + "\n"
	decoder, err := NewDecoderWithMaxFrameSize(strings.NewReader(stream), 512)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := decoder.Read(); !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("first Read() error = %v", err)
	}
	message, err := decoder.Read()
	if err != nil {
		t.Fatalf("second Read() error = %v", err)
	}
	if message.(Request).ID != "req-1" {
		t.Fatalf("second frame ID = %q", message.(Request).ID)
	}
}

func TestDecoderRejectsOversizedUnterminatedFrame(t *testing.T) {
	decoder, err := NewDecoderWithMaxFrameSize(strings.NewReader(strings.Repeat("x", 600)), 512)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := decoder.Read(); !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("Read() error = %v", err)
	}
}

func TestWriteMessageAddsOneNewlineAndRejectsInvalidMessage(t *testing.T) {
	var output bytes.Buffer
	if err := WriteMessage(&output, requestMessage()); err != nil {
		t.Fatal(err)
	}
	if !bytes.HasSuffix(output.Bytes(), []byte("\n")) {
		t.Fatalf("missing LF terminator: %q", output.String())
	}
	if bytes.Count(output.Bytes(), []byte("\n")) != 1 {
		t.Fatalf("unexpected embedded newlines: %q", output.String())
	}
	invalidMessage := requestMessage()
	invalidMessage.ID = ""
	if err := WriteMessage(&output, invalidMessage); err == nil {
		t.Fatal("invalid message was accepted")
	}
}

type shortWriter struct{}

func (shortWriter) Write([]byte) (int, error) { return 0, nil }

func TestWriteMessageRejectsWriterWithoutProgress(t *testing.T) {
	if err := WriteMessage(shortWriter{}, requestMessage()); !errors.Is(err, io.ErrShortWrite) {
		t.Fatalf("WriteMessage() error = %v, want io.ErrShortWrite", err)
	}
}

func TestDecoderRejectsNilReaderAndInvalidLimit(t *testing.T) {
	if _, err := NewDecoderWithMaxFrameSize(nil, 10); err == nil {
		t.Fatal("nil reader was accepted")
	}
	if _, err := NewDecoderWithMaxFrameSize(strings.NewReader(""), MaxFrameBytes+1); err == nil {
		t.Fatal("oversized limit was accepted")
	}
}
