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
- `model` does not know about sessions, tools, or UI state.

This keeps provider switches and TUI changes from leaking into the tool implementation.

## Model provider adapter

Agentic's OpenAI-compatible provider is used for:

- LM Studio: `http://localhost:1234/v1`
- Ollama: `http://localhost:11434/v1`
- Custom OpenAI-compatible endpoints: configured via TOML or `--base-url`

Model discovery calls `GET /models`; conversations use the provider's chat completions API and tool calling. The `model` package owns endpoint validation, discovery, API key selection, and provider construction.

The model server receives the prompts, project context, and tool results that Coder sends to it. For a truly local workflow, point Coder at a local model server.

## Agent runtime and history

`internal/agent` owns the system prompt, identity, max iteration limit, tools, and Agentic history processors. It returns Agentic's stream result to the TUI. The UI consumes stream events and saves the final message snapshot to the session store after the event channel closes.

History processing combines summarization with a sliding-window token budget. The JSONL session store retains the most recent full Agentic history snapshot, so compaction of model context does not remove the saved transcript.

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

Each session is an append-only JSONL file. User and assistant display messages are persisted as ordered `user` and `assistant` transcript records. The session metadata record declares the transcript version so older sessions can fall back to the visible user/assistant text available in their saved Agentic history. Agentic protocol history is stored separately as a `history` record and is restored independently for the next model turn. This preserves tool-use/result messages needed by Agentic without rendering them as chat messages.

Activity events are intentionally ephemeral presentation state: they are not persisted as chat records and are not injected into Agentic history. Resuming a session restores the visible transcript and model protocol history independently. The store partitions sessions by a short SHA-256 digest of the canonical workspace path.

## Maintainability rules

- Keep provider construction out of agent and UI packages.
- Keep terminal state and rendering out of tool handlers.
- Keep path/security checks in `workspace`, not duplicated across each file tool.
- Keep tool schemas separate from operation implementations.
- Use a single configuration schema with validated defaults.
- Reuse shared helpers for bounded command output, atomic file writes, and session serialization.
- Avoid adding abstractions until a second real implementation needs them.
