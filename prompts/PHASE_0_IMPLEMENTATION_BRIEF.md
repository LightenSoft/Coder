# Coder IDE — Phase 0 Implementation Brief

This document defines the work scope, constraints and acceptance criteria for Phase 0: Architecture Audit and Project Baseline. It is an execution specification for the project owner and any implementation assistance; it does not delegate architecture approval or task ownership.

## Product direction

Coder is becoming a full cross-platform desktop IDE with an integrated AI coding agent. Preserve the existing Go agent engine and CLI. The desktop technology direction is Tauri 2 + Rust, React + TypeScript + Vite, Tailwind CSS, shadcn/ui/Radix, Monaco, xterm.js, Allotment, Zustand, TanStack Query, LSP and DAP. Treat detailed integration choices as proposed until validated against the actual repository and platform constraints.

## Non-negotiable constraints

1. Inspect the actual repository before changing anything.
2. Do not refactor, rewrite or modify production application code during Phase 0.
3. Do not replace existing persistence, permissions, tools, provider integrations or CLI behaviour.
4. Do not invent packages, APIs, schemas or capabilities.
5. Distinguish verified implementation from recommendation, open question and limitation.
6. Establish a build/test baseline and document existing failures without silently fixing them.
7. Inspect existing docs, templates, labels and GitHub projects before creating anything; avoid duplicates and preserve established conventions.
8. Do not print or expose credentials, tokens or secrets.
9. Do not commit, push, merge or publish repository code without explicit authorization.
10. Do not mark tasks Done without verified acceptance criteria.
11. No Phase 1 feature implementation is authorized.

## Step 1 — Discover repository and environment

- Inspect root files, Git remotes, default/current branch, working tree and latest commit.
- Confirm the repository identity from `git remote get-url origin`; do not assume owner/repository.
- Inspect Go module, entry points, packages, dependencies, tests and build commands.
- Inspect `.github`, current issue templates, pull request templates, labels conventions and relevant workflows.
- Check `gh --version` and `gh auth status`. Do not print access tokens.
- Check whether the authenticated GitHub account has access to this repository and whether the `project` scope/Projects V2 access is available.
- Inspect any existing GitHub Projects for this repository/owner before creating one.
- If remote permissions, project scope or repository access are missing, continue local documentation work and report the exact blocker. Do not pretend remote setup succeeded.

## Step 2 — Establish GitHub tracking

Create or reuse a GitHub Projects V2 project named `Coder IDE — Development Tracker` under the correct repository owner.

Configure fields:

- Status: Backlog, Ready, In Progress, In Review, Blocked, Done.
- Phase: Phase 0 — Architecture Audit; Phase 1 — Desktop Foundation; Phase 2 — Workspace and Editor; Phase 3 — Go Engine Integration; Phase 4 — Agent Experience; Phase 5 — Terminal and Git; Phase 6 — LSP and Debugging; Phase 7 — Production Readiness.
- Priority: P0 — Critical, P1 — High, P2 — Medium, P3 — Low.
- Size: XS, S, M, L, XL.
- Platform: Cross-platform, macOS, Windows, Linux, N/A.

Create views:

1. Development Board — board grouped by Status.
2. Roadmap — group by Phase.
3. Phase 0 — filter Phase 0.
4. Blockers — filter Blocked.
5. My Work — assigned to current user.
6. Backlog — Backlog and Ready.

Create missing labels only:

Area: `area:architecture`, `area:backend`, `area:desktop`, `area:frontend`, `area:editor`, `area:agent`, `area:terminal`, `area:debugger`, `area:git`, `area:security`, `area:release`, `area:docs`, `area:lsp`.

Type: `type:feature`, `type:bug`, `type:architecture`, `type:research`, `type:documentation`, `type:chore`, `type:testing`.

Additional: `needs-triage`.

Use native issue assignees and issue dependencies. Phase and Priority should be Project fields, not duplicate labels. Configure automatic issue addition only if supported and verify it.

If GitHub CLI does not support a required Project operation, inspect supported CLI help and use an authorized, documented method. If unavailable, record a manual action list and proceed with local work.

## Step 3 — Bootstrap repository documents

Apply the accompanying starter files under `docs/project/`, `docs/architecture/`, `.github/` and `prompts/`.

Before copying each file:

- Check whether it already exists.
- Read and preserve any useful existing content.
- Merge rather than overwrite when appropriate.
- Do not remove user-authored material.
- Keep the tracking documents concise and non-duplicative.

Required project docs:

- `docs/project/README.md`
- `docs/project/ROADMAP.md`
- `docs/project/STATUS.md`
- `docs/project/PHASE_0_PLAN.md`
- `docs/project/DEVELOPMENT_WORKFLOW.md`
- `docs/project/DEFINITION_OF_DONE.md`
- `docs/project/SESSION_LOG.md`

Required templates:

- `.github/ISSUE_TEMPLATE/task.yml`
- `.github/ISSUE_TEMPLATE/bug_report.yml`
- `.github/pull_request_template.md`

## Step 4 — Create Phase 0 issues

Create parent issue:

`[Phase 0] Architecture Audit and Project Baseline`

Create child issues or linked issues:

- P0-00 — Establish GitHub Project and tracking infrastructure.
- P0-01 — Existing repository and test baseline.
- P0-02 — Go engine architecture audit.
- P0-03 — Session, persistence and permission audit.
- P0-04 — Stitch design and workflow mapping.
- P0-05 — Desktop architecture and process design.
- P0-06 — IPC protocol and engine lifecycle design.
- P0-07 — LSP, DAP, terminal and Git assessment.
- P0-08 — Security and cross-platform assessment.
- P0-09 — Architecture documentation and implementation roadmap.

Each issue must contain context, scope, concrete acceptance criteria, tests/evidence, dependencies and risks. Apply appropriate area/type labels and Project fields. Do not assign people without authorization. Do not duplicate existing open issues; link or update them where appropriate. Use GitHub sub-issues when available; otherwise use a parent issue task list and linked issues.

Dependencies:

- P0-01 precedes P0-02 and P0-03.
- P0-01 and P0-02 precede P0-05.
- P0-02, P0-03 and P0-05 precede P0-06.
- P0-01 and P0-05 precede P0-07.
- P0-02, P0-03, P0-05, P0-06 and P0-07 precede P0-08.
- P0-01 through P0-08 precede P0-09.

## Step 5 — Execute the architecture audit

Inspect and document:

- Go entry points, package boundaries and public interfaces.
- Agent orchestration and lifecycle.
- LLM provider abstraction and streaming.
- Tool registry, execution and cancellation.
- Permission and approval enforcement.
- Planning and plan amendments.
- Session persistence, checkpoints and recovery.
- Activity logging and observability.
- Token accounting and cost calculations.
- Configuration and secret handling.
- Test coverage and current failures.

Do not assume the desktop requires a new engine. Identify what can be reused unchanged, what needs a thin adapter and what actually requires a change.

Inspect the supplied Stitch archive if present in the workspace. Map the ten screens: Main Dashboard, Narrow Mode Plan Overlay, Approval Modal, Planning Decision, Cost Explorer, Execution Overlay, Help Overlay, Session Recovery, Empty State and Mobile/Narrow Variant. Identify visible actions and open questions. Do not infer hidden behaviour from a mock-up.

Validate the proposed desktop architecture and assess:

- Tauri 2 process and sidecar lifecycle.
- React feature architecture and state ownership.
- JSON-RPC over stdio versus alternatives.
- PTY and terminal lifecycle.
- Workspace/filesystem ownership and external file-change reconciliation.
- Monaco LSP client compatibility.
- DAP client and adapter compatibility.
- Git CLI integration.
- macOS, Windows and Linux packaging/security differences.

Create/update:

- `docs/architecture/system-architecture.md`
- `docs/architecture/existing-codebase-audit.md`
- `docs/architecture/desktop-process-architecture.md`
- `docs/architecture/ipc-protocol.md`
- `docs/architecture/frontend-architecture.md`
- `docs/architecture/desktop-services.md`
- `docs/architecture/lsp-dap-architecture.md`
- `docs/architecture/security-model.md`
- `docs/architecture/stitch-ui-mapping.md`
- `docs/architecture/implementation-roadmap.md`

Create ADRs for material decisions. Use statuses Proposed, Accepted, Rejected, Superseded or Deprecated. Do not mark a recommendation Accepted without owner agreement.

## Step 6 — Produce Phase 1–7 backlog

Break future phases into dependency-ordered, independently reviewable GitHub issues. Each issue must have:

- Clear objective and scope.
- Dependencies.
- Testable acceptance criteria.
- Test strategy.
- Priority, size and platform.
- Risks and documentation impact.

Do not create vague umbrella tasks where several independently verifiable tasks are required. Avoid premature detailed issue creation for work whose design is still unknown.

## Step 7 — Update status and verify

Update `docs/project/STATUS.md` and append a session entry to `docs/project/SESSION_LOG.md`.

Verify:

- All files exist and render as valid Markdown/YAML.
- Issue templates are valid GitHub issue forms.
- No duplicate project, issue, label or template was created.
- Every created issue is in the Project.
- Project fields and views are correct.
- Dependencies are represented accurately.
- Status is consistent between GitHub and `STATUS.md`.
- Production application code is unchanged.

## Final report

Report:

1. Repository identity, branch, working tree and audited commit.
2. GitHub Project URL and actual field/view configuration.
3. Labels and issues created/reused, with URLs and numbers.
4. Files created/updated.
5. Verified architecture findings and source references.
6. Test commands and exact results, including pre-existing failures.
7. Open decisions and blockers.
8. Phase 0 completion status and reasons.
9. Highest-priority next Ready issue.

Never claim GitHub operations or tests succeeded unless you verified the resulting state. Never mark Phase 0 Done or start Phase 1 implementation without owner review.
