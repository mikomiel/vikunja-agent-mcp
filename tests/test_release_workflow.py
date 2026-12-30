"""Release workflow invariants, draft-notes rewriting, and container docs."""

import json
import os
import re
import shutil
import stat
import subprocess
import sys
import textwrap
from pathlib import Path

import pytest

ROOT = Path(__file__).parents[1]
WORKFLOW = ROOT / ".github" / "workflows" / "release.yml"
CONTAINER_DOC = ROOT / "docs" / "container.md"

IMAGE = "ghcr.io/mikomiel/vikunja-agent-mcp"
REPO = "mikomiel/vikunja-agent-mcp"
VERSION = "0.7.0"
TAG = f"v{VERSION}"
REF = f"refs/tags/{TAG}"
SHA = "1" * 40
DIGEST_A = "sha256:" + "a" * 64
DIGEST_B = "sha256:" + "b" * 64


def _job_blocks(text: str) -> dict[str, list[str]]:
    lines = text.splitlines()
    start = next(i for i, line in enumerate(lines) if line == "jobs:") + 1
    jobs: dict[str, list[str]] = {}
    current: str | None = None
    for line in lines[start:]:
        if line and not line.startswith((" ", "#")):
            break
        match = re.fullmatch(r"  ([A-Za-z0-9_-]+):", line)
        if match:
            current = match.group(1)
            jobs[current] = []
        elif current is not None:
            jobs[current].append(line)
    return jobs


def _parse_needs(job_lines: list[str]) -> list[str]:
    for idx, line in enumerate(job_lines):
        match = re.fullmatch(r"    needs:\s*(.*)", line)
        if not match:
            continue
        raw = match.group(1).strip()
        if raw.startswith("[") and raw.endswith("]"):
            return [item.strip() for item in raw[1:-1].split(",") if item.strip()]
        if raw:
            return [raw]
        items: list[str] = []
        for follow in job_lines[idx + 1 :]:
            item = re.fullmatch(r"      -\s+(\S+)", follow)
            if not item:
                break
            items.append(item.group(1))
        return items
    raise AssertionError("job has no needs key")


def _parse_permissions(job_lines: list[str]) -> dict[str, str]:
    perms: dict[str, str] = {}
    for idx, line in enumerate(job_lines):
        if line == "    permissions:":
            for follow in job_lines[idx + 1 :]:
                match = re.fullmatch(r"      ([a-z-]+):\s*(\S+)", follow)
                if not match:
                    break
                perms[match.group(1)] = match.group(2)
            return perms
    raise AssertionError("job has no permissions key")


def _extract_step_run(job_lines: list[str], step_name: str) -> str:
    in_step = False
    for idx, line in enumerate(job_lines):
        if line == f"      - name: {step_name}":
            in_step = True
            continue
        if in_step and line.startswith("      - "):
            break
        if in_step and line.startswith("        run:"):
            raw = line.split(":", 1)[1].strip()
            if raw not in {"|", "|-", ">", ">-"}:
                return raw
            body: list[str] = []
            for follow in job_lines[idx + 1 :]:
                if follow == "" or follow.startswith("          "):
                    body.append(follow)
                else:
                    break
            return textwrap.dedent("\n".join(body))
    raise AssertionError(f"step {step_name!r} has no run script")


def _extract_all_runs(text: str) -> list[str]:
    lines = text.splitlines()
    runs: list[str] = []
    idx = 0
    while idx < len(lines):
        match = re.fullmatch(r"(\s+)run:\s*(.*)", lines[idx])
        if not match:
            idx += 1
            continue
        indent = len(match.group(1))
        raw = match.group(2).strip()
        if raw not in {"|", "|-", ">", ">-"}:
            runs.append(raw)
            idx += 1
            continue
        body: list[str] = []
        idx += 1
        while idx < len(lines):
            follow = lines[idx]
            if follow == "" or len(follow) - len(follow.lstrip(" ")) > indent:
                body.append(follow)
                idx += 1
            else:
                break
        runs.append(textwrap.dedent("\n".join(body)))
    return runs


def _extract_latest_python(image_run: str) -> str:
    match = re.search(
        r"tag_latest=\"\$\(python3 - <<'PY'\n(.*?)\nPY\n\)\"",
        image_run,
        re.DOTALL,
    )
    assert match, "latest semver python snippet not found"
    return match.group(1)


def _extract_draft_notes_jq(finalize_run: str) -> str:
    match = re.search(
        r'--arg ref "\$GITHUB_REF"\s*\\\s*\n\s*\'(.*?)\'\s*<<<"\$release"',
        finalize_run,
        re.DOTALL,
    )
    assert match, "draft-notes jq filter not found"
    return match.group(1)


def _run_jq(
    jq_filter: str,
    payload: dict[str, object],
    *,
    version: str = VERSION,
    digest: str = DIGEST_A,
    ref: str = REF,
) -> dict[str, object]:
    result = subprocess.run(
        [
            "jq",
            "--arg",
            "image",
            IMAGE,
            "--arg",
            "repo",
            REPO,
            "--arg",
            "version",
            version,
            "--arg",
            "digest",
            digest,
            "--arg",
            "ref",
            ref,
            jq_filter,
        ],
        input=json.dumps(payload),
        capture_output=True,
        text=True,
        check=True,
    )
    return json.loads(result.stdout)


def _expected_block(version: str = VERSION, digest: str = DIGEST_A, ref: str = REF) -> str:
    return (
        "<!-- image-digest -->\n"
        "## Container image\n\n"
        f"- `{IMAGE}:{version}@{digest}`\n\n"
        "Verify the image attestation before running:\n\n"
        "```sh\n"
        f"gh attestation verify oci://{IMAGE}:{version}@{digest} \\\n"
        f"  --repo {REPO} \\\n"
        "  --bundle-from-oci \\\n"
        f"  --signer-workflow {REPO}/.github/workflows/release.yml \\\n"
        f"  --source-ref {ref}\n"
        "```\n"
        "<!-- /image-digest -->"
    )


def _write_gh_stub(bin_dir: Path, exit_code: int, stdout: str = "", stderr: str = "") -> Path:
    bin_dir.mkdir(exist_ok=True)
    args_log = bin_dir / "gh_args.json"
    stub = bin_dir / "gh"
    stub.write_text(
        textwrap.dedent(
            f"""\
            #!{sys.executable}
            import json
            import sys
            from pathlib import Path

            Path({str(args_log)!r}).write_text(json.dumps(sys.argv[1:]), encoding="utf-8")
            sys.stdout.write({stdout!r})
            sys.stderr.write({stderr!r})
            sys.exit({exit_code})
            """
        ),
        encoding="utf-8",
    )
    stub.chmod(stub.stat().st_mode | stat.S_IXUSR)
    return args_log


def _write_finalize_stubs(
    bin_dir: Path,
    *,
    digest_output: str = f"{DIGEST_A}\n",
    digest_rc: int = 0,
    attest_rc: int = 0,
    paginate_output: str | None = None,
    release_body: dict[str, object] | None = None,
) -> Path:
    bin_dir.mkdir(exist_ok=True)
    calls_log = bin_dir / "calls.jsonl"
    if paginate_output is None:
        paginate_output = json.dumps([{"id": 42, "tag_name": TAG}])
    if release_body is None:
        release_body = {
            "id": 42,
            "tag_name": TAG,
            "draft": True,
            "body": "## Changes\n\n- fix",
        }
    docker_stub = bin_dir / "docker"
    docker_stub.write_text(
        textwrap.dedent(
            f"""\
            #!{sys.executable}
            import json
            import sys
            from pathlib import Path

            with Path({str(calls_log)!r}).open("a", encoding="utf-8") as log:
                log.write(json.dumps({{"tool": "docker", "argv": sys.argv[1:]}}) + "\\n")
            sys.stdout.write({digest_output!r})
            sys.exit({digest_rc})
            """
        ),
        encoding="utf-8",
    )
    docker_stub.chmod(docker_stub.stat().st_mode | stat.S_IXUSR)

    gh_stub = bin_dir / "gh"
    gh_stub.write_text(
        textwrap.dedent(
            f"""\
            #!{sys.executable}
            import json
            import sys
            from pathlib import Path

            argv = sys.argv[1:]
            stdin = sys.stdin.read() if "PATCH" in argv else ""
            with Path({str(calls_log)!r}).open("a", encoding="utf-8") as log:
                log.write(json.dumps({{"tool": "gh", "argv": argv, "stdin": stdin}}) + "\\n")
            if argv[:2] == ["attestation", "verify"]:
                sys.exit({attest_rc})
            if argv[:2] == ["api", "--paginate"]:
                sys.stdout.write({paginate_output!r})
                sys.exit(0)
            if argv[:2] == ["api", "--method"] and argv[2] == "PATCH":
                sys.stdout.write("{{}}")
                sys.exit(0)
            if argv[:1] == ["api"]:
                sys.stdout.write({json.dumps(release_body)!r})
                sys.exit(0)
            sys.stderr.write(f"unexpected gh call: {{argv}}\\n")
            sys.exit(99)
            """
        ),
        encoding="utf-8",
    )
    gh_stub.chmod(gh_stub.stat().st_mode | stat.S_IXUSR)
    return calls_log


def _read_calls(calls_log: Path) -> list[dict[str, object]]:
    if not calls_log.exists():
        return []
    return [json.loads(line) for line in calls_log.read_text(encoding="utf-8").splitlines()]


def _run_finalize_script(bin_dir: Path, script: str) -> subprocess.CompletedProcess[str]:
    env = os.environ.copy()
    env["PATH"] = f"{bin_dir}{os.pathsep}{env.get('PATH', '')}"
    env["GH_TOKEN"] = "synthetic-token"
    env["IMAGE"] = IMAGE
    env["VERSION"] = VERSION
    env["GITHUB_REPOSITORY"] = REPO
    env["GITHUB_REF"] = REF
    env["GITHUB_REF_NAME"] = TAG
    env["GITHUB_SHA"] = SHA
    return subprocess.run(
        ["bash", "--noprofile", "--norc", "-eo", "pipefail", "-c", script],
        env=env,
        capture_output=True,
        text=True,
        check=False,
    )


def test_release_workflow_job_order_permissions_and_safety():
    text = WORKFLOW.read_text(encoding="utf-8")
    jobs = _job_blocks(text)

    assert list(jobs) == ["verify", "wheels", "pypi", "image", "finalize", "registry"]
    assert _parse_needs(jobs["wheels"]) == ["verify"]
    assert _parse_needs(jobs["pypi"]) == ["wheels"]
    assert _parse_needs(jobs["image"]) == ["verify", "wheels", "pypi"]
    assert _parse_needs(jobs["finalize"]) == ["verify", "wheels", "pypi", "image"]
    assert _parse_needs(jobs["registry"]) == ["verify", "finalize"]

    assert _parse_permissions(jobs["wheels"]) == {"contents": "read"}
    assert _parse_permissions(jobs["pypi"]) == {"id-token": "write"}
    assert _parse_permissions(jobs["image"]) == {
        "contents": "read",
        "packages": "write",
        "id-token": "write",
        "attestations": "write",
    }
    assert _parse_permissions(jobs["finalize"]) == {
        "contents": "write",
        "id-token": "write",
        "attestations": "write",
    }

    finalize_text = "\n".join(jobs["finalize"])
    assert "actions/checkout" not in finalize_text
    notes_idx = finalize_text.index("- name: Write the image digest into the draft notes")
    action_idx = finalize_text.index("mikomiel/merge-guard/actions/release-finalize@")
    assert notes_idx < action_idx

    finalize_run = _extract_step_run(
        jobs["finalize"], "Write the image digest into the draft notes"
    )
    for flag in (
        "--repo",
        "--bundle-from-oci",
        "--signer-workflow",
        "--source-ref",
        "--source-digest",
    ):
        assert flag in finalize_run

    runs = _extract_all_runs(text)
    assert runs
    for script in runs:
        assert "${{" not in script, f"untrusted expression in run script: {script!r}"


def test_draft_notes_jq_filter_is_idempotent_and_safe():
    if shutil.which("jq") is None:
        pytest.skip("jq is not installed")

    jobs = _job_blocks(WORKFLOW.read_text(encoding="utf-8"))
    finalize_run = _extract_step_run(
        jobs["finalize"], "Write the image digest into the draft notes"
    )
    jq_filter = _extract_draft_notes_jq(finalize_run)

    # First append preserves tag_name and changelog body.
    changelog = "## Changes\n\n- fix: handle edge case"
    first = _run_jq(jq_filter, {"tag_name": TAG, "body": changelog})
    assert first == {
        "tag_name": TAG,
        "body": f"{changelog}\n\n{_expected_block()}",
    }

    # Exact byte-for-byte rerun idempotency.
    second = _run_jq(jq_filter, first)
    assert second == first

    # Retry with a new digest replaces the trailing block without duplicating markers.
    retried = _run_jq(jq_filter, first, digest=DIGEST_B)
    assert retried["body"] == f"{changelog}\n\n{_expected_block(digest=DIGEST_B)}"
    assert str(retried["body"]).count("<!-- image-digest -->") == 1
    assert str(retried["body"]).count("<!-- /image-digest -->") == 1

    # CRLF body containing an existing trailing block is normalized and replaced cleanly.
    crlf_body = f"{changelog}\n\n{_expected_block(digest=DIGEST_A)}\n".replace("\n", "\r\n")
    from_crlf = _run_jq(jq_filter, {"tag_name": TAG, "body": crlf_body}, digest=DIGEST_B)
    assert from_crlf["body"] == f"{changelog}\n\n{_expected_block(digest=DIGEST_B)}"
    assert "\r" not in str(from_crlf["body"])

    # Trailing horizontal whitespace after closing marker replaces cleanly.
    trailing_ws_body = f"{changelog}\n\n{_expected_block(digest=DIGEST_A)} \t\n"
    from_ws = _run_jq(jq_filter, {"tag_name": TAG, "body": trailing_ws_body}, digest=DIGEST_B)
    assert from_ws["body"] == f"{changelog}\n\n{_expected_block(digest=DIGEST_B)}"
    assert str(from_ws["body"]).count("<!-- image-digest -->") == 1

    # Empty, null, and whitespace-only bodies get no leading blank lines and stay idempotent.
    for empty_body in ("", None, "\n\n"):
        patched = _run_jq(jq_filter, {"tag_name": TAG, "body": empty_body})
        assert patched["body"] == _expected_block()
        assert not str(patched["body"]).startswith("\n")
        assert _run_jq(jq_filter, patched) == patched

    # Changelog entry mentioning the literal marker in the middle stays intact.
    with_marker = (
        "## Changes\n\n"
        "- Document <!-- image-digest --> handling\n"
        "- Add follow-up note"
    )
    marked = _run_jq(jq_filter, {"tag_name": TAG, "body": with_marker})
    assert marked["body"] == f"{with_marker}\n\n{_expected_block()}"
    assert _run_jq(jq_filter, marked) == marked

    # Non-matching trailing block is not stripped.
    unrelated = "## Changes\n\n<!-- image-digest -->\ncustom text\n<!-- /image-digest -->"
    kept = _run_jq(jq_filter, {"tag_name": TAG, "body": unrelated})
    assert kept["body"] == f"{unrelated}\n\n{_expected_block()}"


@pytest.mark.parametrize(
    ("version", "exit_code", "stdout", "stderr", "expected_rc", "expected_out"),
    [
        ("0.7.0", 0, 'HTTP/2 200\r\n\r\n{"tag_name": "v0.6.0"}\n', "", 0, "true"),
        ("0.10.0", 0, 'HTTP/2 200\r\n\r\n{"tag_name": "v0.9.0"}\n', "", 0, "true"),
        ("0.6.0", 0, 'HTTP/2 200\r\n\r\n{"tag_name": "v0.7.0"}\n', "", 0, "false"),
        ("0.7.0", 0, 'HTTP/2 200\r\n\r\n{"tag_name": "v0.7.0"}\n', "", 0, "true"),
        (
            "0.7.0",
            0,
            'HTTP/1.1 301 Moved Permanently\r\nLocation: /x\r\n\r\n'
            'HTTP/2 200 OK\r\n\r\n{"tag_name": "v0.8.0"}\n',
            "",
            0,
            "false",
        ),
        (
            "0.7.0",
            1,
            'HTTP/2 404\r\n\r\n{"message":"Not Found"}\n',
            "gh: Not Found (HTTP 404)\n",
            0,
            "true",
        ),
        ("0.7.0", 0, 'HTTP/2 404\r\n\r\n{"message":"Not Found"}\n', "", 0, "true"),
        ("0.7.0", 0, 'HTTP/2 404\r\n\r\n{"message":"Other"}\n', "", 1, None),
        ("0.7.0", 1, "", "proxy error: 502 Bad Gateway (upstream Not Found)\n", 1, None),
        (
            "0.7.0",
            1,
            'HTTP/2 500\r\n\r\n{"message":"Internal Server Error"}\n',
            "gh: Internal Server Error (HTTP 500)\n",
            1,
            None,
        ),
        ("0.7.0", 0, 'HTTP/2 200\r\n\r\n{"tag_name": "latest-beta"}\n', "", 1, None),
        ("0.7.0", 1, 'HTTP/2 200\r\n\r\n{"tag_name": "v0.6.0"}\n', "", 1, None),
    ],
)
def test_latest_tag_semver_check(
    tmp_path: Path,
    version: str,
    exit_code: int,
    stdout: str,
    stderr: str,
    expected_rc: int,
    expected_out: str | None,
):
    jobs = _job_blocks(WORKFLOW.read_text(encoding="utf-8"))
    image_run = _extract_step_run(jobs["image"], "Run the image, then tag it")
    snippet = _extract_latest_python(image_run)

    bin_dir = tmp_path / "bin"
    args_log = _write_gh_stub(bin_dir, exit_code, stdout=stdout, stderr=stderr)
    env = os.environ.copy()
    env["PATH"] = f"{bin_dir}{os.pathsep}{env.get('PATH', '')}"
    env["VERSION"] = version
    env["GITHUB_REPOSITORY"] = REPO

    result = subprocess.run(
        [sys.executable, "-"],
        input=snippet,
        env=env,
        capture_output=True,
        text=True,
        check=False,
    )
    assert result.returncode == expected_rc
    if expected_out is not None:
        assert result.stdout.strip() == expected_out
    assert json.loads(args_log.read_text(encoding="utf-8")) == [
        "api",
        "--include",
        f"repos/{REPO}/releases/latest",
    ]


def _finalize_script() -> str:
    if shutil.which("jq") is None or shutil.which("bash") is None:
        pytest.skip("jq and bash are required")
    jobs = _job_blocks(WORKFLOW.read_text(encoding="utf-8"))
    return _extract_step_run(jobs["finalize"], "Write the image digest into the draft notes")


def test_finalize_step_happy_path(tmp_path: Path):
    script = _finalize_script()
    bin_dir = tmp_path / "bin"
    calls_log = _write_finalize_stubs(bin_dir)

    result = _run_finalize_script(bin_dir, script)
    assert result.returncode == 0, result.stdout + result.stderr

    calls = _read_calls(calls_log)
    verify_calls = [
        c for c in calls if c["tool"] == "gh" and c["argv"][:2] == ["attestation", "verify"]
    ]
    assert verify_calls == [
        {
            "tool": "gh",
            "argv": [
                "attestation",
                "verify",
                f"oci://{IMAGE}@{DIGEST_A}",
                "--repo",
                REPO,
                "--bundle-from-oci",
                "--signer-workflow",
                f"{REPO}/.github/workflows/release.yml",
                "--source-ref",
                REF,
                "--source-digest",
                SHA,
            ],
            "stdin": "",
        }
    ]
    patch_calls = [c for c in calls if c["tool"] == "gh" and "PATCH" in c["argv"]]
    assert len(patch_calls) == 1
    assert patch_calls[0]["argv"] == [
        "api",
        "--method",
        "PATCH",
        "--input",
        "-",
        f"repos/{REPO}/releases/42",
    ]
    assert json.loads(str(patch_calls[0]["stdin"])) == {
        "tag_name": TAG,
        "body": f"## Changes\n\n- fix\n\n{_expected_block()}",
    }


def test_finalize_step_skips_published_release(tmp_path: Path):
    script = _finalize_script()
    bin_dir = tmp_path / "bin"
    calls_log = _write_finalize_stubs(
        bin_dir,
        release_body={"id": 42, "tag_name": TAG, "draft": False, "body": "published"},
    )

    result = _run_finalize_script(bin_dir, script)
    assert result.returncode == 0
    assert f"{TAG} is published, its notes stay as they are" in result.stdout
    assert not [c for c in _read_calls(calls_log) if c["tool"] == "gh" and "PATCH" in c["argv"]]


def test_finalize_step_handles_paginated_releases(tmp_path: Path):
    script = _finalize_script()
    bin_dir = tmp_path / "bin"
    pages = json.dumps([{"id": 1, "tag_name": "v0.6.0"}]) + json.dumps(
        [{"id": 42, "tag_name": TAG}]
    )
    calls_log = _write_finalize_stubs(bin_dir, paginate_output=pages)

    result = _run_finalize_script(bin_dir, script)
    assert result.returncode == 0, result.stdout + result.stderr
    patch_calls = [c for c in _read_calls(calls_log) if c["tool"] == "gh" and "PATCH" in c["argv"]]
    assert len(patch_calls) == 1
    assert patch_calls[0]["argv"][-1] == f"repos/{REPO}/releases/42"


@pytest.mark.parametrize(
    "releases_json",
    [
        json.dumps([{"id": 1, "tag_name": "v0.6.0"}]),
        json.dumps([{"id": 42, "tag_name": TAG}, {"id": 43, "tag_name": TAG}]),
    ],
)
def test_finalize_step_refuses_zero_or_duplicate_releases(tmp_path: Path, releases_json: str):
    script = _finalize_script()
    bin_dir = tmp_path / "bin"
    calls_log = _write_finalize_stubs(bin_dir, paginate_output=releases_json)

    result = _run_finalize_script(bin_dir, script)
    assert result.returncode != 0
    assert not [c for c in _read_calls(calls_log) if c["tool"] == "gh" and "PATCH" in c["argv"]]


@pytest.mark.parametrize("bad_digest", ["", "sha256:bad\n", f"{DIGEST_A}\n{DIGEST_B}\n"])
def test_finalize_step_refuses_invalid_digest(tmp_path: Path, bad_digest: str):
    script = _finalize_script()
    bin_dir = tmp_path / "bin"
    calls_log = _write_finalize_stubs(bin_dir, digest_output=bad_digest)

    result = _run_finalize_script(bin_dir, script)
    assert result.returncode != 0
    calls = _read_calls(calls_log)
    assert not [c for c in calls if c["tool"] == "gh"]


def test_finalize_step_refuses_failed_attestation(tmp_path: Path):
    script = _finalize_script()
    bin_dir = tmp_path / "bin"
    calls_log = _write_finalize_stubs(bin_dir, attest_rc=1)

    result = _run_finalize_script(bin_dir, script)
    assert result.returncode != 0
    assert not [c for c in _read_calls(calls_log) if c["tool"] == "gh" and "PATCH" in c["argv"]]


def test_finalize_step_refuses_unexpected_draft_state(tmp_path: Path):
    script = _finalize_script()
    bin_dir = tmp_path / "bin"
    calls_log = _write_finalize_stubs(
        bin_dir,
        release_body={"id": 42, "tag_name": TAG, "draft": None, "body": "x"},
    )

    result = _run_finalize_script(bin_dir, script)
    assert result.returncode != 0
    assert not [c for c in _read_calls(calls_log) if c["tool"] == "gh" and "PATCH" in c["argv"]]


def test_container_doc_matches_release_verification_flags():
    doc = CONTAINER_DOC.read_text(encoding="utf-8")
    expected_snippet = (
        f"gh attestation verify oci://{IMAGE}:X.Y.Z@sha256:<digest> \\\n"
        f"  --repo {REPO} \\\n"
        "  --bundle-from-oci \\\n"
        f"  --signer-workflow {REPO}/.github/workflows/release.yml \\\n"
        "  --source-ref refs/tags/vX.Y.Z"
    )
    assert f"{IMAGE}:X.Y.Z@sha256:<digest>" in doc
    assert expected_snippet in doc
