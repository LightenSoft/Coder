# Coder Engine Sidecar Protocol

This document is the normative wire contract for the local `coder-engine`
process and its host (the Tauri application). Transport is process stdin/stdout
only. No TCP, HTTP, WebSocket, or arbitrary local-network listener is introduced.

## Identity and versioning

- Protocol identifier: `coder.engine`
- Initial protocol version: `1.0` (major `1`, minor `0`)
- Maximum encoded message size: 1 MiB, excluding terminating LF.
- Encoding: UTF-8 JSON, one object per line (NDJSON).

The protocol version is independent of the binary version in the startup record.
A major version changes when compatibility breaks. A minor version may add
optional fields or capabilities but must not change existing semantics. An
implementation rejects a different major version and a minor version newer
than it supports.

Unknown envelope fields are rejected. New optional semantics belong in
method/event payloads and must be gated by negotiated capabilities. Unknown
optional capabilities are ignored. An unknown required capability rejects
initialization with `unsupported_capability`; it is never silently treated as
supported.

## Process startup and stream ownership

1. The host starts `coder-engine` and reads one bootstrap readiness record
   from stdout. It is a bootstrap prelude, not a request/response envelope:
   `type` is `ready`, `protocol` is `coder.engine`, and `protocol_version`
   advertises the engine's protocol version. The existing `version` field is
   the binary version.
2. After readiness, the host sends `initialize` as its first request on stdin.
   Its `params` contain the client identity, supported versions, and requested
   capabilities.
3. The engine selects a compatible version and returns an initialize result,
   or a typed protocol error and does not proceed with application requests.
4. Only after successful initialization may the host send ordinary requests.
   Engine events may be interleaved with responses and are correlated by event
   sequence, not by a request ID.

Stdout is exclusively machine-readable bootstrap and protocol output. Logs,
diagnostics, stack traces, and human-readable errors belong on stderr. The host
must not write diagnostics to engine stdout. Concurrent writes to either stream
must be serialized by the stream owner.

The control plane currently accepts `initialize`, `health.get`, and
`shutdown`. Initialization negotiates the `health.get` and `shutdown`
capabilities. Health responses expose the transport-neutral engine health
snapshot. Shutdown acknowledges the request and begins bounded runtime
cleanup. Prompt/session/approval RPC dispatch is intentionally not part of
this lifecycle-control slice and will be added in the subsequent protocol
integration work.

## Common message envelope

Every post-bootstrap message has these common fields:

| Field | Type | Meaning |
| --- | --- | --- |
| `protocol` | string | Exactly `coder.engine` |
| `version` | object | `{ "major": 1, "minor": 0 }` |
| `type` | string | `request`, `response`, `error`, or `event` |

### Request (host → engine)

```json
{
  "protocol": "coder.engine",
  "version": {"major": 1, "minor": 0},
  "type": "request",
  "id": "req-001",
  "method": "initialize",
  "params": {
    "client": {"name": "coder-ide", "version": "dev"},
    "supported_versions": [{"major": 1, "minor": 0}],
    "capabilities": []
  }
}
```

`id` is a non-empty opaque string up to 128 characters. `method` is a
non-empty method name. `params` must be a JSON object. The host must not reuse
an outstanding request ID. Request ID generation and in-flight request
management are transport responsibilities.

### Successful response (engine → host)

```json
{
  "protocol": "coder.engine",
  "version": {"major": 1, "minor": 0},
  "type": "response",
  "id": "req-001",
  "result": {
    "server": {"name": "coder-engine", "version": "dev"},
    "protocol_version": {"major": 1, "minor": 0},
    "capabilities": []
  }
}
```

The response `id` exactly matches the request ID. `result` is one valid JSON
value and may be `null` for methods that return no value.

### Error response (engine → host)

```json
{
  "protocol": "coder.engine",
  "version": {"major": 1, "minor": 0},
  "type": "error",
  "id": "req-001",
  "error": {
    "code": "unsupported_capability",
    "message": "required capability is not supported",
    "retryable": false
  }
}
```

Error codes are stable machine-readable identifiers. Messages are safe for the
peer to display. Local causes, stack traces, credentials, and arbitrary
diagnostic context must not cross the boundary. Optional `details` is a JSON
object containing bounded, non-sensitive structured context.

### Event (engine → host)

```json
{
  "protocol": "coder.engine",
  "version": {"major": 1, "minor": 0},
  "type": "event",
  "name": "engine.state",
  "sequence": 1,
  "payload": {"state": "ready"}
}
```

Events have no request ID. `sequence` is a positive, monotonically increasing
process-level sequence. A host detects gaps and refreshes authoritative state
rather than assuming that the event stream is a durable source of truth.

## Initialization and capability negotiation

The host's first request must use method `initialize`. Its parameters contain:

- `client`: non-empty `name` and application `version`.
- `supported_versions`: non-empty list of protocol versions understood by
  the host.
- `capabilities`: list of `{ "name": "...", "required": true|false }`.

The engine chooses the highest client-advertised minor version that has the
same supported major and is no newer than the engine implementation. If no
compatible major or minor exists, initialization fails with
`unsupported_version`. Duplicate versions or capability names are invalid.

The initialize result returns engine identity, selected `protocol_version`,
and the intersection of requested and supported capabilities. If a required
capability is unsupported, initialization fails with `unsupported_capability`.
Unknown optional capabilities are omitted from the result. The host must treat
only returned capabilities as enabled.

The current lifecycle-control release advertises `health.get` and
`shutdown`. Later work adds operation submission, session snapshots, event
subscriptions, approvals and cancellation as negotiated capabilities/methods.

### Lifecycle control methods

- `health.get` takes an empty object and returns the engine's current service
  state, binary version, workspace, startup time and active operation count.
- `shutdown` takes an empty object, acknowledges with
  `{ "stopping": true }`, and starts bounded engine resource cleanup.
  Closing stdin without a partial frame is also treated as a graceful host
  disconnect and starts the same cleanup path.

The host must not restart a crashed process automatically and replay requests.
It should surface the exit state and require an explicit restart so operation
reconciliation can run before further work is submitted.

## NDJSON framing and failure behavior

- Each frame is one UTF-8 JSON object followed by exactly one LF byte.
- CRLF input is accepted as JSON whitespace before LF.
- A UTF-8 BOM, blank line, malformed JSON, invalid envelope, unknown message
  type, unknown envelope field, or unsupported version is rejected.
- A frame may contain at most 1 MiB before LF. The limit applies to encoded
  bytes, not decoded character count.
- A stream ending with a non-empty partial frame before LF is a truncated-frame
  error, not a complete message.
- An oversized frame is discarded through its next LF before the decoder
  reports the size error, allowing a subsequent read to resume at the next
  frame. If EOF occurs first, the oversized-frame error is still returned.
- Each frame is validated independently. A malformed frame is a protocol
  failure; the host should terminate the sidecar rather than guess request state.

The Go DTO package and Rust Tauri host adapter enforce envelope types,
required fields, version checks, payload shape, IDs, event sequences and frame
limits before sending or consuming messages. The Go protocol package has no
runtime, terminal UI or network dependencies.

## Conformance fixtures and fuzzing

The cross-language lifecycle contract is represented by newline-delimited
fixtures in:

- Go: `internal/protocol/testdata/contract.ndjson`
- Rust: `LightenSoft/Coder-IDE/desktop/src-tauri/protocol-testdata/contract.ndjson`

These files must remain byte-for-byte identical. Both protocol test suites
decode every fixture and assert the same request, response, error and event
envelope counts. Add a fixture to both copies whenever a wire-compatible
contract case is introduced.

The Go package includes native Go fuzz targets. Run them from the Go
repository root:

```sh
go test ./internal/protocol
go test -run='^ -fuzz=FuzzDecodeMessage -fuzztime=30s ./internal/protocol
go test -run='^ -fuzz=FuzzReadMessageFrames -fuzztime=30s ./internal/protocol
```

The Rust host includes deterministic malformed-input corpus tests in
`cargo test` and separate coverage-guided targets under
`Coder-IDE/desktop/src-tauri/fuzz`. With `cargo-fuzz` and Rust nightly
installed, run them from the Tauri crate directory:

```sh
cargo +nightly fuzz run protocol_decode -- -max_len=1048576 -timeout=5
cargo +nightly fuzz run protocol_framing -- -max_len=2097154 -timeout=5
```

Fuzz targets cap input length; the framing targets cap the number of frames
read per input. Do not remove those caps or use unbounded stream readers.
