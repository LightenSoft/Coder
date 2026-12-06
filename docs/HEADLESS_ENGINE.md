# Headless engine process

cmd/coder-engine is the non-interactive process host for the shared Coder
runtime. It is intended to be launched and supervised by the Tauri host as a
local sidecar.

## Build and run

    make build-engine
    ./bin/coder-engine --config ~/.coder/config.toml --workspace /path/to/project

The configuration must contain a selected model.provider, model.base_url, and
model.model. The executable does not perform local model discovery, prompt for
a selection, or write configuration changes. The --workspace flag overrides
workspace.root for this process; relative roots are resolved from the launch
directory.

## Startup handshake and streams

After configuration validation and successful construction of internal/runtime,
the process writes exactly one JSON line to stdout:

    {"type":"ready","version":"dev","workspace":"/path/to/project","session_id":"...","provider":"lm_studio","model":"..."}

Stdout is reserved for machine-readable process/protocol output. Runtime and
standard-library diagnostics are directed to stderr. Startup/configuration
errors are returned to the caller, printed to stderr by the executable, and
produce a non-zero exit code without writing a readiness line.

This is only the bootstrap readiness record. The versioned NDJSON request,
response, event, and error protocol is defined separately in P3-04; this
executable does not yet accept engine operations from stdin.

## Lifecycle

The process remains alive after writing its readiness record. SIGINT or SIGTERM
cancels the runtime context, which cancels active work. The shared runtime then
drains usage persistence and shuts down telemetry using its bounded cleanup
windows. The process does not import or initialize Bubble Tea.

The existing cmd/coder CLI remains unchanged and continues to own interactive
model discovery and terminal presentation.
