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
       ├── internal/session     JSONL session persistence
       ├── internal/instructions layered AGENTS.md discovery
       ├── internal/tools       tool schemas, registration, orchestration
       ├── internal/workspace   workspace root and path boundary checks
       └── internal/ssh         OpenSSH client wrapper
```

## Dependency direction

- `cmd/coder` parses flags and calls `app.Run`.
- `app` wires configuration, discovery, workspace, persistence, approval, agent, and TUI.
- `agent` depends on `model`, `tools`, `instructions`, `approval`, and `workspace`.
- `tools` depends on workspace/config/approval/SSH abstractions. It does not import the TUI.
- `tui` depends on the `ChatEngine` interface and approval/session packages. It does not construct model clients.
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

## Tool and approval lifecycle

1. Agentic emits a tool request.
2. An approval-gated tool sends an `approval.Request` through the broker.
3. Bubble Tea displays the tool name and structured arguments.
4. The user approves or rejects that specific request.
5. The tool handler executes only after approval.
6. Tool output or error is returned to Agentic.

Approval is per invocation. There is no “approve for session” or “allow list” in this initial version.

Read-only workspace tools do not request approval. File mutations, Bash, and SSH always do.

## Filesystem boundary

`workspace.Workspace.Resolve` canonicalizes paths and rejects traversal and symlink resolution outside the workspace. File writes use temporary files and atomic renames. The patch tool validates patch paths and calls `git apply --check` before applying.

This boundary only applies to Coder's built-in filesystem tools. Approved Bash commands run as the current user and are not sandboxed by Coder. That limitation is explicitly disclosed in the CLI documentation and tool descriptions.

## Session format

Each session is an append-only JSONL file. Individual records contain a type, session ID, timestamp, workspace, and optional prompt/model/history payload. The history record embeds Agentic's serialized message history. The store partitions sessions by a short SHA-256 digest of the canonical workspace path.

## Maintainability rules

- Keep provider construction out of agent and UI packages.
- Keep terminal state and rendering out of tool handlers.
- Keep path/security checks in `workspace`, not duplicated across each file tool.
- Keep tool schemas separate from operation implementations.
- Use a single configuration schema with validated defaults.
- Reuse shared helpers for bounded command output, atomic file writes, and session serialization.
- Avoid adding abstractions until a second real implementation needs them.
