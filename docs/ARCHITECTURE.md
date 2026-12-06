# Architecture

Coder follows a small composition-root architecture. Packages depend inward on stable interfaces or domain types; the terminal UI does not implement provider or filesystem behaviour.

```text
cmd/coder
  └── internal/app             CLI startup, model discovery/selection, TUI adapter
       ├── internal/config      TOML schema, defaults, validation
       ├── internal/model       OpenAI-compatible model discovery/provider adapter
       ├── internal/tui         Bubble Tea state machine and interaction
       └── internal/runtime    reusable service composition and lifecycle
            ├── internal/agent       Agentic runtime, prompts, history processors
            ├── internal/approval    approval request/reply broker
            ├── internal/activity    presentation-only tool lifecycle events
            ├── internal/observability optional OpenTelemetry providers and metrics
            ├── internal/session     Session transcript, durable plans, and storage
            ├── internal/workspace   workspace root and path boundary checks
            ├── internal/tools       tool schemas, registration, orchestration
            ├── internal/instructions layered AGENTS.md discovery
            ├── internal/websearch   provider-neutral web search/fetch interface and Tavily adapter
            └── internal/ssh         OpenSSH client wrapper

cmd/coder-engine
  └── internal/headless        non-interactive process host
       ├── internal/config      TOML loading and validation
       ├── internal/workspace   canonical workspace boundary
       └── internal/runtime    same shared composition shown above
```

## Application runtime boundary

`internal/app` is the interactive CLI adapter: it resolves user-facing model
selection, persists the selected configuration, and adapts the shared runtime
to Bubble Tea. `internal/runtime` receives an already-resolved configuration
and canonical workspace root, then owns the reusable application services:
workspace boundary, session store and active session, agent engine, approval
and Activity brokers, plan-event subscription, observability provider, and
usage/cost persistence.

The runtime never reads from stdin, selects a model interactively, or imports
Bubble Tea. Hosts may request a new agent instance against the same runtime
services when switching models. The runtime closes subscriptions, cancels
active work, drains usage persistence, and shuts down telemetry in one place.
This is the boundary used by the local sidecar. internal/headless constructs
the same runtime for cmd/coder-engine without importing or initializing Bubble
Tea. The TUI remains one host, not part of the engine runtime.

## Dependency direction

- `cmd/coder` parses flags and calls `app.Run`.
- `cmd/coder-engine` parses sidecar flags and calls `headless.Run`; it handles process signals and has no dependency on `tui`.
- `headless` loads an already-selected model configuration, validates the workspace, composes `runtime`, and writes a single startup-ready record to stdout. The versioned NDJSON protocol is added in P3-04.
- `app` owns CLI-specific configuration loading, local model discovery/selection, and Bubble Tea presentation.
- `runtime` composes the reusable workspace, session store, agent, approval/activity brokers, plan-event subscription, telemetry, and usage/cost services. It owns their shutdown lifecycle and has no terminal UI dependency.
- A headless host can construct the same runtime from resolved configuration without invoking terminal prompts or importing Bubble Tea.
- `agent` depends on `model`, `tools`, `instructions`, `approval`, and `workspace`.
- `tools` depends on workspace/config/approval/SSH/web-search abstractions. It does not import the TUI.
- `websearch` owns the provider contract and external search/extraction clients; it does not know about Agentic or the TUI.
- `tui` depends on the `ChatEngine` interface and approval/activity/session packages. It does not construct model clients.
- `activity` receives Agentic instrumentation callbacks and publishes presentation events; it does not write to model history or session transcripts.
- `observability` owns the optional OpenTelemetry SDK/exporter lifecycle. Agentic's separate OTel adapter emits GenAI spans and usage metrics; Coder adds process, run, recovery, and snapshot telemetry without exporting workspace content.
- `model` does not know about sessions, tools, or UI state. The `agent` layer wraps the provider model with plan-context middleware so the provider sees current durable plan state on every request.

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

### Explicit agent completion

A normal assistant text response is not a terminal signal. `internal/agent/plan_model.go` adds the virtual `coder_finish` tool to each model request. The model must call it by itself with a non-empty `final_message` after the work is complete or when intentionally handing control back to the user. The model adapter consumes that internal tool call and presents its payload to Agentic as the final assistant text; the tool is never executed as a workspace operation or persisted as a user-facing tool call. `WithOutputValidatorFunc` rejects text-only responses until the run-scoped completion state records an accepted `coder_finish` call, allowing Agentic's existing validation retry loop to ask the model to continue. Ordinary tool calls still execute and continue normally. Planning approval gates remain separate: the model request waits for the persisted user decision rather than treating a pending approval as completion.

### Durable implementation plans

Implementation plans are application state, not chat history. `internal/session` persists one current versioned plan per session in an atomic `<session-id>.plan.json` sidecar, separate from the JSONL display transcript and Agentic's execution journal. Updates are serialized under the session store lock, validated, revisioned, fsynced to a temporary file, and atomically renamed. Completed or cancelled plans are archived before a new plan is created.

The plan model contains a title and objective, task IDs, descriptions, acceptance criteria, dependency edges, task states, notes, verification evidence, affected files, and architectural decisions. Validation rejects duplicate/unknown task IDs, dependency cycles, illegal states, and completed tasks without verification. Task lifecycle tools enforce dependency completion and a single in-progress task. A plan is marked completed only after all tasks are verified and complete. The plan tools are application-state operations and do not modify workspace files, so they do not use the shell/file approval broker; workspace mutations retain the existing per-operation approval boundary.

`internal/agent/plan_model.go` wraps both non-streaming and streaming model calls. For each request it reads the plan for the active session from the execution context and inserts a bounded synopsis as a system message without mutating Agentic's canonical conversation history. This provider-boundary refresh means context compaction may discard old conversation messages without losing the latest plan state on subsequent model calls. The complete plan is available to the model through `plan_get`.

The execution journal remains authoritative for what operations actually ran. After `/continue`, Coder recovers the journal and the plan independently; an in-progress task remains in progress until the agent inspects the workspace and reconciles its effects. The plan manager never infers completion from narration or a partial transcript. `/plan` exposes status, pause/resume/cancel, task details, and Markdown export in the TUI. Cancellation is explicit and terminal; a subsequent plan creation archives the previous plan.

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

OpenTelemetry is configured and its process lifecycle is owned by `internal/runtime`. The `internal/observability` package uses standard OTLP/HTTP exporters and Agentic's optional OpenTelemetry adapter, so Logfire is a backend choice rather than an application dependency. A local `.logfire/logfire_credentials.json` created by `uvx logfire-cli init` is discovered automatically; explicit OTLP configuration takes precedence, and custom/self-hosted Logfire endpoints require `LOGFIRE_BASE_URL`. Agentic content capture remains disabled, and Coder-owned spans contain only low-cardinality outcomes, model/provider identity, recovery state, and timing metadata. In-flight model gauges are periodically sampled for visibility during long generations; they never write to, or advance, the durable execution journal.

## Maintainability rules

- Keep provider construction out of agent and UI packages.
- Keep terminal state and rendering out of tool handlers.
- Keep path/security checks in `workspace`, not duplicated across each file tool.
- Keep tool schemas separate from operation implementations.
- Use a single configuration schema with validated defaults.
- Reuse shared helpers for bounded command output, atomic file writes, and session serialization.
- Avoid adding abstractions until a second real implementation needs them.
