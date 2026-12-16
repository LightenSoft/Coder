# Definition of Done

An issue can be marked Done only when every applicable requirement below is verified.

## Engineering requirements

- [ ] The implementation meets the issue's acceptance criteria.
- [ ] Existing behaviour and backwards compatibility are considered; regressions are tested.
- [ ] Relevant unit tests are added/updated and pass.
- [ ] Relevant integration/end-to-end tests pass for process, persistence, protocol and cross-platform changes.
- [ ] Formatting, lint/static analysis and build checks pass, or an explicitly approved exception is documented.
- [ ] Error handling, cancellation, timeouts and cleanup are covered where relevant.
- [ ] Security and permission boundaries are preserved.
- [ ] No credentials, personal data or unintended generated artifacts are committed.
- [ ] Public interfaces and protocol changes are documented and versioned.
- [ ] Architecture docs/ADRs are updated when responsibilities or decisions change.

## UI-specific requirements

- [ ] Dark and light themes are checked.
- [ ] Loading, empty, error, disconnected and disabled states are handled.
- [ ] Keyboard navigation and shortcuts work on macOS (Cmd) and Windows/Linux (Ctrl) as appropriate.
- [ ] Resizing, narrow layout and accessibility/focus behaviour are inspected.
- [ ] Long lists/logs/terminal output are bounded or virtualized.
- [ ] Editor buffer and external file changes reconcile without overwriting unsaved user edits.

## Cross-platform requirements

- [ ] OS-specific paths, shells, process lifecycle, PTY, credentials and packaging are abstracted and tested.
- [ ] Each OS listed in the issue's Platform field has a successful test or an explicit documented exclusion.
- [ ] A macOS-only result is not reported as proof of Windows/Linux compatibility.

## Delivery requirements

- [ ] Code review is complete and required conversations are resolved.
- [ ] Pull request is merged (or the issue is a documentation-only deliverable accepted through the agreed review path).
- [ ] The issue links the PR and records test evidence.
- [ ] GitHub Project status and `STATUS.md` are consistent.

A test that could not run due to missing toolchain/dependency/network is **not** a passing test. Record it as blocked and identify the environment needed to verify it.
