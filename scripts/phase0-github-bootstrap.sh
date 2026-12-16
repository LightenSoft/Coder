#!/usr/bin/env bash
# Idempotent GitHub tracking bootstrap for Coder Phase 0.
# Run from the actual repository root after reviewing docs/project/GITHUB_SETUP.md.
set -Eeuo pipefail

PROJECT_TITLE="Coder IDE — Development Tracker"
EXPECTED_REPO="Ubpat16/Coder"
DRY_RUN="${DRY_RUN:-0}"
ROOT="$(git rev-parse --show-toplevel 2>/dev/null)" || {
  echo "ERROR: run this script from inside the Coder Git repository." >&2
  exit 1
}
cd "$ROOT"

for cmd in git gh python3; do
  command -v "$cmd" >/dev/null 2>&1 || {
    echo "ERROR: required command not found: $cmd" >&2
    exit 1
  }
done

# Parent/child issue and blocker operations require GitHub CLI v2.94.0 or later.
GH_VERSION="$(gh --version | python3 -c 'import re,sys; m=re.search(r"gh version (\d+)\.(\d+)\.(\d+)", sys.stdin.read()); print(".".join(m.groups()) if m else "")')"
if [[ -z "$GH_VERSION" ]] || ! python3 - "$GH_VERSION" <<'PYGHVER'
import sys
parts=tuple(int(x) for x in sys.argv[1].split('.'))
raise SystemExit(0 if parts >= (2,94,0) else 1)
PYGHVER
then
  echo "ERROR: GitHub CLI v2.94.0 or later is required (found: ${GH_VERSION:-unknown}). Upgrade with 'gh upgrade' and retry." >&2
  exit 1
fi

normalize_github_remote() {
  local url="${1%/}"
  url="${url%.git}"
  case "$url" in
    https://github.com/*) url="${url#https://github.com/}" ;;
    ssh://git@github.com/*) url="${url#ssh://git@github.com/}" ;;
    git@github.com:*) url="${url#git@github.com:}" ;;
    *) return 1 ;;
  esac
  printf '%s' "$url" | tr '[:upper:]' '[:lower:]'
}

MATCHING_REMOTE=""
MATCHING_REMOTE_URL=""
while IFS= read -r remote_name; do
  remote_url="$(git remote get-url "$remote_name" 2>/dev/null || true)"
  normalized_url="$(normalize_github_remote "$remote_url" 2>/dev/null || true)"
  if [[ "$normalized_url" == "ubpat16/coder" ]]; then
    MATCHING_REMOTE="$remote_name"
    MATCHING_REMOTE_URL="$remote_url"
    break
  fi
done < <(git remote)

if [[ -z "$MATCHING_REMOTE" ]]; then
  echo "ERROR: no Git remote points to https://github.com/Ubpat16/Coder.git." >&2
  echo "Configured remotes:" >&2
  git remote -v >&2
  exit 1
fi

gh auth status >/dev/null 2>&1 || {
  echo "ERROR: GitHub CLI is not authenticated. Run 'gh auth login'." >&2
  exit 1
}

REPO_JSON="$(gh repo view "$EXPECTED_REPO" --json nameWithOwner,defaultBranchRef)"
REPO="$(printf '%s' "$REPO_JSON" | python3 -c 'import json,sys; print(json.load(sys.stdin)["nameWithOwner"])')"
OWNER="${REPO%%/*}"
REPO_NAME="${REPO#*/}"
if [[ "$REPO" != "$EXPECTED_REPO" ]]; then
  echo "ERROR: resolved repository is '$REPO', expected '$EXPECTED_REPO'. Refusing to create tracking resources in the wrong repository." >&2
  exit 1
fi

printf 'Repository: %s\n' "$REPO"
printf 'Git remote: %s (%s)\n' "$MATCHING_REMOTE" "$MATCHING_REMOTE_URL"
printf 'Project: %s\n' "$PROJECT_TITLE"
printf 'Working tree: '
if [[ -z "$(git status --porcelain)" ]]; then echo 'clean'; else echo 'has existing changes (left untouched)'; fi

if [[ "$DRY_RUN" == "1" ]]; then
  cat <<PLAN

DRY RUN — no remote changes will be made.
The actual run will:
  1. Create missing labels (area:*, type:*, needs-triage).
  2. Reuse or create the GitHub Project '$PROJECT_TITLE' under '$OWNER'.
  3. Link the Project to '$REPO'.
  4. Create missing Project fields (Status if absent, Phase, Priority, Size, Platform).
  5. Create/reuse the Phase 0 parent and P0-00..P0-09 issues.
  6. Add issues to the Project, set Phase/Priority/Size/Platform and connect dependencies.

It will not create the six saved views or configure the repository's auto-add workflow;
those require UI verification and are documented in docs/project/GITHUB_SETUP.md.
No issue is assigned to a person. No issue is automatically marked Done.
PLAN
  exit 0
fi

# Check Project scope before creating any repository labels, avoiding a partial bootstrap.
if ! PROJECTS_JSON="$(gh project list --owner "$OWNER" --limit 100 --format json 2>/dev/null)"; then
  echo "ERROR: GitHub Projects access is unavailable. Run 'gh auth refresh -s project' and retry." >&2
  exit 1
fi

# Labels are created only when missing.
LABELS=(
  "area:architecture" "area:backend" "area:desktop" "area:frontend"
  "area:editor" "area:agent" "area:terminal" "area:debugger" "area:git"
  "area:security" "area:release" "area:docs" "area:lsp"
  "type:feature" "type:bug" "type:architecture" "type:research"
  "type:documentation" "type:chore" "type:testing" "needs-triage"
)
EXISTING_LABELS="$(gh label list --repo "$REPO" --limit 1000 --json name)"
MISSING_LABELS="$(printf '%s' "$EXISTING_LABELS" | python3 -c '
import json,sys
existing={x["name"] for x in json.load(sys.stdin)}
expected=sys.argv[1:]
for name in expected:
    if name not in existing: print(name)
' "${LABELS[@]}")"
while IFS= read -r label; do
  [[ -z "$label" ]] && continue
  echo "Creating label: $label"
  gh label create "$label" --repo "$REPO" --description "Coder IDE project tracking classification" >/dev/null
done <<< "$MISSING_LABELS"

# Reuse the project by exact title, otherwise create it.
PROJECT_NUMBER="$(printf '%s' "$PROJECTS_JSON" | python3 -c '
import json,sys
wanted=sys.argv[1]
data=json.load(sys.stdin)
def walk(x):
    if isinstance(x,dict):
        if x.get("title")==wanted and x.get("number") is not None:
            print(x["number"]); raise SystemExit(0)
        for v in x.values(): walk(v)
    elif isinstance(x,list):
        for v in x: walk(v)
walk(data)
' "$PROJECT_TITLE" || true)"
if [[ -z "$PROJECT_NUMBER" ]]; then
  echo "Creating GitHub Project: $PROJECT_TITLE"
  gh project create --owner "$OWNER" --title "$PROJECT_TITLE" --format json >/dev/null
  PROJECTS_JSON="$(gh project list --owner "$OWNER" --limit 100 --format json)"
  PROJECT_NUMBER="$(printf '%s' "$PROJECTS_JSON" | python3 -c '
import json,sys
wanted=sys.argv[1]; data=json.load(sys.stdin)
def walk(x):
    if isinstance(x,dict):
        if x.get("title")==wanted and x.get("number") is not None:
            print(x["number"]); raise SystemExit(0)
        for v in x.values(): walk(v)
    elif isinstance(x,list):
        for v in x: walk(v)
walk(data)
' "$PROJECT_TITLE" || true)"
fi
[[ -n "$PROJECT_NUMBER" ]] || { echo "ERROR: could not resolve project number after creation." >&2; exit 1; }
echo "Project number: $PROJECT_NUMBER"

# Linking an already-linked project can return an error; leave it linked and continue.
if ! gh project link "$PROJECT_NUMBER" --owner "$OWNER" --repo "$REPO_NAME" >/dev/null 2>&1; then
  echo "NOTE: project link command did not report success; verify the repository link in GitHub UI."
fi

# Inspect field names and create only missing fields. Existing option values are not overwritten.
get_fields() { gh project field-list "$PROJECT_NUMBER" --owner "$OWNER" --limit 100 --format json; }
field_exists() {
  printf '%s' "$1" | python3 -c '
import json,sys
wanted=sys.argv[1]; data=json.load(sys.stdin)
def walk(x):
    if isinstance(x,dict):
        if x.get("name")==wanted: raise SystemExit(0)
        for v in x.values(): walk(v)
    elif isinstance(x,list):
        for v in x: walk(v)
walk(data)
sys.exit(1)
' "$2"
}
ensure_field() {
  local fields="$1" name="$2" options="$3"
  if field_exists "$fields" "$name"; then
    echo "Project field exists: $name (options require verification)"
  else
    echo "Creating Project field: $name"
    gh project field-create "$PROJECT_NUMBER" --owner "$OWNER" --name "$name" --data-type SINGLE_SELECT --single-select-options "$options" >/dev/null
  fi
}
FIELDS_JSON="$(get_fields)"
ensure_field "$FIELDS_JSON" "Status" "Backlog,Ready,In Progress,In Review,Blocked,Done"
FIELDS_JSON="$(get_fields)"
ensure_field "$FIELDS_JSON" "Phase" "Phase 0 — Architecture Audit,Phase 1 — Desktop Foundation,Phase 2 — Workspace and Editor,Phase 3 — Go Engine Integration,Phase 4 — Agent Experience,Phase 5 — Terminal and Git,Phase 6 — LSP and Debugging,Phase 7 — Production Readiness"
FIELDS_JSON="$(get_fields)"
ensure_field "$FIELDS_JSON" "Priority" "P0 — Critical,P1 — High,P2 — Medium,P3 — Low"
FIELDS_JSON="$(get_fields)"
ensure_field "$FIELDS_JSON" "Size" "XS,S,M,L,XL"
FIELDS_JSON="$(get_fields)"
ensure_field "$FIELDS_JSON" "Platform" "Cross-platform,macOS,Windows,Linux,N/A"

# Cache existing issues once; update this JSON cache when the script creates an issue.
ISSUES_JSON="$(gh issue list --repo "$REPO" --state all --limit 1000 --json number,title,url)"
ISSUE_RESULT=""
find_issue_number() {
  local title="$1"
  printf '%s' "$ISSUES_JSON" | python3 -c '
import json,sys
wanted=sys.argv[1]
for issue in json.load(sys.stdin):
    if issue.get("title")==wanted:
        print(issue["number"]); break
' "$title"
}
create_or_reuse_issue() {
  local file="$1" parent_num="${2:-}" title number url label
  local -a label_args
  label_args=()
  for label in "${@:3}"; do label_args+=(--label "$label"); done
  url=""
  title="$(sed -n '1s/^# //p' "$file")"
  [[ -n "$title" ]] || { echo "ERROR: missing H1 title in $file" >&2; exit 1; }
  number="$(find_issue_number "$title")"
  if [[ -z "$number" ]]; then
    echo "Creating issue: $title" >&2
    if [[ -n "$parent_num" ]]; then
      url="$(gh issue create --repo "$REPO" --title "$title" --body-file "$file" \
        "${label_args[@]}" --project "$PROJECT_TITLE" --parent "$parent_num")"
    else
      url="$(gh issue create --repo "$REPO" --title "$title" --body-file "$file" \
        "${label_args[@]}" --project "$PROJECT_TITLE")"
    fi
    number="${url##*/}"
    # Keep the in-memory issue index current for the remaining items in this run.
    ISSUES_JSON="$(printf '%s' "$ISSUES_JSON" | python3 -c '
import json,sys
items=json.load(sys.stdin)
items.append({"number":int(sys.argv[1]),"title":sys.argv[2],"url":sys.argv[3]})
print(json.dumps(items))
' "$number" "$title" "$url")"
  else
    echo "Reusing issue #$number: $title" >&2
    edit_args=(--add-project "$PROJECT_TITLE")
    for label in "${@:3}"; do edit_args+=(--add-label "$label"); done
    gh issue edit "$number" --repo "$REPO" "${edit_args[@]}" >/dev/null
    if [[ -n "$parent_num" ]]; then gh issue edit "$number" --repo "$REPO" --parent "$parent_num" >/dev/null; fi
  fi
  [[ "$number" =~ ^[0-9]+$ ]] || { echo "ERROR: unable to resolve issue number for '$title' (result: $url)" >&2; exit 1; }
  ISSUE_RESULT="$number"
}

create_or_reuse_issue docs/project/issues/PARENT.md "" type:architecture area:architecture area:docs
PARENT_NUMBER="$ISSUE_RESULT"
echo "Phase 0 parent issue: #$PARENT_NUMBER"

KEYS=(P0-00 P0-01 P0-02 P0-03 P0-04 P0-05 P0-06 P0-07 P0-08 P0-09)
PRIORITIES=("P0 — Critical" "P1 — High" "P1 — High" "P1 — High" "P1 — High" "P1 — High" "P1 — High" "P1 — High" "P1 — High" "P1 — High")
SIZES=(M M L L M L L L L L)
AREA_LABELS=(
  "architecture" "architecture" "backend agent" "backend security" "frontend"
  "desktop frontend" "desktop backend" "lsp terminal debugger git" "security desktop" "architecture"
)
TYPES=(chore research architecture architecture documentation architecture architecture research architecture documentation)
NUMBERS=()

for i in "${!KEYS[@]}"; do
  key="${KEYS[$i]}"
  issue_labels=("type:${TYPES[$i]}")
  for area in ${AREA_LABELS[$i]}; do issue_labels+=("area:$area"); done
  issue_labels+=(area:docs)
  create_or_reuse_issue "docs/project/issues/$key.md" "$PARENT_NUMBER" "${issue_labels[@]}"
  number="$ISSUE_RESULT"
  NUMBERS+=("$number")
  url="https://github.com/$REPO/issues/$number"
  for pair in \
    "Phase|Phase 0 — Architecture Audit" \
    "Priority|${PRIORITIES[$i]}" \
    "Size|${SIZES[$i]}" \
    "Platform|N/A"; do
    field="${pair%%|*}"; value="${pair#*|}"
    gh project item-edit "$PROJECT_NUMBER" --owner "$OWNER" --url "$url" --field "$field" --value "$value" >/dev/null
  done
done

# Add dependency edges after all issue numbers are known. Repeating this bootstrap is safe.
blockers=(
  ""                    # P0-00
  ""                    # P0-01
  "1"                   # P0-02 blocked by P0-01
  "1"                   # P0-03 blocked by P0-01
  ""                    # P0-04
  "1 2"                 # P0-05 blocked by P0-01, P0-02
  "2 3 5"               # P0-06 blocked by P0-02, P0-03, P0-05
  "1 5"                 # P0-07 blocked by P0-01, P0-05
  "2 3 5 6 7"           # P0-08 blocked by P0-02,03,05,06,07
  "0 1 2 3 4 5 6 7 8"   # P0-09 blocked by P0-00..P0-08
)
issue_has_blocker() {
  local issue_number="$1" blocker_number="$2" data
  data="$(gh issue view "$issue_number" --repo "$REPO" --json blockedBy)"
  printf '%s' "$data" | python3 -c '
import json,sys
wanted=int(sys.argv[1]); data=json.load(sys.stdin)
items=data.get("blockedBy") or []
# Newer gh versions serialize connection data as {"nodes": [...], "totalCount": n};
# tolerate a flat array as well for forward/backward CLI compatibility.
if isinstance(items,dict):
    items=items.get("nodes") or []
for item in items:
    if isinstance(item,dict) and item.get("number")==wanted:
        raise SystemExit(0)
raise SystemExit(1)
' "$blocker_number"
}

for i in "${!KEYS[@]}"; do
  issue_number="${NUMBERS[$i]}"
  deps="${blockers[$i]}"
  if [[ -n "$deps" ]]; then
    args=()
    for index in $deps; do
      blocker_number="${NUMBERS[$index]}"
      if ! issue_has_blocker "$issue_number" "$blocker_number"; then
        args+=(--add-blocked-by "$blocker_number")
      fi
    done
    if [[ "${#args[@]}" -gt 0 ]]; then
      gh issue edit "$issue_number" --repo "$REPO" "${args[@]}" >/dev/null
    fi
  fi
done

# Ensure the parent is in the project and tagged with the Phase 0 classification.
gh issue edit "$PARENT_NUMBER" --repo "$REPO" --add-project "$PROJECT_TITLE" >/dev/null
PARENT_URL="https://github.com/$REPO/issues/$PARENT_NUMBER"
for pair in \
  "Phase|Phase 0 — Architecture Audit" \
  "Priority|P0 — Critical" \
  "Size|XL" \
  "Platform|N/A"; do
  field="${pair%%|*}"; value="${pair#*|}"
  gh project item-edit "$PROJECT_NUMBER" --owner "$OWNER" --url "$PARENT_URL" --field "$field" --value "$value" >/dev/null
done

PROJECT_VIEW_JSON="$(gh project view "$PROJECT_NUMBER" --owner "$OWNER" --format json)"
PROJECT_URL="$(printf '%s' "$PROJECT_VIEW_JSON" | python3 -c '
import json,sys
x=json.load(sys.stdin)
def find(v):
    if isinstance(v,dict):
        if v.get("number") is not None and v.get("title")==sys.argv[1] and v.get("url"):
            print(v["url"]); raise SystemExit(0)
        for y in v.values(): find(y)
    elif isinstance(v,list):
        for y in v: find(y)
find(x)
' "$PROJECT_TITLE" || true)"
if [[ -z "$PROJECT_URL" ]]; then PROJECT_URL="not returned by CLI; inspect with gh project view $PROJECT_NUMBER --owner $OWNER"; fi
# Verify that issue, field and item endpoints are readable after the writes.
gh project field-list "$PROJECT_NUMBER" --owner "$OWNER" --limit 100 --format json >/dev/null
gh project item-list "$PROJECT_NUMBER" --owner "$OWNER" --limit 1000 --format json >/dev/null
gh issue list --repo "$REPO" --state all --limit 1000 --json number,title,url >/dev/null
cat <<SUMMARY

Bootstrap commands completed.
Repository: $REPO
Project: $PROJECT_URL
Parent issue: $PARENT_URL
Child issue numbers: ${NUMBERS[*]}

MANUAL VERIFICATION STILL REQUIRED:
- Confirm field options, especially the built-in Status options, in the Project UI.
- Create/verify Development Board, Roadmap, Phase 0, Blockers, My Work and Backlog views.
- Configure and verify an auto-add workflow for new repository issues if desired.
- Inspect the project and all issue dependencies before treating P0-00 as Done.

No user was assigned and no issue was automatically closed.
SUMMARY
