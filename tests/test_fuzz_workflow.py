"""Checks .github/workflows/fuzz.yml without requiring PyYAML."""

import re
from pathlib import Path

ROOT = Path(__file__).parents[1]
WORKFLOW = ROOT / ".github" / "workflows" / "fuzz.yml"
EXPECTED_TARGETS = [
    ("./internal/richtext", "FuzzWriteIsSafe"),
    ("./internal/richtext", "FuzzReadAnyHTML"),
    ("./internal/richtext", "FuzzReadThenWriteKeepsWords"),
    ("./internal/tools", "FuzzParseClosingTaskRefs"),
]
EXPECTED_ARTIFACT_PATHS = [
    "internal/richtext/testdata/fuzz/",
    "internal/tools/testdata/fuzz/",
]
EXPECTED_USES = [
    "actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1",
    "actions/setup-go@d8cbb8045d7f43706b9177cceb36c1f91a6644d5",
    "actions/upload-artifact@cf430e030ddbb5b0abf93d22962f4752f3646cd9",
]
PINNED_USES_RE = re.compile(r"^[^@\s]+@[0-9a-f]{40}$")
RUN_HEADER_RE = re.compile(r"^(\s*(?:-\s+)?)run:\s*(.*)$")
BLOCK_SCALAR_RE = re.compile(r"^[|>][+-]?\d*(?:\s+#.*)?$")
USES_RE = re.compile(r"^\s*(?:-\s+)?uses:\s*([^\s#]+)", re.MULTILINE)
GO_FUZZ_RE = re.compile(r"^func (Fuzz\w+)\(f \*testing\.F\)", re.MULTILINE)
WF_FUZZ_RE = re.compile(
    r"go test -run '\^\$' -fuzz '\^([A-Za-z0-9_]+)\$' -fuzztime 30s "
    r"(\./internal/[a-z0-9_]+) \|\| status=1"
)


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
    assert triggers == ["schedule", "workflow_dispatch"]
    assert re.search(r"^\s+-\s+cron:\s*'[^']+'$", "\n".join(on_lines), re.MULTILINE)

    concurrency = "\n".join(_top_level_section(text, "concurrency"))
    assert "github.run_id" in concurrency
    assert "cancel-in-progress: false" in concurrency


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

    assert "persist-credentials: false" in text
    assert "go-version-file: go.mod" in text
    assert "cache: false" in text
    assert "GOTOOLCHAIN: local" in text
    assert "GOFLAGS: -mod=readonly" in text


def test_fuzz_targets_and_failure_upload():
    text = WORKFLOW.read_text(encoding="utf-8")
    blocks = _run_blocks(text)
    assert len(blocks) == 1
    script = blocks[0]
    for block in blocks:
        assert "${{" not in block

    workflow_targets = [
        (pkg, target) for target, pkg in WF_FUZZ_RE.findall(script)
    ]
    assert workflow_targets == EXPECTED_TARGETS
    for pkg, target in workflow_targets:
        pkg_dir = ROOT / pkg.removeprefix("./")
        go_targets: set[str] = set()
        for test_file in sorted(pkg_dir.glob("*_test.go")):
            go_targets.update(
                GO_FUZZ_RE.findall(test_file.read_text(encoding="utf-8"))
            )
        assert target in go_targets, f"missing fuzz target {target} in {pkg}"
    assert "status=0" in script
    assert 'exit "$status"' in script

    upload_step = text.split("- name: Upload failing fuzz inputs", 1)[1]
    assert "if: failure()" in upload_step
    assert f"uses: {EXPECTED_USES[2]}" in upload_step
    for artifact_path in EXPECTED_ARTIFACT_PATHS:
        assert f"\n            {artifact_path}" in upload_step
    assert "if-no-files-found: warn" in upload_step
    assert "retention-days: 14" in upload_step
