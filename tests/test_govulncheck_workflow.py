"""Checks .github/workflows/govulncheck.yml without requiring PyYAML."""

import re
from pathlib import Path

WORKFLOW = Path(__file__).parents[1] / ".github" / "workflows" / "govulncheck.yml"

EXPECTED_USES = [
    "actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1",
    "actions/setup-go@d8cbb8045d7f43706b9177cceb36c1f91a6644d5",
]
PINNED_USES_RE = re.compile(r"^[^@\s]+@[0-9a-f]{40}$")
RUN_HEADER_RE = re.compile(r"^(\s*(?:-\s+)?)run:\s*(.*)$")
BLOCK_SCALAR_RE = re.compile(r"^[|>][+-]?\d*(?:\s+#.*)?$")
USES_RE = re.compile(r"^\s*(?:-\s+)?uses:\s*([^\s#]+)", re.MULTILINE)


def _top_level_section(text: str, key: str) -> list[str]:
    lines = text.splitlines()
    result: list[str] = []
    inside = False
    for line in lines:
        if not inside:
            if line == f"{key}:":
                inside = True
            continue
        if line and not line[0].isspace() and not line.startswith("#"):
            break
        result.append(line)
    assert inside, f"missing top-level {key}: section"
    return result


def _run_blocks(text: str) -> list[str]:
    lines = text.splitlines()
    blocks: list[str] = []
    index = 0
    while index < len(lines):
        match = RUN_HEADER_RE.match(lines[index])
        if not match:
            index += 1
            continue
        indent = len(match.group(1))
        rest = match.group(2).strip()
        if BLOCK_SCALAR_RE.match(rest):
            index += 1
            body: list[str] = []
            while index < len(lines):
                nxt = lines[index]
                if nxt.strip() == "":
                    body.append(nxt)
                    index += 1
                    continue
                if len(nxt) - len(nxt.lstrip(" ")) <= indent:
                    break
                body.append(nxt)
                index += 1
            blocks.append("\n".join(body))
        else:
            blocks.append(rest)
            index += 1
    return blocks


def test_triggers_and_concurrency():
    text = WORKFLOW.read_text(encoding="utf-8")
    on_lines = _top_level_section(text, "on")
    triggers = [
        line.strip().rstrip(":")
        for line in on_lines
        if re.match(r"^  [a-z_]+:", line)
    ]
    assert triggers == ["pull_request", "schedule", "workflow_dispatch"]

    on_text = "\n".join(on_lines)
    assert "branches: [main]" in on_text
    for path in ('"**.go"', "go.mod", "go.sum", ".github/workflows/govulncheck.yml"):
        assert f"      - {path}" in on_lines
    assert re.search(r"^\s+-\s+cron:\s*'[^']+'$", on_text, re.MULTILINE)
    assert "refs/heads/main" not in text

    concurrency = "\n".join(_top_level_section(text, "concurrency"))
    assert "github.event.pull_request.number || github.run_id" in concurrency
    assert "cancel-in-progress: ${{ github.event_name == 'pull_request' }}" in concurrency


def test_permissions_and_pinned_actions():
    text = WORKFLOW.read_text(encoding="utf-8")
    permissions = [
        line.strip()
        for line in _top_level_section(text, "permissions")
        if line.strip() and not line.strip().startswith("#")
    ]
    assert permissions == ["contents: read"]

    uses = USES_RE.findall(text)
    assert uses == EXPECTED_USES
    for ref in uses:
        assert PINNED_USES_RE.match(ref), f"unpinned action: {ref}"

    assert "ref: ${{ github.event.pull_request.head.sha || github.sha }}" in text
    assert "persist-credentials: false" in text
    assert "go-version-file: go.mod" in text
    assert "cache: false" in text
    assert "GOTOOLCHAIN: local" in text
    assert "GOFLAGS: -mod=readonly" in text


def test_govulncheck_run_blocks_are_pinned_and_safe():
    text = WORKFLOW.read_text(encoding="utf-8")
    blocks = _run_blocks(text)
    assert len(blocks) == 1
    script = blocks[0]
    for block in blocks:
        assert "${{" not in block

    for flag in ("--fail", "--location", "--silent", "--show-error", "--max-time 60"):
        assert flag in script
    assert "https://vuln.go.dev/vulndb.zip" in script
    cmd = (
        "go run golang.org/x/vuln/cmd/govulncheck@v1.11.0"
        ' -db "file://$RUNNER_TEMP/vulndb" ./...'
    )
    assert cmd in script
