# Coder

**Coder** is a local-first, conversational AI software-engineering CLI written in Go. It connects to local model servers (especially LM Studio), understands a project, runs approved shell commands, edits files, and can execute approved commands on SSH hosts configured in OpenSSH.

> **Project status:** initial implementation. The architecture is intentionally split into small packages so the model provider, agent runtime, tools, session store, and terminal UI can evolve independently. Agentic is a pre-1.0 dependency; see [Architecture](docs/ARCHITECTURE.md).

## Features

- **Go + Agentic:** typed tool registration, streamed agent events, structured model/tool orchestration, and history processors.
- **LM Studio first:** discovers models from `http://localhost:1234/v1/models` and sends chat/tool requests to its OpenAI-compatible API.
- **OpenAI Responses API:** first-class native Responses support for current OpenAI reasoning models, streaming, and function/tool calling.
- **Ollama and compatible endpoints:** Ollama's OpenAI-compatible endpoint and configurable OpenAI-compatible servers remain supported through the Chat Completions adapter.
- **Conversational terminal:** Bubble Tea v2 with a multiline input, streamed responses, Glamour-rendered Markdown replies, visible tool activity, and approval prompts.
- **Shell-first workflow:** Bash is the primary project exploration and engineering interface. Configurable `strict`, `balanced`, and `trusted` approval profiles control which commands require confirmation; clearly dangerous commands are always blocked.
- **File tools:** `list_files`, `search_files`, `read_file`, `write_file`, `edit_file`, `apply_patch`, and `move_file`.
- **Web research (optional):** provider-backed `web_search` and `web_fetch` tools using Tavily, independent of the selected LLM provider. Results appear in the Activity panel and include source URLs.
- **SSH:** invokes the system `ssh` binary and reuses `~/.ssh/config`, SSH keys, and your SSH agent.
- **Risk-based approvals:** known low-risk read-only Bash commands can be auto-approved locally; medium-risk commands require individual approval; clearly destructive or privilege-escalating commands are blocked. SSH always requires approval. Built-in file mutations have a separate workspace permission.
- **Workspace-aware filesystem tools:** built-in file operations reject paths outside the selected workspace and reject symlinks that resolve outside it.
- **Crash-recoverable sessions:** workspace-scoped JSONL transcripts plus Agentic's durable execution journal; launches retain the current session, `/continue` restores its latest checkpoint, and `/new` deliberately starts fresh.
- **Durable implementation plans:** structured per-session plans survive conversation compaction and restarts. The active plan synopsis is refreshed into every model request, while dedicated tools manage tasks, dependencies, decisions, blockers, and verification evidence.
- **Layered project instructions:** global, root, nested `AGENTS.md`, and `AGENTS.override.md` instructions.
- **Hybrid context management:** Agentic summarization and sliding-window processors reduce prompt history while the full history remains in the session log.
- **Provider resilience:** up to two bounded retries (three attempts total) with backoff for transient and empty model responses; streaming retries stop once text or a tool call has been emitted, preventing replayed tool execution.
- **Cost Explorer:** records provider request usage (including retries), estimates USD cost from a versioned local pricing registry, and reports spend by model, session, and plan task.
- **Engineering workflow:** inspect, establish a baseline, plan, implement, build/test, review the diff, and report only verified results.

## Requirements

- Go **1.27.4** is the pinned toolchain in `go.mod` and CI. Agentic requires Go 1.25.5 or later.
- macOS or Linux (AMD64 or ARM64).
- Bash at `/bin/bash`.
- Git for `git_status`, `git_diff`, and `apply_patch`.
- OpenSSH client for remote execution (`ssh`).
- A local model server with a model that supports tool/function calling. LM Studio is the primary target.

## LM Studio setup

1. Install and open LM Studio.
2. Download and load a chat/instruct model that supports tool calling.
3. Start the **Local Server** in LM Studio.
4. Keep the default API base URL: `http://localhost:1234/v1`.
5. Confirm the model is listed at `http://localhost:1234/v1/models` (or let Coder discover it).

Coder does not download models. The model must already be loaded in LM Studio. Tool/function-calling quality depends on the selected model and its chat template; Coder currently relies on you to select a model and chat template with tool/function-calling support. Model-list metadata alone does not reliably prove that capability.

### Other providers

- **OpenAI:** set `provider = "openai"`, choose an available model ID, and provide `OPENAI_API_KEY`. Coder sends requests to `https://api.openai.com/v1/responses` through the native Responses adapter.
- **Ollama:** `http://localhost:11434/v1` (OpenAI-compatible endpoint must be enabled by the installed Ollama version).
- **Other OpenAI-compatible server:** set `provider = "openai_compatible"` and its API base URL in TOML. These endpoints continue to use Chat Completions.

OpenAI's Responses API is the preferred integration for current reasoning and agentic models. Local and compatible providers retain the existing Chat Completions path, so this change does not alter their wire protocol.

To use OpenAI, export the key in the environment before launching Coder:

```bash
export OPENAI_API_KEY="your-api-key"
coder --provider openai --model gpt-6.2-sol
```

Or configure it in `~/.coder/config.toml` (the config file is written with owner-only permissions):

```toml
[model]
provider = "openai"
base_url = "https://api.openai.com/v1"
model = "gpt-6.2-sol"
api_key_env = "OPENAI_API_KEY"
api_key = "" # Prefer the environment variable over storing a secret here.

[model.caching]
mode = "auto"       # auto, enabled, disabled
retention = "short" # short or long (provider support varies)
```

`agent.max_tool_calls` is the total tool-call budget for one agent turn. Coder reserves the final call for `coder_finish`, so a limit of 30 permits at most 29 regular tool-handler executions. Failed handler executions and retries count toward the budget; a resumed deferred handler does not count twice. At the boundary, Coder removes regular tools from the next model request and requires a structured handoff summary. `/continue` starts a new turn with a fresh budget while retaining the durable plan and conversation journal. `agent.max_iterations` remains an independent execution-iteration ceiling; keep it at least as high as `agent.max_tool_calls` so it does not stop the run before the reserved handoff.

`api_key_env` names the process environment variable Coder reads. Coder does not parse `.env` files itself; export the variable in your shell or load your `.env` into the process environment before starting Coder. OpenAI API billing is separate from a ChatGPT subscription.

## Build and run

```bash
git clone <your-repository-url>
cd coder

# Build and run the CLI
go mod download
go build -o bin/coder ./cmd/coder
./bin/coder
```

Run Coder **from the project directory you want it to work in**. On first launch, it probes the default LM Studio and Ollama endpoints, lists discovered models, and asks you to select one. The selected model is saved in `~/.coder/config.toml`.

You can also run it without installing a binary:

```bash
go run ./cmd/coder
```

### CLI options

```text
coder --help
coder --version
coder --config /path/to/config.toml
coder --provider lm_studio --model <model-id>
coder --provider ollama --model <model-id>
coder --provider openai --model <openai-model-id>
coder --provider openai --model <openai-model-id> --api-key-env OPENAI_API_KEY
coder --provider openai_compatible --base-url http://127.0.0.1:8000/v1 --model <model-id>
coder --select-model
```

The default configuration path is `~/.coder/config.toml`. An example is in [`configs/coder.example.toml`](configs/coder.example.toml).
Startup flags override and persist the corresponding `[model]` settings in the configuration file, matching the existing provider/model selection behavior. `--api-key-env` names the environment variable that contains the credential; pass the variable name, never the secret value itself. Supported model flags are `--provider`, `--model`, `--base-url`, and `--api-key-env`.

## Headless sidecar

The separate `coder-engine` executable starts the shared application runtime
without a terminal UI or interactive model discovery. Configure
`model.provider`, `model.base_url`, and `model.model` first:

    make build-engine
    ./bin/coder-engine --config ~/.coder/config.toml --workspace /path/to/project

It writes one JSON readiness line to stdout, sends diagnostics to stderr, and
waits for SIGINT/SIGTERM. The executable currently provides process startup and
lifecycle only; the versioned NDJSON engine protocol is introduced in P3-04.
See docs/HEADLESS_ENGINE.md.

## Configuration

```toml
[agent]
name = "coder"
max_iterations = 30
max_tool_calls = 30 # Total tool calls per turn; reserves the final call for coder_finish.
planning = "automatic"

[model]
provider = "lm_studio"
base_url = "http://localhost:1234/v1"
model = "your-loaded-model-id"
api_key = "lm-studio"
context_window_tokens = 1050000 # GPT-6 Luna default; model's total capacity, including output.
max_output_tokens = 128000      # Reserved generation budget; sent with every model request.

[model.caching]
mode = "auto"       # auto, enabled, disabled
retention = "short" # short or long (provider support varies)

[workspace]
root = "."
approval_policy = "balanced" # strict, balanced, or trusted
auto_approve_file_mutations = false # true skips per-operation approval for built-in file mutations only
auto_approve_safe_commands = true # legacy balanced-mode toggle; prefer approval_policy
auto_approve_command_allowlist = [] # exact additional commands trusted by this workspace
auto_detect_command_profiles = true # detect supported profiles from project files
auto_approve_command_profiles = [] # manual profiles used when auto detection is false

[ssh]
enabled = true
binary = "ssh"

[sessions]
directory = "~/.coder/sessions"

[limits]
max_output_bytes = 65536
max_concurrent_tools = 1
history_token_budget = 922000 # Coder's independent working-history cap; cannot exceed model input budget.
history_compaction_trigger_percent = 85
history_compaction_target_percent = 70
summary_after_messages = 30

[tui]
verbose = true
compact_tool_activity = true
notifications = true
theme = "auto" # auto, dark, or light

[web]
enabled = false
provider = "tavily"
api_key_env = "TAVILY_API_KEY"
search_depth = "basic" # basic, fast, advanced, ultra-fast
max_results = 5 # 1-10
request_timeout_seconds = 30 # 1-120
max_content_bytes = 32768 # 1 KiB-256 KiB
```

`model.context_window_tokens` is Coder's declared value for the model's
advertised total context capacity. It does not change the model server's own
context setting; configure that separately when using a local model runtime.
`model.max_output_tokens` reserves the maximum generation budget; Coder sends
this limit on both streaming and non-streaming requests. The remaining input
capacity is `context_window_tokens - max_output_tokens`.

`limits.history_token_budget` is a separate, application-level cap for the
conversation context that Coder manages. It must fit inside the model's
available input capacity, but it can be set lower to compact earlier. Compaction
starts at `history_compaction_trigger_percent` and aims to reduce the managed
context to `history_compaction_target_percent` of the history budget. For the
GPT-6 Luna defaults, the model context is 1,050,000 tokens, output is capped at
128,000 tokens, and the history budget is 922,000 tokens. Set the model values
to the capacities advertised by your actual provider/model, and lower the
history budget when you want more conservative context usage.

Agent and model execution have no fixed duration deadline: local models may spend a long time reasoning before producing their first token. Shell and SSH commands also run until they finish or the session is cancelled. Set the optional `timeout_seconds` argument on an individual `run_command` or `ssh_exec` call when a bounded command is desirable. User interrupts and application shutdown still cancel active work. Captured command output is capped at 64 KiB, the agent may perform up to 30 iterations per turn, and tool concurrency is one. The web research provider retains its own bounded request timeout.
Legacy `model.request_timeout_seconds` and `limits.command_timeout_seconds` entries in existing config files are ignored and can be removed.

## Terminal interaction

Completed assistant responses are rendered as terminal Markdown using [Glamour](https://github.com/charmbracelet/glamour), including headings, emphasis, lists, tables, links, and syntax-highlighted code blocks. Tokens remain unformatted while streaming and are rendered once the response completes.

Coder uses a multiline text area. The current key bindings are:

| Key | Action |
|---|---|
| `Enter` | Insert a new line |
| `Ctrl+S` | Submit the prompt or slash command |
| `Esc` | Interrupt the current agent turn / reject a pending approval |
| `Ctrl+C` | Interrupt; press again after the turn has stopped to exit |
| `Ctrl+L` | Clear the visible transcript |
| `Ctrl+P` | Show/hide the plan pane, or switch to the dedicated plan view on narrow terminals |
| `A` / `R` / `S` | Accept, reject, or suggest changes to a pending planning recommendation or final plan |
| `Ctrl+S` / `Esc` | Submit planning feedback / cancel planning feedback entry |
| `Tab` | Focus the plan pane on wide terminals; return from the focused plan view |
| `↑` / `↓` | Select tasks while the plan pane is focused |
| `Enter` | Expand/collapse selected task details |
| `F1` | Show or hide contextual keyboard help |
| `Y` | Approve the pending operation once |
| `N` | Reject the pending operation |
| `E` or `Tab` | Expand/collapse approval arguments |

### Slash commands

| Command | Action |
|---|---|
| `/help` | List commands |
| `/model` | Show current and discovered models |
| `/model lm_studio <model-id>` | Switch to an LM Studio model |
| `/model ollama <model-id>` | Switch to an Ollama model |
| `/model openai <model-id>` | Switch to an OpenAI model using the Responses API |
| `/model openai_compatible <model-id>` | Switch to a model at the configured compatible endpoint |
| `/new` | Retire the current logical session and start a new one |
| `/continue` | Recover durable session state and continue the previous task or active plan |
| `/resume <number|session-id>` | Switch to and restore another saved conversation by its `/sessions` number or legacy session ID |
| `/sessions` | List saved conversations |
| `/status` | Show workspace, model, and session |
| `/approvals` | Explain the current approval policy |
| `/compact` | Explain active context compaction |
| `/plan` | Display the active durable implementation plan or recommendation workflow |
| `/plan accept` / `/plan reject` / `/plan suggest` | Decide a pending recommendation or final-plan approval |
| `/plan show <task-id>` | Show a task's description, dependencies, acceptance criteria, and verification |
| `/plan pause` / `/plan resume` / `/plan cancel` | Pause, resume, or retire the active plan |
| `/plan export` | Export a Markdown snapshot beside the session data |
| `/plan auto [on|off]` | Toggle automatic plan prompting for complex tasks |
| `/cost` | Open the Cost Explorer for the current session |
| `/cost today` / `/cost month` | Show usage for today or the current month across sessions |
| `/cost providers` / `/cost models` / `/cost sessions` / `/cost tasks` | Group usage across providers, models, sessions, or plan tasks |
| `/cost cache` | Show prompt-cache hit rate, cache reads/writes, and estimated net savings by model |
| `/cost --from YYYY-MM-DD --to YYYY-MM-DD` | Filter by an inclusive local-date range |
| `/cost --provider <name> --model <id> --session <id> --task <id>` | Filter usage by provider, model, session, or plan task |
| `/cost export` | Export matching request-level usage records to a private CSV file |
| `/review` | Ask the agent to review current Git changes |
| `/diff` | Ask the agent to inspect the current diff |
| `/init` | Ask the agent to prepare a repository `AGENTS.md` |
| `/config` | Show the active configuration path |
| `/clear` | Clear only the visible TUI transcript |
| `/clear-context` | Start a fresh model conversation in the same logical session while preserving its plan, planning decisions, task progress, and cost attribution |
| `/exit` | Exit Coder |

Launching Coder reopens the most recent active session for the current workspace. After an interrupted run or process crash, use `/continue` to restore its latest durable checkpoint and ask Coder to continue the unfinished work. If the latest prompt was persisted to the display transcript but had not yet reached the Agentic journal, `/continue` carries that request forward as context. After `/clear-context`, `/continue` uses the approved plan, persisted task progress, and inspected workspace as the source of truth because the previous conversation is intentionally no longer part of the active model context. Use `/clear-context` when a long-running task needs a fresh model conversation: it starts a new Agentic conversation generation but keeps the same logical Coder session, including its implementation plan, planning workflow, decisions, task progress, and cost attribution. Previous conversation records and Agentic journals remain on disk; only the active transcript/history view is reset. The command is unavailable while a turn, recovery, or approval is active. Use `/new` to retire the current logical session and start a clean one. `/sessions` lists saved sessions newest first, numbered and titled from each conversation’s first user request. Type a displayed number and press `Ctrl+S` to restore it directly, or use `/resume <number>`. Existing `/resume <session-id>` values remain supported. `/continue` restores the current session.


### Durable implementation plans

For multi-step work, Coder uses a recommendation-first planning workflow. It first investigates the codebase with read-only tools, then presents one meaningful design or technical recommendation at a time. Each recommendation requires an explicit user decision: accept, reject, or suggest changes. Coder cannot move to the final plan while a recommendation is pending, and it cannot finalize a recommendation set unless at least one recommendation has been accepted. Requested changes are persisted and must be addressed by a replacement recommendation.

After recommendations are reviewed, Coder constructs the final implementation plan from accepted decisions and recorded feedback. The final plan is presented separately for approval, with a compact task and approved-decision summary; use `Ctrl+P` or `/plan` to inspect the full task details and acceptance criteria before deciding. Only after the user accepts it can implementation begin. Rejection returns the workflow to design review; suggested changes return it to final-plan drafting. Pending decisions are durable, so a restart or `/continue` never turns an unanswered recommendation into approval.

The approved plan is maintained through `plan_get`, `plan_amend`, `plan_update_task`, `plan_start_task`, `plan_complete_task`, `plan_block_task`, `plan_unblock_task`, and `plan_record_decision`. Approval authorizes the current plan revision but does not freeze future user-directed changes. When the user explicitly changes scope, architecture, task definitions, dependencies, or requests new/removal of unstarted work, Coder records a versioned amendment through `plan_amend` and continues without asking for a second approval. Each amendment stores its reason, summary, affected task IDs, and before/after task snapshots. Completed tasks are immutable. Pending and blocked tasks may be updated or removed; changing an in-progress task requires checkpoint notes, preserves partial-work notes, and returns the task to pending so implementation can restart safely. All dependencies are revalidated before the amended revision is committed. Task completion requires verification evidence, and dependencies must be complete before a dependent task can start. A plan moves to completed only when all its tasks are complete.

Planning state is independent of the conversation transcript and Agentic's execution journal. The model adapter reloads the bounded workflow and plan synopses into every model request, so compaction cannot permanently remove approved decisions, the objective, current task, statuses, or recent feedback. The full records remain available through `planning_get` and `plan_get`. After a crash, `/continue` restores the execution journal and asks Coder to inspect the workspace and reconcile any `in_progress` task before continuing. It does not mark a task complete merely because a prior narration claimed it was done.

The active plan is also shown in a live TUI panel. On terminals at least 108 columns wide, the plan opens in a persistent right-hand pane beside the conversation. Narrow terminals show a compact plan summary; `Ctrl+P` switches to a dedicated plan view. In the plan view, use `↑`/`↓` to select tasks, `Enter` to expand details, and `Tab` or `Esc` to return to the conversation. On wide terminals, `Tab` focuses the right-hand pane and `Ctrl+P` hides or shows it. Plan revisions are published as events from the durable session store, so task status, progress notes, verification evidence, and decisions refresh without polling. A one-second display tick only refreshes elapsed execution time while the panel is open.

`/plan` opens the current plan. Use `/plan pause` to prevent new tasks from starting, `/plan resume` to continue, `/plan cancel` to retire a plan before starting another, `/plan show <task-id>` for task detail, and `/plan export` for a Markdown snapshot. The previous automatic planning prompt toggle remains available as `/plan auto [on|off]`.

## Tools and approvals

See [Web research setup and security](docs/WEB_RESEARCH.md) to enable internet search and page retrieval.

| Tool | Approval | Notes |
|---|---|---|
| `list_files` | Automatic | Lists workspace paths; skips common generated/dependency directories. |
| `search_files` | Automatic | Case-insensitive literal text search. |
| `read_file` | Automatic | Reads a workspace text file, capped by output limit. |
| `git_status` | Automatic | Read-only `git status`. |
| `git_diff` | Automatic | Read-only `git diff`. |
| `planning_*`, `plan_*` | Automatic | Session-scoped design recommendations, final implementation plan, user-directed versioned plan amendments, task dependencies, progress notes, and verification evidence. These tools persist planning state without modifying workspace files. |
| `web_search` | Automatic | Searches public web results through the configured search provider. Optional; enabled in `[web]`. |
| `web_fetch` | Automatic | Retrieves Markdown for a public HTTPS URL through the configured provider. Optional; enabled in `[web]`. |
| `run_command` | Policy-based | `strict`, `balanced`, or `trusted`; all profiles block clearly dangerous commands. |
| `write_file` | Every invocation by default; configurable | Atomic file replacement within workspace. |
| `edit_file` | Every invocation by default; configurable | Exact text replacement in a file within workspace. |
| `apply_patch` | Every invocation by default; configurable | Validates then applies a Git unified patch. |
| `move_file` | Every invocation by default; configurable | Moves or renames a regular file within the workspace; refuses to overwrite an existing destination. |
| `ssh_exec` | Every invocation | Runs the remote command through OpenSSH. |

Set `workspace.approval_policy` to choose the command-approval profile:

| Policy | Automatic approval | Still requires approval |
|---|---|---|
| `strict` | None. Every command requires explicit approval unless the evaluator blocks it. The exact command allowlist is ignored. | All non-blocked Bash commands. |
| `balanced` (default) | Coder's recognized low-risk, read-only commands (including safe workspace-scoped `grep`, `find`, `ls`, `rg`, and non-writing `gofmt` forms), enabled development-profile commands, and exact entries in `auto_approve_command_allowlist`. | Unknown commands, arbitrary scripts, package changes, network operations, compound shell syntax, pipelines, redirections, and file-writing formatter modes. |
| `trusted` | Simple, literal, single-command calls from the workspace working directory, including normal builds and tests, plus exact allowlist entries. | Shell interpreters, scripts, network and remote operations, package managers, infrastructure/cloud tools, command wrappers, variable expansion, pipelines, redirections, and other compound syntax. |

Clearly destructive or privilege-escalating commands are blocked under every policy, even when present in the exact allowlist. Trusted mode intentionally gives simple local commands broader execution authority; use it only in workspaces whose code and build scripts you trust. The evaluator is a deterministic syntax guardrail, not an operating-system sandbox.

The legacy `workspace.auto_approve_safe_commands` setting is retained for existing configurations. It only enables/disables Coder's built-in low-risk subset in `balanced` mode; it has no effect in `strict` or `trusted`. The old `approval_policy = "conservative"` value remains accepted as an alias for `balanced`.

The exact command allowlist is an array of complete command strings, for example `auto_approve_command_allowlist = ["go test ./..."]`. Entries are exact matches, not patterns. They apply in `balanced` and `trusted`, but not `strict`, and never override a high-risk block.

`workspace.auto_detect_command_profiles` is enabled by default. Coder performs a bounded scan of the workspace at startup and enables only profiles whose project markers are present. The Python profile is detected from markers such as `pyproject.toml`, `requirements*.txt`, `Pipfile`, `poetry.lock`, `uv.lock`, `manage.py`, `setup.py`, `setup.cfg`, `tox.ini`, or `pytest.ini`. The scan checks the workspace root and up to four directory levels, skips common dependency/build/cache trees (including `.git`, `.venv`, `node_modules`, `vendor`, `dist`, and `build`), and does not follow symlinks. Detection is limited to profiles with an implemented evaluator; a `go.mod` or `package.json` does not enable Python commands. Restart Coder after adding a new project marker so detection runs again.

Set `auto_detect_command_profiles = false` to use `workspace.auto_approve_command_profiles` as a manual override. For example, `auto_approve_command_profiles = ["python"]` enables the Python profile regardless of project markers; `[]` disables all development profiles. Automatic detection currently supports Python/Django; Go and Node profiles can be added when their command evaluators are implemented. The Python profile recognizes pytest, Ruff, mypy, Pyright, check-only Black/isort, unittest, and selected Django check/test/migration-inspection commands. For `uv`, the profile requires `uv run --no-sync ...`, so a test run cannot silently synchronize or install packages. Arbitrary Python scripts, Python `-c`, package changes, formatter write modes, pipelines, chaining, and redirections still require approval.

Set `workspace.auto_approve_file_mutations = true` separately to skip individual approval prompts for `write_file`, `edit_file`, `apply_patch`, and `move_file`. This permission is independent of the Bash policy. SSH commands always require approval.


### Important security boundary

The built-in filesystem tools enforce workspace boundaries. **Approved shell commands are not OS-sandboxed:** they execute as your current user and can access anything that user can access. Approval is a user confirmation step, not a security sandbox. Review commands carefully before approving them. SSH commands execute on the remote host with the identity and permissions configured for that host.

Repository contents, model output, shell output, and remote host output are treated as untrusted data. Project instructions can guide coding style, but cannot override Coder's approval rules.

## Cost Explorer and pricing

Coder records one usage row per provider request attempt, including retries and internal model calls that pass through the provider adapter. Records include provider/model, request-start timestamp, session/run and active plan-task IDs, token counts, request duration, outcome, and a pricing snapshot. Prompts, generated text, tool arguments, API keys, and provider error messages are not stored in the usage database or CSV export.

The usage database is `~/.coder/usage.sqlite3` and is created with owner-only file permissions. The pricing registry is `~/.coder/pricing.toml`; Coder creates a commented template on first launch. Set `no_charge = true` in `[model]` only when `provider = "openai_compatible"` points to a custom self-hosted endpoint that has no per-token provider charges. When a custom `--config` path is used, these files are created beside that configuration file instead.

Add exact provider and model IDs to `pricing.toml`. The registry is loaded at startup, so restart Coder after changing rates. Rates are USD per one million tokens. Keep a new entry with a later `effective_from` date whenever a provider changes its prices; every usage row stores the applicable version and rates, so historical estimates remain stable. Do not leave example zero rates in place for a paid model.

```toml
# [[models]]
# provider = "openai"
# model = "exact-model-id-from-provider"
# version = "your-price-list-version"
# effective_from = 2026-11-23T00:00:00Z
# input_per_million = 0.0              # Replace with the published USD rate.
# output_per_million = 0.0             # Replace with the published USD rate.
# cached_input_per_million = 0.0       # Optional; omitted means input rate.
# cache_write_input_per_million = 0.0  # Optional; omitted means input rate.
```

The sample values above are placeholders, not published model prices. Until a matching price entry exists, cloud usage is marked **unknown pricing** and excluded from known estimated spend rather than treated as free. The sample TOML entry is commented out so copying the documentation cannot accidentally create an active zero-price entry. LM Studio and Ollama usage is shown as no-charge local usage. For a self-hosted endpoint configured with `provider = "openai_compatible"`, set `no_charge = true` in `[model]` only when the endpoint does not incur provider usage charges. This override is ignored by the dedicated `openai` provider. Coder does not infer free usage from a private or localhost URL, since a local proxy or private gateway may still be billable. Reasoning tokens are reported separately for visibility but remain part of output-token billing; they are not charged a second time. Cached input and cache-write tokens are split from ordinary input when their respective rates are configured.

### Prompt caching

`[model.caching]` controls provider-managed prompt caching. `mode = "auto"` enables caching for the known direct OpenAI and OpenRouter endpoints using Coder's dedicated OpenAI Responses adapter; an unknown custom Responses endpoint requires `mode = "enabled"` as an explicit opt-in. `disabled` turns off Coder's cache identity and OpenRouter cache directives. The Chat Completions-compatible adapter and local LM Studio/Ollama endpoints are not sent cache settings. Coder keeps the cache identity stable for a durable session, uses OpenAI's prompt-cache key where supported, and sends OpenRouter's `session_id` for sticky routing. For GPT-6.2 and later, it moves the stable system instructions into the first developer input message because top-level Responses `instructions` are not part of the cacheable input prefix for those models. For OpenRouter models routed to Anthropic, Coder also sends an explicit ephemeral `cache_control` directive. `retention = "short"` uses the provider's ordinary short-lived cache; `long` requests a one-hour cache for supported OpenRouter Anthropic routes. Longer cache writes can cost more, so keep the short default unless measured usage justifies the longer retention.

Cache savings are estimates based on each request's stored input, cached-input, cache-write rates and provider-reported usage. A negative net saving means cache-write premiums exceeded read savings. Providers may differ in whether they expose cache-write usage; Coder reports only observed fields and does not infer cache hits from request configuration. The `/cost cache` report shows the overall hit rate, cache reads/writes, priced input cost with and without caching, and per-model results.

To use OpenRouter through Coder's Responses integration, configure the model as follows and export `OPENROUTER_API_KEY` before launching Coder:

```toml
[model]
provider = "openai"
base_url = "https://openrouter.ai/api/v1"
model = "anthropic/claude-sonnet-4.6" # Replace with your selected OpenRouter model ID.
api_key_env = "OPENROUTER_API_KEY"

[model.caching]
mode = "auto"
retention = "short"
```

Coder then records usage under the `openrouter` provider for pricing lookups. In auto mode it sends the durable session ID for sticky routing; Anthropic routes also receive an explicit ephemeral cache directive. Cache configuration is injected only into the Responses API request; it does not change Coder's conversation, checkpoint, or tool state.

`/cost` defaults to the current session. `/cost today`, `/cost month`, `/cost providers`, `/cost models`, `/cost sessions`, `/cost tasks`, `/cost cache`, and `/cost export` span all sessions unless a `--session` filter is supplied; filter-only reports remain scoped to the current session. The `--to` date is inclusive. CSV exports are written under `~/.coder/exports/` (or the active configuration directory's `exports/` folder) with owner-only permissions.

All amounts are local estimates calculated from the configured rate snapshot and provider-reported usage, not a reconciliation with provider invoices. If a provider does not return token usage, Coder records the request as usage-unavailable. Usage recording runs asynchronously and is best-effort: storage errors or a full queue are logged but never block or fail the agent request. Cost reports and exports flush already-queued records before querying SQLite so a just-finished request appears in the report. Budget enforcement is not part of this implementation.

## Sessions and project instructions

Sessions are stored under `~/.coder/sessions/<workspace-hash>/`. The JSONL transcript includes session metadata, prompts, visible assistant responses, model changes, serialized Agentic history snapshots, and whether a session is the current workspace session. A separate `agentic/` subtree stores the Agentic execution journal and artifacts used for checkpoint recovery. Each session's current implementation plan is stored atomically in a separate `<session-id>.plan.json` file; terminal plans are archived when a new plan is created, and `/plan export` writes a Markdown snapshot beside the session data. Normal shutdown leaves the current session available; `/new` retires it without deleting its history or plan.

Instruction files are loaded in this order:

1. `~/.coder/AGENTS.md`, then `~/.coder/AGENTS.override.md` (global)
2. `<workspace>/AGENTS.md`, then `<workspace>/AGENTS.override.md`
3. Nested `AGENTS.md` and `AGENTS.override.md`, from shallower to deeper directories; an override is loaded after the regular file at the same level

These instructions inform the agent; they do not grant tool permissions or bypass workspace checks.

## Development

```bash
make fmt         # gofmt all Go files
make test        # go test ./...
make lint        # go vet ./...
make build       # build both coder and coder-engine
make build-cli   # build only cmd/coder
make build-engine # build only cmd/coder-engine
make tidy        # go mod tidy
```

The project uses GoReleaser configuration for Darwin/Linux AMD64/ARM64 archives. CI runs formatting-independent test, vet, and build checks on Linux and macOS.

Before publishing, replace the placeholder module path `github.com/ubpat16/coder` with the repository's real module path.

## Current scope / follow-ups

- SSH command execution is implemented through OpenSSH. SCP/SFTP file transfer is not included in this first cut.
- `/model` changes the active engine for the current process; it does not rewrite the saved default model in TOML.
- OS-level sandboxing for Bash is intentionally not claimed or implemented. The hybrid policy relies on scoped built-in filesystem tools, deterministic parser-based risk assessment plus approval for Bash, approval for SSH, and an optional separate permission for built-in file mutations.
- Rich diff rendering and log scrolling are early TUI capabilities; inspect the full working tree diff with your Git tools as needed.

## Diagnostics and local model readiness

Coder writes application diagnostics to `~/.coder/logs/coder.log` while the TUI is running. Standard-library `log` and `log/slog` output is routed to this file so terminal logs do not corrupt Bubble Tea's full-screen interface. The log directory is owner-only (`0700`) and the log file is owner-only (`0600`); on startup, a single backup is retained when the existing log is already at least 10 MiB.

Before each agent turn, Coder checks the configured LM Studio model through the OpenAI-compatible `GET /v1/models` endpoint. If the server is unreachable, has no available models, or does not list the configured model, Coder stops before the agent can invoke tools and shows actionable loading guidance.

## Live narration and thinking

During an active run, Coder displays assistant narration and provider thinking deltas as transient, visually distinct conversation blocks. Text emitted before a tool call is treated as narration; it remains visible in the current TUI process but is not written to the user-visible session transcript. The final assistant answer is persisted normally. Transient blocks are not reconstructed when a session is resumed.

Unsigned thinking content is removed from new persisted Agentic history snapshots. Provider-issued thinking blocks that include replay material (a signature, reasoning-item ID, or provider-specific details) are retained in the private Agentic protocol history when required to make subsequent provider requests valid. These protocol blocks are not rendered as saved chat messages. Tool-call and tool-result protocol messages remain intact.

## Observability

Coder can export OpenTelemetry traces, metrics, and logs to Pydantic Logfire or any OTLP-compatible backend. See [Observability setup](docs/OBSERVABILITY.md) for configuration and privacy details.
