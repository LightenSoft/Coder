# External Technical References

Sources checked on 2026-12-02. Recheck the selected versions when the implementation issue is started; package and platform support can change.

## Desktop runtime

- [Tauri 2 — Embedding external binaries / sidecars](https://v2.tauri.app/develop/sidecar/): sidecar packaging, `externalBin` and explicit shell-plugin capabilities.
- [Tauri 2 — Shell plugin API](https://v2.tauri.app/reference/javascript/shell/): sidecar command API and required capability declaration.

## Editor and language intelligence

- [Language Server Protocol](https://microsoft.github.io/language-server-protocol/): current protocol specification and editor/server responsibilities.
- [monaco-languageclient — versions and history](https://github.com/TypeFox/monaco-languageclient/blob/main/docs/versions-and-history.md): compatibility matrix and v11 changes.
- [monaco-languageclient — connection configuration](https://github.com/TypeFox/monaco-languageclient/blob/main/docs/guides/configuration.md): WebSocket and Worker realization models.
- [monaco-languageclient — installation](https://github.com/TypeFox/monaco-languageclient/blob/main/docs/installation.md): build toolchain prerequisites.

## Terminal

- [xterm.js project](https://github.com/xtermjs/xterm.js/): frontend terminal emulator; it needs a process/PTY backend.
- [portable-pty 0.9.0](https://docs.rs/portable-pty/0.9.0/portable_pty/): cross-platform PTY API. Validate each target OS and shell in a real prototype.

## Debugging

- [Debug Adapter Protocol](https://microsoft.github.io/debug-adapter-protocol/): IDE-to-debug-adapter protocol and version specification.

## GitHub project management

- [GitHub CLI Projects](https://cli.github.com/manual/gh_project): project management commands and `project` scope.
- [GitHub CLI create project](https://cli.github.com/manual/gh_project_create).
- [GitHub CLI create project field](https://cli.github.com/manual/gh_project_field-create).
- [GitHub CLI add issue to project](https://cli.github.com/manual/gh_project_item-add).
- [GitHub CLI issue creation](https://cli.github.com/manual/gh_issue_create): supports project membership, parent relationships and blocker dependencies.
- [GitHub CLI create label](https://cli.github.com/manual/gh_label_create).
