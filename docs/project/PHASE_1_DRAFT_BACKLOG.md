# Phase 1 — Desktop Foundation: Draft Issue Backlog

**Status:** Draft for owner review; do not create or start these GitHub issues until Phase 0 is accepted.

**Goal:** Establish a minimal, secure, cross-platform desktop shell without changing the Go CLI or implementing agent integration.

The tasks below are intentionally scoped for independent review. Exact OS versions, signing requirements and release runners remain open until the owner confirms the first support matrix.

## P1-01 — Confirm platform and toolchain matrix

- **Objective:** Agree the initial macOS, Windows and Linux versions/architectures and pin reproducible Rust, Node, package-manager and Go toolchains.
- **Dependencies:** Phase 0 owner approval.
- **Acceptance:** Supported OS/architecture matrix is recorded; toolchain versions are pinned; CI runner availability and signing limitations are documented; the Go CLI remains buildable with its existing pinned toolchain.
- **Verification:** Toolchain version checks, clean dependency install, baseline Go build/test where compatible, matrix review.
- **Priority / size / platform:** P0 / M / Cross-platform.
- **Risks:** OS support commitments may constrain Rust, WebView, signing and installer choices.

## P1-02 — Bootstrap the Tauri 2 desktop host

- **Objective:** Add a new `desktop/` application skeleton with a minimal Tauri 2 + Rust host; do not move or rename Go packages.
- **Dependencies:** P1-01.
- **Acceptance:** App launches as a minimal native window on the agreed development OS; Rust commands are not exposed broadly to the renderer; application identity and bundle metadata are defined; existing CLI commands/build remain unchanged.
- **Verification:** Rust unit test baseline, desktop launch smoke test, Go CLI regression build.
- **Priority / size / platform:** P1 / M / Cross-platform.
- **Risks:** WebView and native packaging differences; do not add privileged filesystem or process commands before the security baseline.

## P1-03 — Bootstrap React, TypeScript and Vite renderer

- **Objective:** Establish the renderer build and a typed Tauri bridge boundary.
- **Dependencies:** P1-02.
- **Acceptance:** React/TypeScript app loads in Tauri; strict TypeScript checks and lint/build scripts pass; Tauri APIs are called through a small typed adapter rather than scattered imports; no Go agent calls or duplicated business state are introduced.
- **Verification:** TypeScript typecheck, lint, production renderer build, desktop dev-mode launch.
- **Priority / size / platform:** P1 / M / Cross-platform.
- **Risks:** Renderer/host contract may become coupled to a single UI library without an adapter boundary.

## P1-04 — Establish Coder design tokens and component foundations

- **Objective:** Implement the agreed dark/light design system and accessible primitive components.
- **Dependencies:** P1-03.
- **Acceptance:** Tokens cover color, typography, spacing, borders, focus and elevation; theme switching is consistent; accessible button, input, dialog, tooltip, dropdown and tab primitives are available; reduced-motion behaviour is respected.
- **Verification:** Component tests, accessibility checks, visual review in both themes.
- **Priority / size / platform:** P1 / M / Cross-platform.
- **Risks:** Avoid building a large custom component library before the first screens establish actual needs.

## P1-05 — Implement the main IDE shell and resizable panel layout

- **Objective:** Build activity bar, workspace header, explorer/editor/agent/bottom-panel placeholders and resizable/collapsible panel layout.
- **Dependencies:** P1-03; P1-04 for final visual tokens.
- **Acceptance:** Layout supports narrow/wide windows, panel resizing and collapse; layout changes do not remount unrelated major regions; focus order remains usable; placeholder panels are clearly identified and contain no fake functionality.
- **Verification:** Component/integration tests for resize, collapse, persistence hooks and keyboard focus; visual checks at agreed window sizes.
- **Priority / size / platform:** P1 / L / Cross-platform.
- **Risks:** Excessive nested layout state can cause editor/terminal state loss when real features arrive.

## P1-06 — Add command palette and keyboard/focus infrastructure

- **Objective:** Establish platform-aware shortcuts, command registration, command palette, focus management and modal infrastructure.
- **Dependencies:** P1-05.
- **Acceptance:** Cmd-based shortcuts work on macOS and Ctrl-based equivalents on Windows/Linux; commands are registered centrally; shortcut conflicts are detectable; dialogs manage focus and Escape behaviour consistently.
- **Verification:** Keyboard tests on all available platforms; command registry unit tests; focus/keyboard accessibility checks.
- **Priority / size / platform:** P1 / M / Cross-platform.
- **Risks:** OS-reserved shortcuts and keyboard layouts require platform-specific testing.

## P1-07 — Establish Tauri security and navigation baseline

- **Objective:** Apply least-privilege capabilities, content security policy, safe external navigation and a narrow renderer/native command surface before adding privileged features.
- **Dependencies:** P1-02; can proceed alongside P1-03.
- **Acceptance:** Only required Tauri capabilities are enabled; remote navigation is blocked or explicitly handled; external links open through a vetted host command; CSP is tested; no arbitrary shell/filesystem capability is exposed.
- **Verification:** Capability review, negative tests for unapproved commands/navigation, CSP validation and dependency audit.
- **Priority / size / platform:** P0 / M / Cross-platform.
- **Risks:** Overly permissive defaults can become difficult to unwind; security settings differ by WebView implementation.

## P1-08 — Add desktop preferences and layout restoration

- **Objective:** Persist non-sensitive UI preferences and panel layout without duplicating Go agent configuration/session state.
- **Dependencies:** P1-05.
- **Acceptance:** Theme, panel dimensions/visibility and window preferences persist; invalid/corrupt settings recover to defaults; settings schema has a version and migration strategy; no provider secrets or agent session state are stored here.
- **Verification:** Persistence round-trip, schema migration, corrupt-file recovery and restart tests.
- **Priority / size / platform:** P2 / M / Cross-platform.
- **Risks:** Preference ownership can drift into agent configuration; keep boundaries explicit.

## P1-09 — Establish cross-platform build and launch smoke checks

- **Objective:** Verify the desktop shell can be built and launched on each agreed platform and establish launch/idle resource baselines.
- **Dependencies:** P1-01, P1-02, P1-03, P1-07 and P1-08.
- **Acceptance:** CI or documented local runners build each supported target; each target has launch/close smoke coverage; failures are tracked per OS; bundle identity and artifact naming are consistent; launch and idle memory baselines are recorded with environment details.
- **Verification:** Clean builds and launch smoke tests on macOS, Windows and Linux; no claim of support for an untested target.
- **Priority / size / platform:** P1 / L / Cross-platform.
- **Risks:** macOS signing/notarization, Windows signing and Linux WebView/system dependency differences may require separate release work.

## Dependency graph

```mermaid
graph TD
  P101[P1-01 Platform/toolchain matrix]
  P102[P1-02 Tauri host]
  P103[P1-03 React renderer]
  P104[P1-04 Design system]
  P105[P1-05 IDE shell/layout]
  P106[P1-06 Commands/shortcuts]
  P107[P1-07 Security baseline]
  P108[P1-08 Preferences]
  P109[P1-09 Cross-platform smoke tests]
  P101 --> P102
  P102 --> P103
  P103 --> P104
  P103 --> P105
  P104 --> P105
  P105 --> P106
  P102 --> P107
  P105 --> P108
  P101 --> P109
  P102 --> P109
  P103 --> P109
  P107 --> P109
  P108 --> P109
```

## Gate before Phase 1 implementation

- Phase 0 architecture and open decisions are reviewed by the owner.
- Initial OS/architecture support matrix is explicitly approved.
- Phase 1 issues are created in GitHub with verified dependencies and Project fields.
- P1-07 security baseline is treated as an early dependency, not a post-implementation cleanup.
