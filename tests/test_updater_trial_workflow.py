"""Static invariants, script parity, and embedded server tests for updater-trial."""

import hashlib
import http.client
import io
import json
import re
import shutil
import subprocess
import tempfile
import textwrap
import threading
from contextlib import redirect_stderr
from http.server import ThreadingHTTPServer
from pathlib import Path

ROOT = Path(__file__).parents[1]
WORKFLOW = ROOT / ".github" / "workflows" / "updater-trial.yml"
CI_WORKFLOW = ROOT / ".github" / "workflows" / "ci.yml"
SCRIPT = ROOT / "scripts" / "updater_trial.sh"
DOCKERFILE = ROOT / "Dockerfile"
QUADLET = ROOT / "examples" / "systemd" / "vikunja-agent-mcp.container"
VERIFY_GO = ROOT / "internal" / "updater" / "verify.go"
UPDATER_GO = ROOT / "internal" / "updater" / "updater.go"

EXPECTED_CHECKOUT_SHA = "3d3c42e5aac5ba805825da76410c181273ba90b1"
EXPECTED_SETUP_GO_SHA = "d8cbb8045d7f43706b9177cceb36c1f91a6644d5"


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


def _extract_top_level_block(text: str, key: str) -> list[str]:
    lines = text.splitlines()
    start = next(i for i, line in enumerate(lines) if line == f"{key}:") + 1
    block: list[str] = []
    for line in lines[start:]:
        if line and not line.startswith((" ", "#")):
            break
        block.append(line)
    return block


def _extract_heredoc(script_text: str, marker_line: str) -> str:
    lines = script_text.splitlines()
    start = next(i for i, line in enumerate(lines) if marker_line in line) + 1
    body: list[str] = []
    for line in lines[start:]:
        if line == "PY":
            return "\n".join(body) + "\n"
        body.append(line)
    raise AssertionError(f"unterminated heredoc for {marker_line!r}")


def _go_const(path: Path, name: str) -> str:
    text = path.read_text(encoding="utf-8")
    match = re.search(rf'^\s*{re.escape(name)}\s*=\s*"([^"]+)"', text, re.MULTILINE)
    assert match, f"constant {name} not found in {path}"
    return match.group(1)


def _sh_const(text: str, name: str) -> str:
    match = re.search(rf'^{re.escape(name)}="([^"]+)"$', text, re.MULTILINE)
    assert match, f"shell constant {name} not found in {SCRIPT}"
    return match.group(1)


def test_workflow_permissions_pins_and_no_run_interpolation() -> None:
    text = WORKFLOW.read_text(encoding="utf-8")
    ci_text = CI_WORKFLOW.read_text(encoding="utf-8")

    perm_lines = [
        line.strip()
        for line in _extract_top_level_block(text, "permissions")
        if line.strip() and not line.strip().startswith("#")
    ]
    assert perm_lines == ["contents: read"]
    assert not re.search(r"^[ \t]+permissions:", text, re.MULTILINE)

    uses = re.findall(r"uses:\s*([^\s#]+)", text)
    assert len(uses) == 2
    assert f"actions/checkout@{EXPECTED_CHECKOUT_SHA}" in uses
    assert f"actions/setup-go@{EXPECTED_SETUP_GO_SHA}" in uses
    assert f"actions/checkout@{EXPECTED_CHECKOUT_SHA}" in ci_text
    assert f"actions/setup-go@{EXPECTED_SETUP_GO_SHA}" in ci_text
    for ref in uses:
        assert re.fullmatch(r"[^@\s]+@[0-9a-f]{40}", ref), ref

    assert "persist-credentials: false" in text
    assert "cache: false" in text
    assert "runs-on: ubuntu-24.04" in text
    assert "sudo apt-get install -qq --no-install-recommends podman netavark jq" in text
    assert "skip-attestation" not in text.lower()

    runs = _extract_all_runs(text)
    assert runs
    for body in runs:
        assert "${{" not in body, f"expression found in run block:\n{body}"

    diag_run = runs[-1]
    assert "sudo journalctl" in diag_run
    assert "sudo podman ps --all" in diag_run
    assert "vikunja_token" not in diag_run
    assert "auth_token" not in diag_run
    assert "/etc/vikunja-agent-mcp/env" not in diag_run


def test_workflow_triggers_and_explicit_paths() -> None:
    text = WORKFLOW.read_text(encoding="utf-8")
    on_block = "\n".join(_extract_top_level_block(text, "on"))
    assert "pull_request:" in on_block
    assert "schedule:" in on_block
    assert "workflow_dispatch:" in on_block
    assert "{" not in on_block and "}" not in on_block
    for required_path in (
        "cmd/vikunja-agent-mcp-updater/**",
        "internal/updater/**",
        "examples/systemd/**",
        "cmd/vikunja-agent-mcp/health.go",
        "cmd/vikunja-agent-mcp/http.go",
        "cmd/vikunja-agent-mcp/checkconfig.go",
        "cmd/vikunja-agent-mcp/main.go",
        "internal/config/**",
        "internal/vikunja/**",
        "Dockerfile",
        "go.mod",
        "go.sum",
        "scripts/updater_trial.sh",
        ".github/workflows/updater-trial.yml",
        "tests/test_updater_trial_workflow.py",
    ):
        assert f"'{required_path}'" in on_block


def test_script_constants_match_updater_and_dockerfile() -> None:
    script_text = SCRIPT.read_text(encoding="utf-8")
    assert "skip-attestation" not in script_text.lower()
    assert _sh_const(script_text, "IMAGE") == _go_const(VERIFY_GO, "ImageRepository")
    assert _sh_const(script_text, "REPO") == _go_const(VERIFY_GO, "RepoSlug")
    assert _sh_const(script_text, "SIGNER_WORKFLOW") == _go_const(VERIFY_GO, "SignerWorkflow")
    assert _sh_const(script_text, "CURRENT_TAG") == _go_const(VERIFY_GO, "CurrentTag")
    assert _sh_const(script_text, "PREVIOUS_TAG") == _go_const(VERIFY_GO, "PreviousTag")
    assert _sh_const(script_text, "UNIT") == _go_const(UPDATER_GO, "DefaultUnit")
    assert _sh_const(script_text, "CONTAINER") == _go_const(UPDATER_GO, "DefaultContainer")
    assert _sh_const(script_text, "HEALTH_URL") == _go_const(UPDATER_GO, "DefaultHealthURL")
    assert _sh_const(script_text, "BASE_VERSION") == "0.6.0"
    assert _sh_const(script_text, "WRONG_VERSION") == "0.5.0"

    dockerfile_froms = re.findall(r"^FROM\s+(\S+)", DOCKERFILE.read_text(encoding="utf-8"), re.M)
    assert _sh_const(script_text, "DISTROLESS_BASE") in dockerfile_froms

    quadlet_text = QUADLET.read_text(encoding="utf-8")
    assert "# Environment=VIKUNJA_MCP_CONFIG=/etc/vikunja/board.toml" in quadlet_text
    assert "# Volume=/etc/vikunja-agent-mcp/board.toml:/etc/vikunja/board.toml:ro" in quadlet_text

    for flag in (
        "--repo",
        "--bundle-from-oci",
        "--signer-workflow",
        "--source-ref",
        "--format",
    ):
        assert flag in script_text


def test_script_ordering_and_syntax() -> None:
    script_text = SCRIPT.read_text(encoding="utf-8")
    bash = shutil.which("bash")
    assert bash is not None
    assert SCRIPT.stat().st_mode & 0o111, "scripts/updater_trial.sh must be executable"
    syntax = subprocess.run([bash, "-n", str(SCRIPT)], capture_output=True, text=True, check=False)
    assert syntax.returncode == 0, syntax.stderr

    main_body = script_text.split("\nmain() {\n", 1)[1].split("\n}\n", 1)[0]
    order = [
        main_body.index("validate_args"),
        main_body.index("refuse_a_used_host"),
        main_body.index("phase_a_real_v060"),
        main_body.index("phase_b_setup_substitutes"),
        main_body.index("run_scenarios"),
    ]
    assert order == sorted(order)
    assert main_body.index("run_scenarios") > main_body.index("phase_b_setup_substitutes")

    scenarios = script_text.split("\nrun_scenarios() {\n", 1)[1].split("\n}\n", 1)[0]
    assert scenarios.index("Scenario 3: explicit rollback") < scenarios.index(
        "Scenario 4: failing-readiness candidate"
    )
    assert "printf 'y\\n'" in scenarios
    assert "tr -d '\\r'" in script_text

    bad = subprocess.run(
        [bash, str(SCRIPT), "--wrong-flag"],
        capture_output=True,
        text=True,
        check=False,
    )
    assert bad.returncode != 0
    assert "--this-host-is-disposable" in bad.stderr


def test_validate_args_accepts_three_args_and_rejects_invalid(tmp_path: Path) -> None:
    bash = shutil.which("bash")
    assert bash is not None
    bin_dir = tmp_path / "trial-bin"
    bin_dir.mkdir()
    for name in ("vikunja-agent-mcp", "vikunja-agent-mcp-updater", "fail-ready"):
        target = bin_dir / name
        target.write_text("#!/bin/sh\nexit 0\n", encoding="utf-8")
        target.chmod(0o755)

    def run_validate(*args: str) -> subprocess.CompletedProcess[str]:
        return subprocess.run(
            [
                bash,
                "-c",
                'source "$1"; shift; validate_args "$@"',
                "_",
                str(SCRIPT),
                *args,
            ],
            capture_output=True,
            text=True,
            check=False,
        )

    ok = run_validate("--this-host-is-disposable", "--bin-dir", str(bin_dir))
    assert ok.returncode == 0, ok.stderr

    assert run_validate("--bin-dir", str(bin_dir)).returncode != 0
    assert run_validate("--this-host-is-disposable", "--bin-dir", "relative/dir").returncode != 0
    extra = run_validate(
        "--this-host-is-disposable",
        "--bin-dir",
        str(bin_dir),
        "extra",
    )
    assert extra.returncode != 0

    missing_dir = tmp_path / "incomplete"
    missing_dir.mkdir()
    for name in ("vikunja-agent-mcp", "vikunja-agent-mcp-updater"):
        target = missing_dir / name
        target.write_text("#!/bin/sh\nexit 0\n", encoding="utf-8")
        target.chmod(0o755)
    missing = run_validate("--this-host-is-disposable", "--bin-dir", str(missing_dir))
    assert missing.returncode != 0
    assert "fail-ready" in missing.stderr


def test_script_has_no_same_line_local_self_references() -> None:
    import shlex

    script_text = SCRIPT.read_text(encoding="utf-8")
    for lineno, line in enumerate(script_text.splitlines(), start=1):
        match = re.match(r"^\s*local\s+(.+)$", line)
        if not match:
            continue
        assigned: list[str] = []
        for token in shlex.split(match.group(1), comments=True):
            if "=" not in token:
                continue
            name, value = token.split("=", 1)
            if assigned:
                names = "|".join(re.escape(prev) for prev in assigned)
                assert not re.search(rf"\$(?:\{{(?:{names})\b|(?:{names})\b)", value), (
                    f"{SCRIPT}:{lineno}: local {name} references earlier same-line variable"
                )
            assigned.append(name)


def test_fake_gh_exact_12_arg_allowlist(tmp_path: Path) -> None:
    script_text = SCRIPT.read_text(encoding="utf-8")
    code = _extract_heredoc(script_text, 'cat >"$TRIAL/bin/gh"')
    attested = tmp_path / "attested.json"
    statement = tmp_path / "statement.json"
    digest_hex = "a" * 64
    statement.write_text(
        json.dumps(
            [
                {
                    "verificationResult": {
                        "statement": {
                            "subject": [
                                {
                                    "name": "ghcr.io/mikomiel/vikunja-agent-mcp",
                                    "digest": {"sha256": digest_hex},
                                }
                            ]
                        }
                    }
                }
            ]
        ),
        encoding="utf-8",
    )
    valid_argv = [
        "attestation",
        "verify",
        "oci://ghcr.io/mikomiel/vikunja-agent-mcp:90.0.1",
        "--repo",
        "mikomiel/vikunja-agent-mcp",
        "--bundle-from-oci",
        "--signer-workflow",
        "mikomiel/vikunja-agent-mcp/.github/workflows/release.yml",
        "--source-ref",
        "refs/tags/v90.0.1",
        "--format",
        "json",
    ]
    assert len(valid_argv) == 12
    attested.write_text(
        json.dumps({"90.0.1": {"argv": valid_argv, "statement_file": str(statement)}}),
        encoding="utf-8",
    )
    wrapper = tmp_path / "gh"
    patched = code.replace(
        'Path("/var/lib/vikunja-agent-mcp-trial/attested.json")',
        f"Path({str(attested)!r})",
    )
    wrapper.write_text(patched, encoding="utf-8")

    ok = subprocess.run(
        ["python3", str(wrapper), *valid_argv],
        capture_output=True,
        text=True,
        check=False,
    )
    assert ok.returncode == 0
    assert json.loads(ok.stdout)[0]["verificationResult"]["statement"]["subject"][0]["digest"][
        "sha256"
    ] == digest_hex

    for bad_argv in (
        [*valid_argv, "--extra"],
        [arg for arg in valid_argv if arg != "--bundle-from-oci"],
        [arg.replace("v90.0.1", "v0.5.0") for arg in valid_argv],
        [arg.replace("90.0.1", "90.9.9") for arg in valid_argv],
    ):
        denied = subprocess.run(
            ["python3", str(wrapper), *bad_argv],
            capture_output=True,
            text=True,
            check=False,
        )
        assert denied.returncode == 1


def test_embedded_vikunja_stub_handler() -> None:
    script_text = SCRIPT.read_text(encoding="utf-8")
    code = _extract_heredoc(script_text, 'cat >"$TRIAL/vikunja_stub.py"')
    ns: dict[str, object] = {}
    exec(compile(code, "vikunja_stub.py", "exec"), ns)
    make_handler = ns["make_handler"]
    server = ThreadingHTTPServer(("127.0.0.1", 0), make_handler("synthetic-trial-token"))
    port = server.server_address[1]
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    captured = io.StringIO()
    try:
        with redirect_stderr(captured):
            conn = http.client.HTTPConnection("127.0.0.1", port, timeout=5)
            conn.request(
                "GET",
                "/api/v2/token/test",
                headers={"Authorization": "Bearer synthetic-trial-token"},
            )
            resp = conn.getresponse()
            body = json.loads(resp.read().decode("utf-8"))
            assert resp.status == 200
            assert body == {"permissions": {}}
            conn.close()

            conn = http.client.HTTPConnection("127.0.0.1", port, timeout=5)
            conn.request(
                "GET",
                "/api/v2/token/test",
                headers={"Authorization": "Bearer wrong-token"},
            )
            resp = conn.getresponse()
            resp.read()
            assert resp.status == 401
            conn.close()

            conn = http.client.HTTPConnection("127.0.0.1", port, timeout=5)
            conn.request(
                "GET",
                "/api/v2/other",
                headers={"Authorization": "Bearer synthetic-trial-token"},
            )
            resp = conn.getresponse()
            resp.read()
            assert resp.status == 404
            conn.close()
        assert "synthetic-trial-token" not in captured.getvalue()
        assert "wrong-token" not in captured.getvalue()
    finally:
        server.shutdown()
        server.server_close()


def test_embedded_registry_handler() -> None:
    script_text = SCRIPT.read_text(encoding="utf-8")
    code = _extract_heredoc(script_text, 'cat >"$TRIAL/registry.py"')
    ns: dict[str, object] = {}
    exec(compile(code, "registry.py", "exec"), ns)
    make_handler = ns["make_handler"]

    with tempfile.TemporaryDirectory() as tmp:
        images_dir = Path(tmp)
        blobs_dir = images_dir / "blobs" / "sha256"
        blobs_dir.mkdir(parents=True)
        manifest_bytes = b'{"schemaVersion":2}'
        blob_bytes = b"layer-data"

        manifest_hex = hashlib.sha256(manifest_bytes).hexdigest()
        blob_hex = hashlib.sha256(blob_bytes).hexdigest()
        (blobs_dir / manifest_hex).write_bytes(manifest_bytes)
        (blobs_dir / blob_hex).write_bytes(blob_bytes)
        manifest_type = "application/vnd.oci.image.manifest.v1+json"
        (images_dir / "index.json").write_text(
            json.dumps(
                {
                    "schemaVersion": 2,
                    "manifests": [
                        {
                            "mediaType": manifest_type,
                            "digest": f"sha256:{manifest_hex}",
                            "size": len(manifest_bytes),
                        }
                    ],
                }
            ),
            encoding="utf-8",
        )
        server = ThreadingHTTPServer(("127.0.0.1", 0), make_handler(images_dir))
        port = server.server_address[1]
        thread = threading.Thread(target=server.serve_forever, daemon=True)
        thread.start()
        try:
            for method in ("GET", "HEAD"):
                conn = http.client.HTTPConnection("127.0.0.1", port, timeout=5)
                conn.request(method, "/v2/")
                resp = conn.getresponse()
                data = resp.read()
                assert resp.status == 200
                assert resp.getheader("Docker-Distribution-Api-Version") == "registry/2.0"
                assert data == (b"{}" if method == "GET" else b"")
                conn.close()

                conn = http.client.HTTPConnection("127.0.0.1", port, timeout=5)
                conn.request(method, f"/v2/vikunja-agent-mcp/manifests/sha256:{manifest_hex}")
                resp = conn.getresponse()
                data = resp.read()
                assert resp.status == 200
                assert resp.getheader("Content-Type") == manifest_type
                assert resp.getheader("Docker-Content-Digest") == f"sha256:{manifest_hex}"
                assert resp.getheader("Content-Length") == str(len(manifest_bytes))
                assert data == (manifest_bytes if method == "GET" else b"")
                conn.close()

                conn = http.client.HTTPConnection("127.0.0.1", port, timeout=5)
                conn.request(method, f"/v2/vikunja-agent-mcp/blobs/sha256:{blob_hex}")
                resp = conn.getresponse()
                data = resp.read()
                assert resp.status == 200
                assert resp.getheader("Content-Type") == "application/octet-stream"
                assert resp.getheader("Docker-Content-Digest") == f"sha256:{blob_hex}"
                assert data == (blob_bytes if method == "GET" else b"")
                conn.close()

            for bad_path in (
                f"/v2/vikunja-agent-mcp/manifests/sha256:{blob_hex}",
                "/v2/vikunja-agent-mcp/blobs/sha256:../../index.json",
                "/v2/other/blobs/sha256:" + blob_hex,
            ):
                conn = http.client.HTTPConnection("127.0.0.1", port, timeout=5)
                conn.request("GET", bad_path)
                resp = conn.getresponse()
                resp.read()
                assert resp.status == 404, bad_path
                conn.close()
        finally:
            server.shutdown()
            server.server_close()
