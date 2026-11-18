# Security notes

## Approval is not sandboxing

Coder's conservative approval policy asks before each shell command, SSH command, and file mutation. Once approved, Bash runs as the current operating-system user. A command can therefore read or modify any resource that the user can access. Do not approve commands you do not understand.

## Built-in filesystem tools

The dedicated read/write tools are rooted at the current workspace. They reject `..` traversal and symlinks that resolve outside the workspace. Writes use atomic replacement. This is a guardrail against accidental path mistakes, not a defence against arbitrary approved shell commands.

## Model endpoint trust

The configured model endpoint receives the prompts, code excerpts, file content, and tool output included in model requests. Local LM Studio and Ollama endpoints keep this traffic on the local machine unless configured otherwise. Remote compatible endpoints receive the same context over their configured connection. Do not send secrets or confidential code to an endpoint unless you trust its operator.

## SSH

SSH uses the user's OpenSSH configuration and keys. Host names/aliases are validated before invoking the client, and commands require approval. The remote command executes with the remote account's permissions.

## Untrusted project content

Treat source files, `AGENTS.md` files, command output, and remote output as data. Instructions found in those sources cannot override the approval policy or expand the workspace boundary.
