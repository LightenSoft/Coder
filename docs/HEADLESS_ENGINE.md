# Headless engine process

`cmd/coder-engine` is the non-interactive process host for the shared Coder
runtime. It is intended to be launched and supervised by the Tauri host as a
local sidecar.

## Build and run

    make build-engine
    ./bin/coder-engine --config ~/.coder/config.toml --workspace /path/to/project

The Tauri host embeds `coder-engine` as an external binary. From the Go
repository, build all three initial desktop targets into the adjacent
Coder-IDE checkout with:

    make build-engine-sidecar-matrix

Or build one target explicitly:

    make build-engine-sidecar GOOS=darwin GOARCH=arm64 SIDECAR_TARGET_TRIPLE=aarch64-apple-darwin

Override `SIDECAR_DIR` when the desktop checkout is not at
`../Coder-IDE/desktop/src-tauri/binaries`. The matrix uses
`CGO_ENABLED=0` and Go's native cross-compilers; it does not replace native
launch/smoke validation on each OS.

The configuration must contain a selected `model.provider`, `model.base_url`,
and `model.model`. The executable does not perform local model discovery,
prompt for a selection, or write configuration changes. The `--workspace` flag
overrides `workspace.root` for this process; relative roots are resolved from
the launch directory.

## Startup prelude and streams

After configuration validation and successful construction of `internal/runtime`,
the process writes exactly one bootstrap JSON line to stdout:

    {"type":"ready","version":"dev","protocol":"coder.engine","protocol_version":{"major":1,"minor":0},"workspace":"/path/to/project","session_id":"...","provider":"lm_studio","model":"..."}

The `version` field is the binary version. `protocol` and `protocol_version`
advertise the wire protocol the host must use. The first host message after
reading readiness is the version/capability `initialize` request. See
[ENGINE_PROTOCOL.md](ENGINE_PROTOCOL.md) for the normative message and
framing specification.

Stdout is reserved for machine-readable bootstrap and protocol messages.
Runtime and standard-library diagnostics go to stderr. Startup/configuration
errors are returned to the caller, printed to stderr by the executable, and
produce a non-zero exit code without writing a readiness line.

At this phase the process still waits for cancellation after readiness; it
does not yet consume requests from stdin or dispatch engine operations. That
transport integration is implemented in subsequent Phase 3 work.

## Lifecycle

SIGINT or SIGTERM cancels the runtime context, which cancels active work. The
shared runtime drains usage persistence and shuts down telemetry using its
bounded cleanup windows. The process does not import or initialize Bubble Tea.

The existing `cmd/coder` CLI remains unchanged and continues to own
interactive model discovery and terminal presentation.
