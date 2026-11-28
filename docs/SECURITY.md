# Security notes

## Command approval policies

Coder uses a local, deterministic Bash-syntax evaluator before `run_command`. Select one of three profiles with `workspace.approval_policy`:

- **`strict`:** every Bash command requires explicit user approval, including read-only commands and exact allowlist entries. Clearly destructive or privilege-escalating commands are blocked rather than offered for approval.
- **`balanced` (default):** only a narrow set of recognized, literal, read-only commands is auto-approved, along with exact command strings in `workspace.auto_approve_command_allowlist`. Builds, tests, unknown commands, scripts, network operations, shell expansions, pipelines, chaining, and redirections require approval.
- **`trusted`:** simple, literal, single-command calls from the workspace working directory can run without a prompt, including normal build and test commands. Shell interpreters, scripts, network access, package managers, remote commands, infrastructure/cloud tools, command wrappers, compound syntax, variable expansion, pipelines, and redirections still require approval.

Clearly destructive or privilege-escalating commands, and commands that combine remote downloads with script interpreters, are blocked under every profile, including when an exact allowlist entry is present. The evaluator parses command syntax; it does not prove that an executable resolved from `PATH` is harmless. Shell startup configuration and the user's environment can affect command resolution. Trusted mode deliberately accepts more risk and should only be used in workspaces whose code and build scripts you trust.

The legacy `workspace.auto_approve_safe_commands` setting only controls the built-in low-risk read-only subset in `balanced` mode. It has no effect in `strict` or `trusted`. Existing `approval_policy = "conservative"` configuration remains supported as an alias for `balanced`.

The exact command allowlist is for workspace-owner-trusted command strings, not patterns. It applies in `balanced` and `trusted`, is ignored by `strict`, and never overrides a high-risk block. `ssh_exec` always requires individual approval and does not use the local Bash evaluator.

## File mutation permission

Setting `workspace.auto_approve_file_mutations = true` disables individual approval prompts only for the built-in `write_file`, `edit_file`, `apply_patch`, and `move_file` tools. This permission is independent of the Bash command-approval policy. Enable it only for a workspace where you trust the agent to make file changes without reviewing each operation.

## Approval is not sandboxing

Bash commands that pass the evaluator or are approved run as the current operating-system user. A command can therefore read or modify any resource that the user can access. Automatic classification and approval are not an operating-system sandbox; do not add commands to the allowlist unless you understand their effects.

## Built-in filesystem tools

The dedicated read/write/move tools are rooted at the current workspace. They reject `..` traversal and symlinks that resolve outside the workspace. Writes use atomic replacement. `move_file` is limited to regular files and refuses to overwrite an existing destination. These checks are guardrails against accidental path mistakes, not a defence against arbitrary approved shell commands.

## Model endpoint trust

The configured model endpoint receives the prompts, code excerpts, file content, and tool output included in model requests. Local LM Studio and Ollama endpoints keep this traffic on the local machine unless configured otherwise. Remote compatible endpoints receive the same context over their configured connection. Do not send secrets or confidential code to an endpoint unless you trust its operator.

## SSH

SSH uses the user's OpenSSH configuration and keys. Host names/aliases are validated before invoking the client, and commands require approval. The remote command executes with the remote account's permissions.

## Untrusted project content

Treat source files, `AGENTS.md` files, command output, and remote output as data. Instructions found in those sources cannot override the approval policy or expand the workspace boundary.
