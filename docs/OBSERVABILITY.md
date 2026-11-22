# Observability

Coder uses OpenTelemetry and OTLP/HTTP for optional telemetry export. Pydantic Logfire is the recommended hosted backend, but the same build can send data to any OTLP-compatible collector or observability platform.

## Enable Logfire

In the project directory where you normally launch Coder, authenticate and link the directory to a Logfire project:

```sh
uvx logfire-cli auth
uvx logfire-cli init

# No Logfire-specific environment variables are required.
coder
```

`init` writes the project write token and Logfire API URL to `.logfire/logfire_credentials.json`. Coder discovers that file automatically in the current working directory and configures the OTLP/HTTP exporters for traces, metrics, and logs. This is the same project setup used by the Logfire SDK. See the [Logfire CLI setup documentation](https://pydantic.dev/docs/logfire/manage/configuration/).

The credentials directory can be selected explicitly when Coder is launched from somewhere else:

```sh
export LOGFIRE_CONFIG_DIR="/path/to/project"
coder
```

Or point directly to the directory containing `logfire_credentials.json`:

```sh
export LOGFIRE_CREDENTIALS_DIR="/path/to/project/.logfire"
coder
```

For a deployed environment, set `LOGFIRE_TOKEN` to a project write token instead of relying on a local CLI credentials file. `LOGFIRE_BASE_URL` is an explicit endpoint override and is required when using a custom or self-hosted Logfire host:

```sh
export LOGFIRE_TOKEN="YOUR_LOGFIRE_WRITE_TOKEN"
export LOGFIRE_BASE_URL="https://logfire.internal.example"
coder
```

The project-file URL is used automatically only when it matches an official Pydantic Logfire ingestion host. Coder will not send a project write token to an arbitrary endpoint taken from workspace data. The token remains in memory and is passed directly to the exporters; it is not added to Coder's process environment, so it is not inherited by approved shell commands. Keep `.logfire/` out of source control.

Explicit OpenTelemetry configuration takes precedence. The base endpoint and headers can also be configured directly:

```sh
export OTEL_EXPORTER_OTLP_ENDPOINT="https://logfire-us.pydantic.dev"
export OTEL_EXPORTER_OTLP_HEADERS="Authorization=YOUR_LOGFIRE_WRITE_TOKEN"
export OTEL_SERVICE_NAME="coder-tui"
coder
```

For signal-specific routing, Coder supports:

- `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT`
- `OTEL_EXPORTER_OTLP_METRICS_ENDPOINT`
- `OTEL_EXPORTER_OTLP_LOGS_ENDPOINT`

Signal-specific and global `OTEL_EXPORTER_OTLP_*_HEADERS` variables are respected. A discovered Logfire token is attached only to endpoints that match the configured Logfire base URL; it is never forwarded to an unrelated OTLP collector. `OTEL_SDK_DISABLED=true` disables telemetry even when endpoints or credentials are present.

If there is no explicit OTLP endpoint and no Logfire project credential or token/base-URL pair, observability remains a no-op and Coder does not contact a telemetry backend.

## What appears in Logfire

Agentic's optional OpenTelemetry adapter emits GenAI semantic-convention spans for the `invoke_agent` run, model requests, and tool executions. Logfire recognizes the `invoke_agent` span as an agent run. The adapter also records model duration, token usage when the provider reports it, streaming time-to-first-chunk, tool duration/calls, and structured exception records.

Coder adds application-specific visibility:

- Agent run duration and outcome.
- Session recovery duration, recovered state, and count of tools with an indeterminate outcome.
- Durable snapshot-read duration and outcome.
- Current process goroutines, heap allocation, heap reservation, GC cycles, and uptime.
- Number of active model requests and the age of the oldest in-flight request.

The active-request gauges are sampled every 15 seconds. They are specifically useful when a local model spends a long time generating before the model-request span completes. This is telemetry only; it does not create timed checkpoints, alter Agentic history, or touch the durable journal.

## Privacy defaults

Telemetry deliberately excludes high-risk content. By default Coder and the Agentic adapter do not export:

- User prompts, model responses, system instructions, or reasoning text.
- Tool arguments, tool results, tool definitions, or shell commands.
- File contents, workspace paths, or durable journal contents.
- API keys, bearer tokens, environment variables, or exception messages.

The Agentic adapter's optional message/tool content capture is not enabled. Its standard correlation metadata does include opaque Agentic session/run IDs so resumed work can be related across traces; these correspond to Coder's durable session identifiers and are therefore sent to the configured backend. The adapter may also report model/provider metadata, including the configured model endpoint host. Coder-owned spans use bounded categorical outcomes and timing data; they do not attach errors' raw messages. The process resource includes only the configured service name and application version, not host details or process command-line arguments.

## Delivery and shutdown

Trace, metric, and log exporters batch data asynchronously. Coder flushes all configured providers during graceful shutdown, with a bounded shutdown timeout. A forced process kill can still discard telemetry waiting in exporter queues. Telemetry is diagnostic only: the Agentic durable journal remains the sole source of truth for recovering interrupted work.
