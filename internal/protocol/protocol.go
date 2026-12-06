// Package protocol defines the versioned, transport-neutral wire contract used by
// the local coder-engine sidecar. It has no runtime, UI, or network dependency.
package protocol

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"
)

const (
	Name          = "coder.engine"
	CurrentMajor  = 1
	CurrentMinor  = 0
	MaxFrameBytes = 1 << 20
	MaxIDLength   = 128
	MaxNameLength = 128
)

var (
	ErrUnsupportedProtocol = errors.New("unsupported protocol")
	ErrUnsupportedMajor    = errors.New("unsupported protocol major version")
	ErrUnsupportedMinor    = errors.New("unsupported protocol minor version")
	ErrFrameTooLarge       = errors.New("protocol frame exceeds maximum size")
	ErrEmptyFrame          = errors.New("empty protocol frame")
	ErrTruncatedFrame      = errors.New("protocol frame is missing its terminating newline")
	ErrInvalidMessage      = errors.New("invalid protocol message")
)

type ErrorCode string

const (
	CodeInvalidMessage        ErrorCode = "invalid_message"
	CodeUnsupportedProtocol   ErrorCode = "unsupported_protocol"
	CodeUnsupportedVersion    ErrorCode = "unsupported_version"
	CodeUnsupportedCapability ErrorCode = "unsupported_capability"
)

// ProtocolError is a deterministic, transport-safe protocol failure. Cause is
// local diagnostic context and must never be serialized directly to the peer.
type ProtocolError struct {
	Code    ErrorCode
	Message string
	Cause   error
}

func (e *ProtocolError) Error() string {
	if e == nil {
		return ""
	}
	if e.Message != "" {
		return e.Message
	}
	return string(e.Code)
}

func (e *ProtocolError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

func invalid(message string, cause error) error {
	return &ProtocolError{
		Code:    CodeInvalidMessage,
		Message: message,
		Cause:   errors.Join(ErrInvalidMessage, cause),
	}
}

func unsupportedVersion(message string, cause error) error {
	return &ProtocolError{
		Code:    CodeUnsupportedVersion,
		Message: message,
		Cause:   cause,
	}
}

// Version is the protocol schema version, not the coder-engine binary version.
type Version struct {
	Major int "json:\"major\""
	Minor int "json:\"minor\""
}

var CurrentVersion = Version{Major: CurrentMajor, Minor: CurrentMinor}

// ValidateVersion rejects a different major and a minor newer than this
// implementation. Older minor versions within this major remain compatible.
func ValidateVersion(version Version) error {
	if version.Major <= 0 || version.Minor < 0 {
		return invalid("protocol version must have a positive major and non-negative minor", nil)
	}
	if version.Major != CurrentMajor {
		return unsupportedVersion(
			fmt.Sprintf("unsupported protocol major version %d; supported major is %d", version.Major, CurrentMajor),
			ErrUnsupportedMajor,
		)
	}
	if version.Minor > CurrentMinor {
		return unsupportedVersion(
			fmt.Sprintf("unsupported protocol minor version %d; highest supported minor is %d", version.Minor, CurrentMinor),
			ErrUnsupportedMinor,
		)
	}
	return nil
}

type MessageType string

const (
	MessageRequest  MessageType = "request"
	MessageResponse MessageType = "response"
	MessageError    MessageType = "error"
	MessageEvent    MessageType = "event"
)

// Message is one validated protocol message.
type Message interface {
	messageType() MessageType
}

// Request is a host-to-engine request. Params must be a JSON object.
type Request struct {
	Protocol string          "json:\"protocol\""
	Version  Version         "json:\"version\""
	Type     MessageType     "json:\"type\""
	ID       string          "json:\"id\""
	Method   string          "json:\"method\""
	Params   json.RawMessage "json:\"params\""
}

func (Request) messageType() MessageType { return MessageRequest }

// Response is a successful response to one request. Result may be any JSON value.
type Response struct {
	Protocol string          "json:\"protocol\""
	Version  Version         "json:\"version\""
	Type     MessageType     "json:\"type\""
	ID       string          "json:\"id\""
	Result   json.RawMessage "json:\"result\""
}

func (Response) messageType() MessageType { return MessageResponse }

// ErrorBody is a stable peer-facing error. Local causes and stack traces must
// never be forwarded. Details, when present, must be a JSON object.
type ErrorBody struct {
	Code      string          "json:\"code\""
	Message   string          "json:\"message\""
	Retryable bool            "json:\"retryable\""
	Details   json.RawMessage "json:\"details,omitempty\""
}

// ErrorMessage is a failed response to one request.
type ErrorMessage struct {
	Protocol string      "json:\"protocol\""
	Version  Version     "json:\"version\""
	Type     MessageType "json:\"type\""
	ID       string      "json:\"id\""
	Error    ErrorBody   "json:\"error\""
}

func (ErrorMessage) messageType() MessageType { return MessageError }

// Event is an engine-to-host notification. Sequence increases process-wide.
type Event struct {
	Protocol string          "json:\"protocol\""
	Version  Version         "json:\"version\""
	Type     MessageType     "json:\"type\""
	Name     string          "json:\"name\""
	Sequence uint64          "json:\"sequence\""
	Payload  json.RawMessage "json:\"payload\""
}

func (Event) messageType() MessageType { return MessageEvent }

// ClientInfo identifies a protocol peer. Version is its application version.
type ClientInfo struct {
	Name    string "json:\"name\""
	Version string "json:\"version\""
}

type Capability struct {
	Name     string "json:\"name\""
	Required bool   "json:\"required\""
}

// InitializeParams is the first request sent after the bootstrap readiness record.
type InitializeParams struct {
	Client            ClientInfo   "json:\"client\""
	SupportedVersions []Version    "json:\"supported_versions\""
	Capabilities      []Capability "json:\"capabilities\""
}

type InitializeResult struct {
	Server          ClientInfo "json:\"server\""
	ProtocolVersion Version    "json:\"protocol_version\""
	Capabilities    []string   "json:\"capabilities\""
}

// DecodeInitializeParams strictly decodes the initialize request payload. Unknown
// nested fields are rejected so both protocol peers apply the same schema rules.
func DecodeInitializeParams(raw json.RawMessage) (InitializeParams, error) {
	if err := validateJSONObject("initialize params", raw, false); err != nil {
		return InitializeParams{}, err
	}
	var params InitializeParams
	if err := decodeStrict(raw, &params); err != nil {
		return InitializeParams{}, invalid("initialize params are invalid", err)
	}
	return params, nil
}

// Negotiate selects the highest mutually supported minor version and returns
// the intersection of capabilities. Unknown optional capabilities are ignored;
// an unknown required capability rejects initialization.
func Negotiate(params InitializeParams, server ClientInfo, supportedCapabilities []string) (InitializeResult, error) {
	if strings.TrimSpace(params.Client.Name) == "" || strings.TrimSpace(params.Client.Version) == "" {
		return InitializeResult{}, invalid("initialize requires client.name and client.version", nil)
	}
	if strings.TrimSpace(server.Name) == "" || strings.TrimSpace(server.Version) == "" {
		return InitializeResult{}, invalid("server identity requires name and version", nil)
	}
	if len(params.SupportedVersions) == 0 {
		return InitializeResult{}, unsupportedVersion("client did not advertise supported protocol versions", ErrUnsupportedMajor)
	}

	var selected Version
	found, sawSupportedMajor := false, false
	seenVersions := make(map[Version]struct{}, len(params.SupportedVersions))
	for _, candidate := range params.SupportedVersions {
		if candidate.Major <= 0 || candidate.Minor < 0 {
			return InitializeResult{}, invalid("client advertised an invalid protocol version", nil)
		}
		if _, exists := seenVersions[candidate]; exists {
			return InitializeResult{}, invalid("client advertised a duplicate protocol version", nil)
		}
		seenVersions[candidate] = struct{}{}
		if candidate.Major != CurrentMajor {
			continue
		}
		sawSupportedMajor = true
		if candidate.Minor > CurrentMinor {
			continue
		}
		if !found || candidate.Minor > selected.Minor {
			selected, found = candidate, true
		}
	}
	if !found {
		if sawSupportedMajor {
			return InitializeResult{}, unsupportedVersion("client has no compatible minor version", ErrUnsupportedMinor)
		}
		return InitializeResult{}, unsupportedVersion(
			fmt.Sprintf("client does not support protocol major %d", CurrentMajor),
			ErrUnsupportedMajor,
		)
	}

	supported := make(map[string]struct{}, len(supportedCapabilities))
	for _, name := range supportedCapabilities {
		if err := validateName("supported capability", name); err != nil {
			return InitializeResult{}, err
		}
		supported[name] = struct{}{}
	}
	negotiated := make([]string, 0, len(params.Capabilities))
	seenCapabilities := make(map[string]struct{}, len(params.Capabilities))
	for _, capability := range params.Capabilities {
		if err := validateName("capability", capability.Name); err != nil {
			return InitializeResult{}, err
		}
		if _, exists := seenCapabilities[capability.Name]; exists {
			return InitializeResult{}, invalid("client advertised a duplicate capability", nil)
		}
		seenCapabilities[capability.Name] = struct{}{}
		if _, ok := supported[capability.Name]; ok {
			negotiated = append(negotiated, capability.Name)
		} else if capability.Required {
			return InitializeResult{}, &ProtocolError{
				Code:    CodeUnsupportedCapability,
				Message: fmt.Sprintf("required capability %q is not supported", capability.Name),
			}
		}
	}

	return InitializeResult{
		Server:          server,
		ProtocolVersion: selected,
		Capabilities:    negotiated,
	}, nil
}

// ValidateMessage checks the type-specific envelope contract before encoding.
func ValidateMessage(message Message) error {
	switch msg := message.(type) {
	case Request:
		return validateRequest(msg)
	case *Request:
		if msg == nil {
			return invalid("request message is nil", nil)
		}
		return validateRequest(*msg)
	case Response:
		return validateResponse(msg)
	case *Response:
		if msg == nil {
			return invalid("response message is nil", nil)
		}
		return validateResponse(*msg)
	case ErrorMessage:
		return validateErrorMessage(msg)
	case *ErrorMessage:
		if msg == nil {
			return invalid("error message is nil", nil)
		}
		return validateErrorMessage(*msg)
	case Event:
		return validateEvent(msg)
	case *Event:
		if msg == nil {
			return invalid("event message is nil", nil)
		}
		return validateEvent(*msg)
	default:
		return invalid("unsupported protocol message implementation", nil)
	}
}

func validateBase(protocol string, version Version, messageType, expected MessageType) error {
	if protocol != Name {
		return &ProtocolError{
			Code:    CodeUnsupportedProtocol,
			Message: fmt.Sprintf("unsupported protocol %q", protocol),
			Cause:   ErrUnsupportedProtocol,
		}
	}
	if err := ValidateVersion(version); err != nil {
		return err
	}
	if messageType != expected {
		return invalid(fmt.Sprintf("message type must be %q", expected), nil)
	}
	return nil
}

func validateRequest(msg Request) error {
	if err := validateBase(msg.Protocol, msg.Version, msg.Type, MessageRequest); err != nil {
		return err
	}
	if err := validateID(msg.ID); err != nil {
		return err
	}
	if err := validateName("method", msg.Method); err != nil {
		return err
	}
	return validateJSONObject("params", msg.Params, false)
}

func validateResponse(msg Response) error {
	if err := validateBase(msg.Protocol, msg.Version, msg.Type, MessageResponse); err != nil {
		return err
	}
	if err := validateID(msg.ID); err != nil {
		return err
	}
	if len(bytes.TrimSpace(msg.Result)) == 0 || !json.Valid(msg.Result) {
		return invalid("response result must contain one valid JSON value", nil)
	}
	return nil
}

func validateErrorMessage(msg ErrorMessage) error {
	if err := validateBase(msg.Protocol, msg.Version, msg.Type, MessageError); err != nil {
		return err
	}
	if err := validateID(msg.ID); err != nil {
		return err
	}
	if strings.TrimSpace(msg.Error.Code) == "" || strings.TrimSpace(msg.Error.Message) == "" {
		return invalid("error.code and error.message are required", nil)
	}
	if len(msg.Error.Code) > MaxNameLength {
		return invalid("error.code exceeds maximum length", nil)
	}
	if len(msg.Error.Details) > 0 {
		return validateJSONObject("error.details", msg.Error.Details, false)
	}
	return nil
}

func validateEvent(msg Event) error {
	if err := validateBase(msg.Protocol, msg.Version, msg.Type, MessageEvent); err != nil {
		return err
	}
	if err := validateName("event name", msg.Name); err != nil {
		return err
	}
	if msg.Sequence == 0 {
		return invalid("event.sequence must be greater than zero", nil)
	}
	return validateJSONObject("event.payload", msg.Payload, false)
}

func validateID(id string) error {
	if strings.TrimSpace(id) == "" || len(id) > MaxIDLength {
		return invalid(fmt.Sprintf("message id must contain 1 to %d bytes", MaxIDLength), nil)
	}
	for _, r := range id {
		if r < 0x20 || r == 0x7f {
			return invalid("message id must not contain control characters", nil)
		}
	}
	return nil
}

func validateName(field, value string) error {
	if strings.TrimSpace(value) == "" || len(value) > MaxNameLength {
		return invalid(fmt.Sprintf("%s must contain 1 to %d bytes", field, MaxNameLength), nil)
	}
	for _, r := range value {
		if r < 0x21 || r == 0x7f {
			return invalid(fmt.Sprintf("%s must not contain whitespace or control characters", field), nil)
		}
	}
	return nil
}

func validateJSONObject(field string, raw json.RawMessage, optional bool) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		if optional {
			return nil
		}
		return invalid(field+" is required", nil)
	}
	if !json.Valid(trimmed) || trimmed[0] != '{' {
		return invalid(field+" must be a JSON object", nil)
	}
	return nil
}

// DecodeMessage decodes and validates exactly one JSON envelope. Unknown
// envelope fields are rejected to prevent silently ignored wire semantics.
func DecodeMessage(data []byte) (Message, error) {
	if len(data) > MaxFrameBytes {
		return nil, ErrFrameTooLarge
	}
	if !utf8.Valid(data) {
		return nil, invalid("message is not valid UTF-8", nil)
	}
	data = bytes.TrimSpace(data)
	if len(data) == 0 {
		return nil, ErrEmptyFrame
	}
	if !json.Valid(data) {
		return nil, invalid("message is not valid JSON", nil)
	}

	var header struct {
		Type MessageType "json:\"type\""
	}
	if err := json.Unmarshal(data, &header); err != nil {
		return nil, invalid("message envelope is invalid", err)
	}

	var message Message
	switch header.Type {
	case MessageRequest:
		var decoded Request
		if err := decodeStrict(data, &decoded); err != nil {
			return nil, invalid("request envelope is invalid", err)
		}
		message = decoded
	case MessageResponse:
		var decoded Response
		if err := decodeStrict(data, &decoded); err != nil {
			return nil, invalid("response envelope is invalid", err)
		}
		message = decoded
	case MessageError:
		var decoded ErrorMessage
		if err := decodeStrict(data, &decoded); err != nil {
			return nil, invalid("error envelope is invalid", err)
		}
		message = decoded
	case MessageEvent:
		var decoded Event
		if err := decodeStrict(data, &decoded); err != nil {
			return nil, invalid("event envelope is invalid", err)
		}
		message = decoded
	default:
		return nil, invalid(fmt.Sprintf("unknown message type %q", header.Type), nil)
	}
	if err := ValidateMessage(message); err != nil {
		return nil, err
	}
	return message, nil
}

func decodeStrict(data []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		if err == nil {
			return errors.New("multiple JSON values in one message")
		}
		return err
	}
	return nil
}

// MarshalMessage validates and encodes an envelope without appending LF.
func MarshalMessage(message Message) ([]byte, error) {
	if err := ValidateMessage(message); err != nil {
		return nil, err
	}
	data, err := json.Marshal(message)
	if err != nil {
		return nil, fmt.Errorf("marshal protocol message: %w", err)
	}
	if len(data) > MaxFrameBytes {
		return nil, ErrFrameTooLarge
	}
	return data, nil
}
