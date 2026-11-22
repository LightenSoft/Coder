# Architecture

Coder follows a small composition-root architecture. Packages depend inward on stable interfaces or domain types; the terminal UI does not implement provider or filesystem behaviour.

```text
cmd/coder
  └── internal/app             composition root, startup, discovery, config
       ├── internal/config      TOML schema, defaults, validation
       ├── internal/model       OpenAI-compatible model discovery/provider adapter
       ├── internal/agent       Agentic runtime, prompts, history processors
       ├── internal/tui         Bubble Tea state machine and interaction
       ├── internal/approval    approval request/reply broker
       ├── internal/activity    presentation-only tool lifecycle events
       ├── internal/observability optional OpenTelemetry providers and metrics
       ├── internal/session     JSONL session persistence
       ├── internal/instructions layered AGENTS.md discovery
       ├── internal/tools       tool schemas, registration, orchestration
       ├── internal/websearch   provider-neutral web search/fetch interface and Tavily adapter
       ├── internal/workspace   workspace root and path boundary checks
       └── internal/ssh         OpenSSH client wrapper
```

## Dependency direction

- `cmd/coder` parses flags and calls `app.Run`.
- `app` wires configuration, discovery, workspace, persistence, approval, agent, and TUI.
- `agent` depends on `model`, `tools`, `instructions`, `approval`, and `workspace`.
- `tools` depends on workspace/config/approval/SSH/web-search abstractions. It does not import the TUI.
- `websearch` owns the provider contract and external search/extraction clients; it does not know about Agentic or the TUI.
- `tui` depends on the `ChatEngine` interface and approval/activity/session packages. It does not construct model clients.
- `activity` receives Agentic instrumentation callbacks and publishes presentation events; it does not write to model history or session transcripts.
- `observability` owns the optional OpenTelemetry SDK/exporter lifecycle. Agentic's separate OTel adapter emits GenAI spans and usage metrics; Coder adds process, run, recovery, and snapshot telemetry without exporting workspace content.
- `model` does not know about sessions, tools, or UI state.

This keeps provider switches and TUI changes from leaking into the tool implementation.

## Model provider adapter

Agentic's OpenAI-compatible provider is used for:

- LM Studio: `http://localhost:1234/v1`
- Ollama: `http://localhost:11434/v1`
- Custom OpenAI-compatible endpoints: configured via TOML or `--base-url`

Model discovery calls `GET /models`; conversations use the provider's chat completions API and tool calling. The `model` package owns endpoint validation, discovery, API key selection, and provider construction.

The model server receives the prompts, project context, and tool results that Coder sends to it. For a truly local workflow, point Coder at a local model server.

## Agent runtime, durable execution, and history

`internal/agent` owns the system prompt, identity, max iteration limit, and Coder tool registry. Each Coder session is also an Agentic durable-harness session using the same session ID. The harness owns the authoritative protocol transcript, run lifecycle, tool-call frontier, context projection, and recovery. Coder keeps its existing tool handlers, approval broker, instrumentation, and Activity presentation; the harness is not configured with its own workspace or shell capabilities.

The harness journal is event-driven, not timer-driven. Accepted prompts and authoritative Agentic events are appended synchronously before they are published. In particular, committed assistant messages, tool starts, and tool results form durable recovery boundaries. Text and thinking previews are transient presentation data and are not checkpointed. A long model-only inference therefore does not produce periodic checkpoints or attempt to serialize the model's private reasoning. After a restart, the driver continues from the latest durable protocol state.

Context compaction is a projection over the durable transcript. A bounded LLM summary is persisted as a compaction recipe, while the canonical conversation remains in the harness journal. This avoids treating a shortened model prompt as the source of truth for recovery.

The TUI still consumes an Agentic-compatible stream interface. `internal/agent` adapts typed harness observations to that interface, while Coder's session store mirrors successful protocol history for compatibility with older sessions and keeps the separate visible user/assistant transcript.

## Tool, approval, and Activity lifecycle

1. Agentic emits a tool-call preview while streaming the assistant response.
2. An approval-gated tool sends an `approval.Request` through the approval broker.
3. Bubble Tea displays the tool name and structured arguments in the approval prompt and Activity panel.
4. The user approves or rejects that specific request.
5. When Agentic admits the tool handler, its `WithInstrumentation` callback publishes a started event to the Activity broker.
6. The instrumentation span publishes the completed, failed, or suspended result when the handler returns.
7. Tool output or error is returned to Agentic and remains in the Agentic protocol history where required by the model.

Activity events are presentation telemetry. They flow through `internal/activity` into the TUI's separate Activity state and are never appended to the user/assistant transcript or Agentic message history. The Activity panel is independently expandable and scrollable; failed tools automatically reveal their details. Tool arguments and results are bounded and common credential fields are redacted before display.

Approval is per invocation. There is no “approve for session” or “allow list” in this initial version.

Read-only workspace tools do not request approval. File mutations, Bash, and SSH always do.

## Web research provider

When `[web].enabled` is true, the tool registry loads the configured API key from the named environment variable and registers the read-only `web_search` and `web_fetch` tools. The current Tavily adapter uses the provider's Search and Extract endpoints through the provider-neutral `websearch.Provider` interface. The API key is kept in memory and sent as a Bearer token; it is not written to configuration or session history.

Search queries, extracted URLs, and fetched content are sent to Tavily. Fetch accepts public HTTPS URLs and rejects common local/private forms before forwarding them. Since the remote provider performs extraction, local URL checks are defense-in-depth rather than a guarantee about the provider's DNS resolution. Tool lifecycle events flow through the existing Activity instrumentation; search/fetch results remain ordinary Agentic tool results and are not converted into chat transcript records.

See [Web research setup and security](WEB_RESEARCH.md) for configuration, limits, and privacy considerations.

## Filesystem boundary

`workspace.Workspace.Resolve` canonicalizes paths and rejects traversal and symlink resolution outside the workspace. File writes use temporary files and atomic renames. The patch tool validates patch paths and calls `git apply --check` before applying.

This boundary only applies to Coder's built-in filesystem tools. Approved Bash commands run as the current user and are not sandboxed by Coder. That limitation is explicitly disclosed in the CLI documentation and tool descriptions.

## Session format and restoration

Coder's session store remains an append-only JSONL file. User and assistant display messages are persisted as ordered `user` and `assistant` transcript records; the metadata record declares the transcript version. A successful turn also mirrors Agentic protocol history into a `history` record for compatibility and migration. Tool-use/result messages remain model protocol data and are never rendered as chat messages.

The Agentic harness uses a separate private directory below the workspace-scoped session directory: `agentic/journals` for durable execution journals and `agentic/artifacts` for harness artifacts. The two formats are deliberately isolated. Startup reuses the newest session still marked active; normal shutdown leaves it active, while `/new` retires it. `/continue` restores the current session transcript, opens the same Agentic journal, reconciles the durable execution frontier, and submits a continuation instruction. `/resume <id>` restores another saved session without automatically starting a new turn. If no harness journal exists (a session created before this integration), the last valid saved Agentic history is imported once as the initial harness history. If a request was saved in the visible transcript but had not yet reached the Agentic journal, `/continue` includes that missing request as quoted context.

If recovery finds a tool handler that started but has no durably committed result, its side effect is indeterminate. Coder does not execute that call again. It records an explicit unknown-outcome tool result and lets the model continue with that uncertainty in context; the TUI warns the user which tools need their effects inspected. This is conservative because a command may have changed files or an external system before the process stopped. A tool call that was planned but never started can be closed as interrupted without being re-executed.

Activity events are presentation telemetry and remain separate from chat transcript records. Text/thinking previews and the Activity panel are not recovery state. The session store partitions sessions by a short SHA-256 digest of the canonical workspace path.

The integration uses Agentic's experimental `harness` module at v0.8.0. Keep the harness dependency isolated behind `internal/agent`; upgrading it should include a review of its journal/recovery contracts and the Coder adapter.

## Observability boundary

OpenTelemetry is configured at the application composition root. The `internal/observability` package uses standard OTLP/HTTP exporters and Agentic's optional OpenTelemetry adapter, so Logfire is a backend choice rather than an application dependency. A local `.logfire/logfire_credentials.json` created by `uvx logfire-cli init` is discovered automatically; explicit OTLP configuration takes precedence, and custom/self-hosted Logfire endpoints require `LOGFIRE_BASE_URL`. Agentic content capture remains disabled, and Coder-owned spans contain only low-cardinality outcomes, model/provider identity, recovery state, and timing metadata. In-flight model gauges are periodically sampled for visibility during long generations; they never write to, or advance, the durable execution journal.

## Maintainability rules

- Keep provider construction out of agent and UI packages.
- Keep terminal state and rendering out of tool handlers.
- Keep path/security checks in `workspace`, not duplicated across each file tool.
- Keep tool schemas separate from operation implementations.
- Use a single configuration schema with validated defaults.
- Reuse shared helpers for bounded command output, atomic file writes, and session serialization.
- Avoid adding abstractions until a second real implementation needs them.
