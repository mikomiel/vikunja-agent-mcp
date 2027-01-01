# CLI subcommands

Without a subcommand, `vikunja-agent-mcp` serves MCP over stdio (or HTTP when `VIKUNJA_MCP_TRANSPORT=http`). `--version` prints the version and `-h`/`--help` lists the available options and subcommands.

Environment variables, the TOML board file, and account settings are documented in [Configuration](configuration.md).

## `check-config`

```sh
vikunja-agent-mcp check-config
```

Validates the environment variables, `VIKUNJA_MCP_CONFIG` board file, `VIKUNJA_CA_FILE` PEM certificates, `VIKUNJA_HEADERS` or `VIKUNJA_HEADERS_FILE`, and every active token file that server startup loads (when `VIKUNJA_MCP_PINNED_ACTOR` is set, other actors' token files are skipped; when `[actors]` is configured, `VIKUNJA_TOKEN_FILE` is unused). It does not bind a port, start an MCP transport, or make any network calls, so it runs cleanly under `--read-only --cap-drop=ALL --network none`. Token values and header values are never printed. When the token variable of an active actor is not set, or holds only a `${...}` placeholder that was not filled in, a warning goes to stderr and the exit code stays `0`, so a configuration can be checked without a secret. When `labels.allowed` lacks a label that the server attaches itself, a warning goes to stderr and the exit code stays `0` ([configuration](configuration.md#config-file)).

| Exit code | Meaning |
|---|---|
| `0` | Configuration is valid (prints a short OK line to stdout), or `-h`/`--help` was requested |
| `1` | Failed to write output |
| `2` | Invalid flags, unexpected arguments, invalid configuration, or unusable token file (diagnostic on stderr) |

## `check-update [--json]`

```sh
vikunja-agent-mcp check-update
vikunja-agent-mcp check-update --json
```

On-demand only: it is never called during MCP server startup or tool calls. It queries `https://api.github.com/repos/mikomiel/vikunja-agent-mcp/releases/latest` over TLS 1.2+ with a 10-second timeout, refuses redirects, enforces a 1 MiB response limit, and validates both the semver tag (`vMAJOR.MINOR.PATCH`) and that `html_url` (when non-empty) equals the canonical release tag URL (`https://github.com/mikomiel/vikunja-agent-mcp/releases/tag/vMAJOR.MINOR.PATCH`).

Non-semver or `dev` builds report `status: "dev_build"` with `update_available: false`. With `--json`, stdout receives a single deterministic JSON line containing `current_version`, `latest_version`, `status`, `update_available`, `release_url`, `install_method`, and `update_command`.

`install_method` is inferred read-only from the executable path (and container marker files `/.dockerenv` or `/run/.containerenv` when no package-manager path matches): `container`, `uv_tool`, `pipx`, `claude_plugin` (`/.claude/plugins/` or `uv` cache `archive-v0` paths; `uv_tool` is checked first so persistent installs are not misclassified), `homebrew`, `nix`, or `standalone`. On Windows, uv and pipx copy the program to a directory such as `%USERPROFILE%\.local\bin`. A program there counts as `uv_tool` or `pipx` when that tool has an environment for `vikunja-agent-mcp`. When both have one, the method is `standalone` and `update_command` names both commands.

On Windows, close every client that uses the server before you run the update: Windows does not replace a program that is running.

| Exit code | Meaning |
|---|---|
| `0` | Update check succeeded, or `-h`/`--help` was requested |
| `1` | Network, HTTP, TLS, redirect, parse, oversize, or output write error (diagnostic on stderr) |
| `2` | Invalid flags or unexpected arguments (diagnostic on stderr) |

## `close`

```sh
vikunja-agent-mcp close --pr owner/repo#42 --from-body-file "$RUNNER_TEMP/pr-body.md" --json
vikunja-agent-mcp close --pr owner/repo#42 --from-body-env PR_BODY
vikunja-agent-mcp close --pr owner/repo#42 --task DEMO-12 --task DEMO-13 --comment "Shipped in release"
```

Closes (or moves to `closing.review_lane`) Vikunja tasks referenced by a merged pull request from CI. It reads the same environment variables and optional `VIKUNJA_MCP_CONFIG` board file as the MCP server, refuses `VIKUNJA_MCP_READ_ONLY=true`, and uses the same `[closing]` and `[pull_requests]` rules.

| Flag | Description |
|---|---|
| `--pr` | Required merged pull request reference (`owner/repo#7` or pull request URL), validated against `[pull_requests].repositories` when set |
| `--task` | Task reference such as `DEMO-12` or numeric ID (repeatable; may be combined with one body source) |
| `--from-body-env` | Name of an environment variable holding the pull request body (must be set; may be empty; mutually exclusive with `--from-body-file`) |
| `--from-body-file` | Path to a file holding the pull request body, UTF-8, capped at 256 KiB (mutually exclusive with `--from-body-env`) |
| `--comment` | Optional closing comment or bug resolution summary (claim/release record formats are refused) |
| `--actor` | Actor name from `[actors]` when more than one actor is configured (must not be blank when passed) |
| `--force` | Close non-bug tasks even when open subtasks remain; does not bypass `closing.require_checklist`, `closing.review_lane`, or open subtasks on bugs |
| `--json` | Emit a single deterministic JSON line to stdout |

At least one task source (`--task`, `--from-body-env`, or `--from-body-file`) is required. An unset `--from-body-env` variable exits `2` before making any API calls; a set-but-empty variable is treated as a body with no closing references. When a body source contains no closing task references, `close` exits `0` with `"note": "no closing task references found"` and makes no API calls.

### Body parsing

The body is read as Markdown in Go, without a shell. Only lines that a reader of the rendered body sees can close a task:

- Matches lines of a paragraph, a heading or an item of a bulleted list that start with one of `Closes`, `Close`, `Closed`, `Fixes`, `Fix`, or `Fixed` (case-insensitive, optional `:`), followed by one or more prefixed task references (`[A-Za-z][A-Za-z0-9]*-[0-9]{1,18}`) separated by commas, whitespace, or `and` (an optional trailing `.` at end of line is allowed).
- Deduplicates references case-insensitively while preserving first-seen spelling and order.
- Ignores code, HTML comments (after a `<!--` without an end, the whole rest of the body), quotations, footnotes, numbered lists, task list items (`- [ ]`), struck text, and what stands inside a link, bold or italic text, or an HTML element such as `<details>`. Each line end of the body starts a new line, as on GitHub and Forgejo, but not between raw HTML tags. A row of a table counts like a line of a paragraph. A tag without an end, such as `<b>` in a sentence, can hide the lines after it: put it in backticks, or name the task with `--task`.
- Refuses a body with more than 20 different references, or with too many lists, quotations or HTML elements inside each other (a line with more than 100 list or quotation marks, or about 500 open elements), or with too many repeated links or footnotes (more than 2 MiB of HTML), or one that takes more than 3 seconds or 256 MiB of memory to read, such as one with tens of thousands of open brackets: `close` exits `2` before it calls Vikunja. Name the tasks with `--task` instead.
- Rejects bare GitHub issue references such as `#12` and multi-hyphen identifiers such as `CVE-2026-1234` or `foo-bar-12`.

### Idempotency and closing rules

- Tasks that are not visible to the CI account (`not_found`, `out_of_scope`, or HTTP `404`/`403` on task-read routes `GET /tasks/{id}` and `GET /projects/{id}/tasks/by-index/{index}`) and tasks that are already closed (`done: true`) report `not_visible` or `already_closed`, write nothing, and do not fail the command. HTTP `404`/`403` on project/view listing or write routes still fails with exit code `1`, and so does a `403` that is not in the form of a Vikunja error, because a proxy in front of Vikunja can have sent it.
- Before writing, `close` reads the full comment history and fails closed if any page is incomplete or changes mid-read.
- Existing `PR: owner/repo#N` entries (and `PR: <url>` entries matching the pull request URL syntax) are matched against plain text extracted from comment HTML with strict token boundaries so `PR: owner/repo#70` and `PR: owner/repo#7-extra` do not match `owner/repo#7`. Written `PR:` lines are appended as HTML after Markdown rendering so names such as `owner/_repo_#7` round-trip intact even after unclosed code fences or fallback rendering.
- When the PR is already recorded in comments:
  - Repeating tasks (`repeat_after > 0` or monthly `repeat_mode`) report `already_recorded` and make no write, preventing reruns from advancing the schedule twice.
  - Tasks already in `closing.review_lane` report `already_recorded` and make no write.
  - Otherwise `close` completes the pending `done=true` or review-lane move without posting a second comment.
- Bugs (tasks carrying `[labels].bug`, default `bug`) record `Resolved (fixed): <reason>\nPR: <pr>` (default reason: `Closed by merged pull request.`) and always refuse open subtasks even with `--force`.
- Non-bug tasks record `PR: <pr>` (preceded by `--comment` when non-empty).
- `closing.require_checklist` refuses tasks with unchecked checklist items before any write.
- `closing.review_lane` moves tasks to the configured review lane without setting `done=true`.

### Minimal CI bot token permissions

Use a dedicated bot account shared only with the target project(s) and create an API token with only these `GET /api/v1/routes` permissions:

| Group | Permissions |
|---|---|
| `projects` | `read_all` (or `read_one` when `VIKUNJA_MCP_PINNED_PROJECT` is a numeric project ID, which works with `tasks_by_index` for identifiers such as `DEMO-12` as well as numeric task IDs; unpinned numeric task IDs call no `projects.*` route), `tasks_by_index` (when referencing identifiers such as `DEMO-12`) |
| `tasks` | `read_one`, `update` (omit `update` if every project uses `closing.review_lane`) |
| `tasks_comments` | `create`, `read_all` |

When `closing.review_lane` is configured, add:

| Group | Permissions |
|---|---|
| `projects` | `views_buckets_tasks`, `views_buckets_tasks_update` |
| `projects_views` | `read_all` |

`close` does not require `other.user`, `labels.*`, `tasks.create`, `tasks.delete`, `tasks_labels.*`, `tasks_assignees.*`, `tasks_relations.*`, or `projects.users_search`. (`projects_views.read_all` is also needed if a project has multiple kanban views.)

### Exit codes and JSON output

| Exit code | Meaning |
|---|---|
| `0` | All referenced tasks succeeded (`closed`, `moved_to_review`, `already_closed`, `already_recorded`, or `not_visible`), no closing references were found, or `-h`/`--help` was requested |
| `1` | One or more tasks failed (including `[closing]` refusals or API/comment-read errors), or writing stdout failed |
| `2` | Invalid flags, unexpected arguments, missing `--pr` or task source, blank `--actor`, unset `--from-body-env` variable, unreadable, oversized or non-UTF-8 `--from-body-file`, a body with more than 20 references, too many levels or repeated links, or one that takes too much time or memory to read, `VIKUNJA_MCP_READ_ONLY=true`, or invalid config/actor/token setup |

With `--json`, stdout receives one deterministic JSON line with top-level keys `ok` (boolean), `pr` (normalized `owner/repo#N`), `tasks` (array of per-task outcomes with `ref`, `identifier`, `task_id`, `kind`, `status`, `changed`, `done`, `comment_id`, `message`, `note`, `error`), and optional `note`. Loaded token values are redacted as `[token]` from messages, notes, errors, and stderr diagnostics.

### GitHub Actions example

Trigger on `push` to `main` (never `pull_request_target`) so untrusted fork pull requests cannot execute with the Vikunja token. Pass the PR reference and body strictly through environment variables or a temporary file—never interpolate `${{ ... }}` expressions directly inside `run:`.

**In a public repository, a stranger can write the pull request body.** After a normal merge, `Closes DEMO-1` in that body closes DEMO-1. Before you merge, read the source of the body and not only the rendered view: open it with **Edit**, or run `gh pr view 42 --json body --jq .body`. The author can still edit it until the job has read it. Limit what the job can reach:

- Use a bot that sees only one project, and set `VIKUNJA_MCP_PINNED_PROJECT` to that project. A reference to a task in another project then reports `not_visible` and changes nothing. A task in that one project can still be closed.
- Prefer [`closing.review_lane`](configuration.md#closing-rules) in a public repository, so that a person confirms each task. The job then moves a task to that lane and does not close it.

```yaml
name: Close Vikunja tasks

on:
  push:
    branches: [main]

permissions:
  contents: read
  pull-requests: read

jobs:
  close-tasks:
    runs-on: ubuntu-latest
    steps:
      - name: Fetch merged pull request
        id: pr
        env:
          GH_TOKEN: ${{ github.token }}
          GH_REPO: ${{ github.repository }}
          COMMIT_SHA: ${{ github.sha }}
        run: |
          set -euo pipefail
          response="$(gh api "repos/${GH_REPO}/commits/${COMMIT_SHA}/pulls")"
          pr_json="$(printf '%s' "$response" | jq -c 'map(select(.merged_at != null and .base.ref == env.GITHUB_REF_NAME)) | .[0] // empty')"
          if [ -z "$pr_json" ]; then
            echo "found=false" >> "$GITHUB_OUTPUT"
            exit 0
          fi
          number="$(printf '%s' "$pr_json" | jq -r '.number')"
          printf '%s' "$pr_json" | jq -r '.body // ""' > "$RUNNER_TEMP/pr-body.md"
          echo "found=true" >> "$GITHUB_OUTPUT"
          echo "number=${number}" >> "$GITHUB_OUTPUT"

      - name: Close referenced Vikunja tasks
        if: steps.pr.outputs.found == 'true'
        env:
          VIKUNJA_URL: ${{ vars.VIKUNJA_URL }}
          VIKUNJA_TOKEN: ${{ secrets.VIKUNJA_CI_TOKEN }} # Of a bot that sees only this project.
          VIKUNJA_MCP_PINNED_PROJECT: DEMO
          PR_REF: ${{ github.repository }}#${{ steps.pr.outputs.number }}
        run: |
          set -euo pipefail
          vikunja-agent-mcp close \
            --pr "$PR_REF" \
            --from-body-file "$RUNNER_TEMP/pr-body.md" \
            --json
```

Install [one fixed version](../README.md#other-ways-to-install) of `vikunja-agent-mcp` (or run the pinned container image) before the final step. Set `VIKUNJA_MCP_CONFIG` as well when the repository uses `[closing]` rules or `[pull_requests].repositories`.

### Other CIs (Forgejo Actions, GitLab CI)

Use the same trust boundary: trigger on a post-merge push to the default branch (never on unmerged fork pull requests), read the merged pull/merge request number and body from the forge API, pass the reference and body strictly through environment variables or a file (never shell-interpolated), and store the least-privilege bot token in a protected CI secret available only on the default branch.

## `doctor [--actor NAME] [--json]`

```sh
vikunja-agent-mcp doctor
vikunja-agent-mcp doctor --actor NAME
vikunja-agent-mcp doctor --json
```

Runs read-only diagnostics against Vikunja using only HTTP `GET` requests. It never writes to Vikunja. With `--actor NAME`, only that actor is checked (failing with exit `2` if unknown or blocked by `VIKUNJA_MCP_PINNED_ACTOR`). With `--json`, stdout receives a single deterministic JSON line with top-level keys `ok`, `url`, `mode`, `server`, `actors`, and `not_checked`, and `headers` with the names of the [headers for a proxy](configuration.md#vikunja-behind-an-access-proxy) when some are set, and `warnings` about the configuration, which do not change `ok`, when there are some.

Checks performed:
- Unauthenticated `GET /api/v1/info` reachability and minimum supported version (`2.8.0`). Non-semver builds (such as dev builds) emit an informational note rather than failing. An `http` address that is an IP address or a name with a dot, other than loopback, also gives a note and does not fail the check, because the API token then travels in clear text. Redirects, network errors, and timeouts mark the server unreachable and skip actor API calls (while still reporting missing or unreadable tokens). HTTP `4xx`/`5xx`, unreadable, or too-large `/api/v1/info` responses record a server error and still probe actor tokens for fuller diagnostics.
- Per active actor: token presence and readability (`env` or `file`, including unusable token-file diagnostics per actor; a variable that holds only a `${...}` placeholder that was not filled in counts as missing), `GET /api/v2/token/test` validity (`valid=unknown`, or `null` in JSON, when Vikunja gave no answer about the token, for example because a proxy refused the request), and permission comparison for the active mode (`read_only`, `standard`, or `admin`). In `standard` mode, `projects.create` is reported as optional when held and never flagged as missing; in `read_only` mode it is flagged as unnecessary. Vikunja 2.8.0 does not show the permissions of a token, so there the report lists them as not checked.
- Account identity via `GET /api/v2/user` (`bot`, `regular`, or `unknown`, with `id`, `username`, and `owner_id` for bots).
- Visible projects via `GET /api/v2/projects` (reporting truncation counts when more than 1,000 projects exist without a pin), `VIKUNJA_MCP_PINNED_PROJECT` resolution, and configured board `project` resolution.

Not checked because verification would require writing to Vikunja (always listed in the report):
- Per-project write vs read-only share rights.
- Bot label edit/delete ownership.
- Write-time board rules such as `labels.allowed` and `lanes.severity_needs_bug`.

Token values, email addresses, and `user.Name` are never decoded into the account summary or printed. Loaded token values and the values of headers for a proxy are scrubbed to `[token]` in reported errors, notes, and problem messages. Without `--json`, a `?` stands for each character of a text that could control the terminal, such as an escape or a line break; the text output of `close` and the messages of `ready` on stderr do the same.

| Exit code | Meaning |
|---|---|
| `0` | All checks passed, or `-h`/`--help` was requested |
| `1` | One or more connectivity, version, token, permission, project, or board problems were found, or output failed to write |
| `2` | Invalid flags, unexpected arguments, invalid configuration, or unknown/mismatched `--actor` (diagnostic on stderr) |

## `ready [--project REF] [--actor NAME] [--bugs-only]`

```sh
vikunja-agent-mcp ready --project Demo
vikunja-agent-mcp ready --project Demo --bugs-only
```

Checks whether ready tasks or bugs exist using the same configuration loader (`VIKUNJA_URL`, `VIKUNJA_CA_FILE`, `VIKUNJA_MCP_CONFIG`, token files, actor and project pinning) and the exact same readiness rules as `vikunja_list_tasks` (`ready_only=true`) or, with `--bugs-only`, `vikunja_list_bugs` (`ready_only=true`). It only sends read-only `GET` requests, so the read-only token permissions under [Token permissions](configuration.md#token-permissions) are sufficient. Tokens are never printed.

Without `--bugs-only`, it resolves the project the same way as `vikunja_list_tasks` (`--project`, else `VIKUNJA_MCP_PINNED_PROJECT`). When neither names a project, it scans all visible projects without checking kanban lanes, even if `project` is set in `VIKUNJA_MCP_CONFIG`. With `--bugs-only`, it resolves the project the same way as `vikunja_list_bugs` (`--project`, else `project` from `VIKUNJA_MCP_CONFIG`, else `VIKUNJA_MCP_PINNED_PROJECT`, failing if none is set) and orders worst priority first.

Because readiness matches the list tools, it excludes done items, `labels.waiting`, open `blocked` relations, `lanes.in_progress`, `lanes.blocking`, `labels.assessment` on bugs, and `labels.epic` (in task mode only; bugs that are also epics stay ready, matching `vikunja_list_bugs`). It does not fetch per-task comments or inspect claim grace windows outside `lanes.in_progress`.

It writes one deterministic JSON line to stdout:

| Field | Type | Meaning |
|---|---|---|
| `count` | integer | Number of ready items seen |
| `first` | object | First ready item in list order (`id`, `identifier`, `title`, `priority`, and optional `lane`); omitted when `count` is `0` |
| `complete` | boolean | `true` only when every matching item was read cleanly without hitting the 1,000-item or 100 MiB response-size limit or seeing the list change mid-scan |
| `truncated` | boolean | `true` whenever `complete` is `false` |
| `scanned` | integer | Number of unique items inspected before finishing or failing |
| `total` | integer | Highest total reported by Vikunja; omitted if a request failed before finishing |
| `note` | string | Explains why the scan was incomplete; omitted when `complete` is `true` |

When `complete` is `false` (for example above 1,000 items or 100 MiB, on a mid-scan count change, or on an API failure), stdout still reports any partial `count`, `first`, and `scanned` alongside `complete: false`, `truncated: true`, and a non-empty `note` (stating it cannot confirm nothing is ready when `count` is `0`, that readiness is incomplete and more ready items may exist when `count > 0`, or the read/setup error), and the process exits `1`.

| Exit code | Meaning |
|---|---|
| `0` | Scan completed (`complete: true`), or `-h`/`--help` was requested |
| `1` | Scan failed or was incomplete (`complete: false`), or failed to write output (diagnostic on stderr) |
| `2` | Invalid flags, unexpected arguments, invalid configuration, invalid actor, or unusable token file (diagnostic on stderr) |

Example cron or scheduler guard (starts work only when the check completed cleanly and `count > 0`):

```sh
if out=$(vikunja-agent-mcp ready --project Demo); then
  if [ "$(printf '%s\n' "$out" | jq -r '.count')" -gt 0 ]; then
    run-worker "$out"
  fi
fi
```
