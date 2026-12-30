#!/usr/bin/env bash
# End-to-end trial of vikunja-agent-mcp-updater with real gh attestation verify (v0.6.0),
# real Podman Quadlet, and real systemd, as root on a DISPOSABLE host:
#   updater_trial.sh --this-host-is-disposable --bin-dir /abs/path/to/trial-bin
# It changes the host and does not clean up. Use a fresh disposable host per run.
#
# Phase A verifies and pulls the real v0.6.0 image from ghcr.io with real `gh` before
# Phase B configures any local OCI registry mapping or fake `gh` wrapper.
set -euo pipefail

SOURCE=$(realpath "$(dirname "$0")/..")
IMAGE="ghcr.io/mikomiel/vikunja-agent-mcp"
REPO="mikomiel/vikunja-agent-mcp"
SIGNER_WORKFLOW="mikomiel/vikunja-agent-mcp/.github/workflows/release.yml"
CURRENT_TAG="localhost/vikunja-agent-mcp:current"
PREVIOUS_TAG="localhost/vikunja-agent-mcp:previous"
UNIT="vikunja-agent-mcp.service"
CONTAINER="vikunja-agent-mcp"
STUB_UNIT="vikunja-agent-mcp-trial-stub.service"
REGISTRY_UNIT="vikunja-agent-mcp-trial-registry.service"
BASE_VERSION="0.6.0"
WRONG_VERSION="0.5.0"
CANDIDATE_OK="90.0.1"
CANDIDATE_BAD_READY="90.0.2"
DISTROLESS_BASE="gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5"
CONFIG_DIR="/etc/vikunja-agent-mcp"
QUADLET_PATH="/etc/containers/systemd/vikunja-agent-mcp.container"
MAPPING="/etc/containers/registries.conf.d/vikunja-agent-mcp-trial.conf"
TRIAL="/var/lib/vikunja-agent-mcp-trial"
UPDATER_BIN="/usr/local/bin/vikunja-agent-mcp-updater"
QUADLET_GEN="/usr/lib/systemd/system-generators/podman-system-generator"
STUB_PORT="3456"
REGISTRY_PORT="5000"
HEALTH_URL="http://127.0.0.1:8000"

fail() { echo "FAIL: $*" >&2; exit 1; }
step() { printf '\n== %s\n' "$*"; }

wait_for() { # SECONDS COMMAND...
    local end=$((SECONDS + $1))
    until "${@:2}"; do
        [ "$SECONDS" -lt "$end" ] || fail "not within $1 seconds: ${*:2}"
        sleep 1
    done
}

validate_args() {
    if [ "$#" -ne 3 ] || [ "$1" != "--this-host-is-disposable" ] || [ "$2" != "--bin-dir" ]; then
        fail "usage: $0 --this-host-is-disposable --bin-dir /abs/path/to/trial-bin"
    fi
    BIN_DIR="$3"
    case "$BIN_DIR" in
    /*) ;;
    *) fail "--bin-dir must be an absolute path: $BIN_DIR" ;;
    esac
    if [ -L "$BIN_DIR" ] || [ ! -d "$BIN_DIR" ]; then
        fail "--bin-dir must be a real directory: $BIN_DIR"
    fi
    local name
    for name in vikunja-agent-mcp vikunja-agent-mcp-updater fail-ready; do
        if [ -L "$BIN_DIR/$name" ] || [ ! -f "$BIN_DIR/$name" ] || [ ! -x "$BIN_DIR/$name" ]; then
            fail "missing executable trial binary: $BIN_DIR/$name"
        fi
    done
}

refuse_a_used_host() {
    [ "$(id -u)" -eq 0 ] || fail "must run as root"
    [ -d /run/systemd/system ] || fail "systemd is not running"
    [ -x "$QUADLET_GEN" ] || fail "Podman Quadlet generator missing: $QUADLET_GEN"
    local tool path unit
    for tool in podman gh curl python3 script systemctl jq ss; do
        command -v "$tool" >/dev/null 2>&1 || fail "missing required tool: $tool"
    done
    for path in "$CONFIG_DIR" "$QUADLET_PATH" "$MAPPING" "$TRIAL" "$UPDATER_BIN"; do
        if [ -e "$path" ] || [ -L "$path" ]; then
            fail "$path already exists: this host is not clean"
        fi
    done
    for unit in "$UNIT" "$STUB_UNIT" "$REGISTRY_UNIT"; do
        if [ "$(systemctl show --property LoadState --value "$unit")" != "not-found" ]; then
            fail "systemd unit already exists: $unit"
        fi
        if systemctl cat "$unit" >/dev/null 2>&1; then
            fail "systemd unit file already present: $unit"
        fi
    done
    podman info >/dev/null || fail "podman info failed"
    if podman container exists "$CONTAINER"; then fail "container already exists: $CONTAINER"; fi
    if podman image exists "$CURRENT_TAG"; then fail "image tag already exists: $CURRENT_TAG"; fi
    if podman image exists "$PREVIOUS_TAG"; then fail "image tag already exists: $PREVIOUS_TAG"; fi
}

image_version() {
    podman image inspect \
        --format '{{with index .Config.Labels "org.opencontainers.image.version"}}{{.}}{{else}}{{index .Labels "org.opencontainers.image.version"}}{{end}}' \
        "$1" 2>/dev/null
}

image_id() {
    podman image inspect --format '{{.Id}}' "$1"
}

check_healthz() {
    local body
    body=$(curl --silent --show-error --fail --max-time 10 "${HEALTH_URL}/healthz") || return 1
    [ "$body" = "ok" ]
}

check_readyz() {
    local body
    body=$(sed 's/^/header = "Authorization: Bearer /; s/$/"/' "$CONFIG_DIR/auth_token" |
        curl --silent --show-error --fail --max-time 10 -K - "${HEALTH_URL}/readyz") || return 1
    [ "$body" = "ok" ]
}

http_status() {
    curl --silent --output /dev/null --write-out '%{http_code}' --max-time 10 "$1"
}

parse_verified_digest() { # JSON_FILE
    python3 - "$1" "$IMAGE" <<'PY'
import json
import re
import sys
from pathlib import Path

payload = json.loads(Path(sys.argv[1]).read_text(encoding="utf-8"))
image = sys.argv[2]
if not isinstance(payload, list) or not payload:
    raise SystemExit("no verified attestations returned")
hex64 = re.compile(r"^[0-9a-f]{64}$")
found: set[str] = set()
for entry in payload:
    subjects = (
        entry.get("verificationResult", {})
        .get("statement", {})
        .get("subject", [])
    )
    if not isinstance(subjects, list):
        continue
    for subject in subjects:
        if not isinstance(subject, dict) or subject.get("name") != image:
            continue
        digest_map = subject.get("digest")
        if not isinstance(digest_map, dict):
            continue
        raw = str(digest_map.get("sha256", "")).strip().lower()
        if hex64.fullmatch(raw):
            found.add(f"sha256:{raw}")
if len(found) != 1:
    raise SystemExit(f"expected exactly 1 verified digest for {image}, got {len(found)}")
print(next(iter(found)))
PY
}

resolve_bridge_gateway() {
    local raw
    raw=$(podman network inspect podman --format '{{range .Subnets}}{{.Gateway}}{{"\n"}}{{end}}') ||
        fail "failed to inspect default podman network"
    python3 - "$raw" <<'PY'
import ipaddress
import sys

for line in sys.argv[1].splitlines():
    text = line.strip()
    if not text:
        continue
    try:
        addr = ipaddress.IPv4Address(text)
    except ipaddress.AddressValueError:
        continue
    print(str(addr))
    raise SystemExit(0)
raise SystemExit("no IPv4 gateway found in podman network")
PY
}

write_vikunja_stub() {
    cat >"$TRIAL/vikunja_stub.py" <<'PY'
import hmac
import http.server
import socket
import sys
from pathlib import Path
from urllib.parse import urlsplit

IP_FREEBIND = getattr(socket, "IP_FREEBIND", 15)
TOKEN_TEST_PATH = "/api/v2/token/test"


class FreebindHTTPServer(http.server.ThreadingHTTPServer):
    allow_reuse_address = True

    def server_bind(self) -> None:
        self.socket.setsockopt(socket.IPPROTO_IP, IP_FREEBIND, 1)
        super().server_bind()


def make_handler(expected_token: str) -> type[http.server.BaseHTTPRequestHandler]:
    expected_bytes = expected_token.encode("utf-8")

    class VikunjaStubHandler(http.server.BaseHTTPRequestHandler):
        protocol_version = "HTTP/1.1"

        def log_message(self, format: str, *args: object) -> None:
            return

        def _send_json(self, status: int, body: bytes, send_body: bool) -> None:
            self.send_response(status)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(body)))
            self.send_header("Connection", "close")
            self.end_headers()
            if send_body:
                self.wfile.write(body)

        def _authorized(self) -> bool:
            header = self.headers.get("Authorization", "")
            scheme, sep, value = header.partition(" ")
            if not sep or scheme.lower() != "bearer":
                return False
            return hmac.compare_digest(value.strip().encode("utf-8"), expected_bytes)

        def _handle(self, send_body: bool) -> None:
            path = urlsplit(self.path).path
            if path != TOKEN_TEST_PATH:
                status = 404
                body = b'{"message":"not found"}'
            elif not self._authorized():
                status = 401
                body = b'{"message":"invalid token"}'
            else:
                status = 200
                body = b'{"permissions":{}}'
            sys.stderr.write(f"{self.command} {path} -> {status}\n")
            sys.stderr.flush()
            self._send_json(status, body, send_body)

        def do_GET(self) -> None:  # noqa: N802
            self._handle(True)

        def do_HEAD(self) -> None:  # noqa: N802
            self._handle(False)

    return VikunjaStubHandler


def main() -> None:
    host = sys.argv[1]
    port = int(sys.argv[2])
    token = Path(sys.argv[3]).read_text(encoding="utf-8").strip()
    if not token:
        raise SystemExit("empty Vikunja stub token file")
    server = FreebindHTTPServer((host, port), make_handler(token))
    server.serve_forever()


if __name__ == "__main__":
    main()
PY
}

write_registry_server() {
    cat >"$TRIAL/registry.py" <<'PY'
import http.server
import json
import re
import sys
from pathlib import Path
from urllib.parse import urlsplit

OCI_INDEX_TYPES = {
    "application/vnd.oci.image.index.v1+json",
    "application/vnd.docker.distribution.manifest.list.v2+json",
}
DIGEST_RE = re.compile(r"^sha256:[0-9a-f]{64}$")
RESOURCE_RE = re.compile(r"^/v2/vikunja-agent-mcp/(manifests|blobs)/(sha256:[0-9a-f]{64})$")


def _safe_blob_path(blobs_dir: Path, digest: str) -> Path | None:
    if not DIGEST_RE.fullmatch(digest):
        return None
    candidate = blobs_dir / digest.removeprefix("sha256:")
    if candidate.is_symlink() or not candidate.is_file():
        return None
    if candidate.resolve().parent != blobs_dir.resolve():
        return None
    return candidate


def load_manifest_types(images_dir: Path) -> dict[str, str]:
    blobs_dir = images_dir / "blobs" / "sha256"
    index_path = images_dir / "index.json"
    if not index_path.is_file():
        return {}
    mapping: dict[str, str] = {}
    queue: list[dict[str, object]] = []
    root = json.loads(index_path.read_text(encoding="utf-8"))
    if isinstance(root, dict) and isinstance(root.get("manifests"), list):
        queue.extend(item for item in root["manifests"] if isinstance(item, dict))
    seen: set[str] = set()
    while queue:
        desc = queue.pop(0)
        digest = desc.get("digest")
        media_type = desc.get("mediaType")
        if not isinstance(digest, str) or not DIGEST_RE.fullmatch(digest):
            continue
        if not isinstance(media_type, str) or not media_type:
            continue
        mapping[digest] = media_type
        if digest in seen or media_type not in OCI_INDEX_TYPES:
            continue
        seen.add(digest)
        blob = _safe_blob_path(blobs_dir, digest)
        if blob is None:
            continue
        nested = json.loads(blob.read_text(encoding="utf-8"))
        if isinstance(nested, dict) and isinstance(nested.get("manifests"), list):
            queue.extend(item for item in nested["manifests"] if isinstance(item, dict))
    return mapping


def make_handler(images_dir: Path) -> type[http.server.BaseHTTPRequestHandler]:
    blobs_dir = images_dir / "blobs" / "sha256"

    class RegistryHandler(http.server.BaseHTTPRequestHandler):
        protocol_version = "HTTP/1.1"

        def log_message(self, format: str, *args: object) -> None:
            return

        def _send_bytes(
            self,
            status: int,
            content_type: str,
            body: bytes,
            send_body: bool,
            extra_headers: dict[str, str] | None = None,
        ) -> None:
            self.send_response(status)
            self.send_header("Docker-Distribution-Api-Version", "registry/2.0")
            self.send_header("Content-Type", content_type)
            self.send_header("Content-Length", str(len(body)))
            if extra_headers:
                for key, value in extra_headers.items():
                    self.send_header(key, value)
            self.send_header("Connection", "close")
            self.end_headers()
            if send_body:
                self.wfile.write(body)

        def _send_not_found(self, send_body: bool) -> None:
            self._send_bytes(
                404,
                "application/json",
                b'{"errors":[{"code":"NAME_UNKNOWN"}]}',
                send_body,
            )

        def _serve(self, send_body: bool) -> None:
            path = urlsplit(self.path).path
            if path == "/v2/":
                self._send_bytes(200, "application/json", b"{}", send_body)
                return
            match = RESOURCE_RE.fullmatch(path)
            if match is None:
                self._send_not_found(send_body)
                return
            kind, digest = match.groups()
            blob_path = _safe_blob_path(blobs_dir, digest)
            if blob_path is None:
                self._send_not_found(send_body)
                return
            if kind == "manifests":
                content_type = load_manifest_types(images_dir).get(digest)
                if content_type is None:
                    self._send_not_found(send_body)
                    return
            else:
                content_type = "application/octet-stream"
            size = blob_path.stat().st_size
            self.send_response(200)
            self.send_header("Docker-Distribution-Api-Version", "registry/2.0")
            self.send_header("Docker-Content-Digest", digest)
            self.send_header("Content-Type", content_type)
            self.send_header("Content-Length", str(size))
            self.send_header("Connection", "close")
            self.end_headers()
            if send_body:
                with blob_path.open("rb") as handle:
                    while chunk := handle.read(65536):
                        self.wfile.write(chunk)

        def do_GET(self) -> None:  # noqa: N802
            self._serve(True)

        def do_HEAD(self) -> None:  # noqa: N802
            self._serve(False)

    return RegistryHandler


def main() -> None:
    images_dir = Path(sys.argv[1])
    port = int(sys.argv[2])
    server = http.server.ThreadingHTTPServer(("127.0.0.1", port), make_handler(images_dir))
    server.serve_forever()


if __name__ == "__main__":
    main()
PY
}

write_fake_gh() {
    install -d -m 0755 "$TRIAL/bin"
    cat >"$TRIAL/bin/gh" <<'PY'
#!/usr/bin/env python3
import json
import sys
from pathlib import Path

ATTESTED_FILE = Path("/var/lib/vikunja-agent-mcp-trial/attested.json")


def main() -> None:
    if not ATTESTED_FILE.is_file():
        sys.stderr.write("fake-gh: attested allowlist missing\n")
        raise SystemExit(1)
    entries = json.loads(ATTESTED_FILE.read_text(encoding="utf-8"))
    if not isinstance(entries, dict):
        sys.stderr.write("fake-gh: invalid attested allowlist\n")
        raise SystemExit(1)
    args = sys.argv[1:]
    for entry in entries.values():
        if not isinstance(entry, dict):
            continue
        expected = entry.get("argv")
        statement = entry.get("statement_file")
        if args == expected and isinstance(statement, str):
            sys.stdout.buffer.write(Path(statement).read_bytes())
            raise SystemExit(0)
    sys.stderr.write("fake-gh: refused unallowlisted invocation\n")
    raise SystemExit(1)


if __name__ == "__main__":
    main()
PY
    chmod 0755 "$TRIAL/bin/gh"
}

write_board_toml() { # CONTENT
    printf '%s\n' "$1" >"$CONFIG_DIR/board.toml"
    chown 65532:65532 "$CONFIG_DIR/board.toml"
    chmod 0600 "$CONFIG_DIR/board.toml"
}

install_quadlet_unit() {
    install -d -o root -g root -m 0755 "$(dirname "$QUADLET_PATH")"
    python3 - "$SOURCE/examples/systemd/vikunja-agent-mcp.container" "$QUADLET_PATH" <<'PY'
import sys
from pathlib import Path

src = Path(sys.argv[1]).read_text(encoding="utf-8")
replacements = [
    (
        "# Environment=VIKUNJA_MCP_CONFIG=/etc/vikunja/board.toml",
        "Environment=VIKUNJA_MCP_CONFIG=/etc/vikunja/board.toml",
    ),
    (
        "# Volume=/etc/vikunja-agent-mcp/board.toml:/etc/vikunja/board.toml:ro",
        "Volume=/etc/vikunja-agent-mcp/board.toml:/etc/vikunja/board.toml:ro",
    ),
]
out = src
for old, new in replacements:
    if out.count(old) != 1:
        raise SystemExit(f"expected exactly 1 occurrence of: {old}")
    out = out.replace(old, new, 1)
Path(sys.argv[2]).write_text(out, encoding="utf-8")
PY
    chown root:root "$QUADLET_PATH"
    chmod 0644 "$QUADLET_PATH"
}

phase_a_real_v060() {
    step "Phase A: real gh attestation verify and v0.6.0 under Quadlet"
    if [ -e "$MAPPING" ] || [ -e "$TRIAL/bin/gh" ]; then
        fail "Phase B substitutes must not exist during Phase A"
    fi
    install -d -m 0700 "$TRIAL" "$TRIAL/build" "$TRIAL/images"
    GATEWAY_IP=$(resolve_bridge_gateway)
    echo "Podman default bridge gateway: $GATEWAY_IP"

    gh attestation verify "oci://${IMAGE}:${BASE_VERSION}" \
        --repo "$REPO" \
        --bundle-from-oci \
        --signer-workflow "$SIGNER_WORKFLOW" \
        --source-ref "refs/tags/v${BASE_VERSION}" \
        --format json >"$TRIAL/v060-attestation.json"
    BASE_DIGEST=$(parse_verified_digest "$TRIAL/v060-attestation.json")
    echo "Verified ${IMAGE}:${BASE_VERSION} digest: $BASE_DIGEST"

    if gh attestation verify "oci://${IMAGE}@${BASE_DIGEST}" \
        --repo "$REPO" \
        --bundle-from-oci \
        --signer-workflow "$SIGNER_WORKFLOW" \
        --source-ref "refs/tags/v${WRONG_VERSION}" \
        --format json >"$TRIAL/neg-out" 2>"$TRIAL/neg-err"; then
        fail "gh attestation verify accepted wrong source-ref refs/tags/v${WRONG_VERSION}"
    fi
    python3 - "$TRIAL/neg-err" "$WRONG_VERSION" "$BASE_VERSION" <<'PY'
import re
import sys
from pathlib import Path

text = Path(sys.argv[1]).read_text(encoding="utf-8").strip()
if not text:
    raise SystemExit("negative attestation check produced empty stderr")
infra_err = re.compile(
    r"(401|403|404|not found|connection refused|timeout|rate limit|"
    r"dial tcp|no such host|bad credentials|authentication|unauthorized|forbidden|EOF)",
    re.IGNORECASE,
)
if infra_err.search(text):
    raise SystemExit(f"negative check failed due to infra/auth error, not tag mismatch: {text}")
mismatch = re.compile(
    rf"(v{re.escape(sys.argv[2])}|v{re.escape(sys.argv[3])}|"
    r"source[- ]?(?:repository[- ]?)?ref|certificate identity|predicate)",
    re.IGNORECASE,
)
if not mismatch.search(text):
    raise SystemExit(f"negative check stderr did not indicate tag mismatch: {text}")
PY
    echo "ok: gh attestation verify rejected wrong source-ref refs/tags/v${WRONG_VERSION}"

    podman pull --quiet "${IMAGE}@${BASE_DIGEST}"
    podman tag "${IMAGE}@${BASE_DIGEST}" "$CURRENT_TAG"
    [ "$(image_version "$CURRENT_TAG")" = "$BASE_VERSION" ] ||
        fail "pulled image label mismatch: expected $BASE_VERSION, got $(image_version "$CURRENT_TAG")"
    BASE_IMAGE_ID=$(image_id "$CURRENT_TAG")

    install -d -o root -g root -m 0755 "$CONFIG_DIR"
    python3 - "$CONFIG_DIR/vikunja_token" "$CONFIG_DIR/auth_token" <<'PY'
import os
import secrets
import sys

for path in sys.argv[1:]:
    token = secrets.token_urlsafe(32)
    fd = os.open(path, os.O_CREAT | os.O_EXCL | os.O_WRONLY, 0o600)
    try:
        os.write(fd, (token + "\n").encode("utf-8"))
    finally:
        os.close(fd)
    os.chown(path, 65532, 65532)
PY
    (
        umask 077
        printf 'VIKUNJA_URL=http://%s:%s\nVIKUNJA_USERNAME=trial\n' \
            "$GATEWAY_IP" "$STUB_PORT" >"$CONFIG_DIR/env"
    )
    chown root:root "$CONFIG_DIR/env"
    chmod 0600 "$CONFIG_DIR/env"
    write_board_toml $'[claims]\nquiet_after = "24h"'

    write_vikunja_stub
    systemd-run --quiet --unit="${STUB_UNIT%.service}" \
        python3 "$TRIAL/vikunja_stub.py" "$GATEWAY_IP" "$STUB_PORT" "$CONFIG_DIR/vikunja_token"
    wait_for 15 systemctl is-active --quiet "$STUB_UNIT"
    wait_for 15 bash -c "ss -ltn | grep -Fq '${GATEWAY_IP}:${STUB_PORT}'"

    install_quadlet_unit
    systemctl daemon-reload
    systemctl start "$UNIT"
    wait_for 60 check_healthz
    [ "$(http_status "${HEALTH_URL}/readyz")" = "401" ] ||
        fail "unauthenticated /readyz did not return 401"
    [ "$(http_status "http://${GATEWAY_IP}:${STUB_PORT}/api/v2/token/test")" = "401" ] ||
        fail "unauthenticated stub Vikunja /api/v2/token/test did not return 401"
    wait_for 30 check_readyz
    echo "ok: real v${BASE_VERSION} running under Quadlet with /healthz and /readyz 200"
}

build_candidate() { # VERSION MODE (ok|fail-ready)
    local ver="$1" mode="$2"
    local dir="$TRIAL/build/$ver"
    install -d -m 0700 "$dir"
    cp "$BIN_DIR/vikunja-agent-mcp" "$dir/vikunja-agent-mcp"
    if [ "$mode" = "ok" ]; then
        cat >"$dir/Containerfile" <<EOF
FROM ${DISTROLESS_BASE}
LABEL org.opencontainers.image.version="${ver}"
COPY vikunja-agent-mcp /usr/local/bin/vikunja-agent-mcp
USER 65532:65532
ENTRYPOINT ["/usr/local/bin/vikunja-agent-mcp"]
EOF
    else
        cp "$BIN_DIR/fail-ready" "$dir/fail-ready"
        cat >"$dir/Containerfile" <<EOF
FROM ${DISTROLESS_BASE}
LABEL org.opencontainers.image.version="${ver}"
COPY vikunja-agent-mcp /usr/local/bin/vikunja-agent-mcp
COPY fail-ready /usr/local/bin/fail-ready
USER 65532:65532
ENTRYPOINT ["/usr/local/bin/fail-ready"]
EOF
    fi
    podman build --quiet --tag "localhost/trial-candidate:${ver}" "$dir"
    local cid digest
    cid=$(image_id "localhost/trial-candidate:${ver}")
    podman push --quiet --digestfile "$TRIAL/digest-${ver}" \
        "localhost/trial-candidate:${ver}" "oci:${TRIAL}/images:${ver}"
    podman rmi "localhost/trial-candidate:${ver}" >/dev/null
    digest=$(cat "$TRIAL/digest-${ver}")
    printf '%s\n' "$cid" >"$TRIAL/id-${ver}"
    python3 - "$TRIAL/attested.json" "$TRIAL/statement-${ver}.json" "$IMAGE" "$REPO" "$SIGNER_WORKFLOW" "$ver" "$digest" <<'PY'
import json
import sys
from pathlib import Path

attested_path = Path(sys.argv[1])
statement_path = Path(sys.argv[2])
image, repo, signer, ver, digest = sys.argv[3:8]
digest_hex = digest.removeprefix("sha256:")
statement = [
    {
        "verificationResult": {
            "statement": {
                "subject": [
                    {
                        "name": image,
                        "digest": {"sha256": digest_hex},
                    }
                ]
            }
        }
    }
]
statement_path.write_text(json.dumps(statement) + "\n", encoding="utf-8")
entries = json.loads(attested_path.read_text(encoding="utf-8")) if attested_path.is_file() else {}
entries[ver] = {
    "argv": [
        "attestation",
        "verify",
        f"oci://{image}:{ver}",
        "--repo",
        repo,
        "--bundle-from-oci",
        "--signer-workflow",
        signer,
        "--source-ref",
        f"refs/tags/v{ver}",
        "--format",
        "json",
    ],
    "statement_file": str(statement_path),
}
attested_path.write_text(json.dumps(entries) + "\n", encoding="utf-8")
PY
}

phase_b_setup_substitutes() {
    step "Phase B: local OCI registry and fail-closed fake gh (strictly after v0.6.0 pull)"
    cat <<'TEXT'
Substitutes used only for Phase B local candidate images:
- candidates 90.0.1 (valid) and 90.0.2 (passes check-config, fails /readyz)
- local OCI registry on 127.0.0.1:5000 mapped via registries.conf.d
- /var/lib/vikunja-agent-mcp-trial/bin/gh (exact 12-arg allowlist, via PATH only on upgrade)
Real v0.6.0 was already verified with real gh and pulled from ghcr.io in Phase A.
TEXT
    install -o root -g root -m 0755 "$BIN_DIR/vikunja-agent-mcp-updater" "$UPDATER_BIN"
    build_candidate "$CANDIDATE_OK" ok
    build_candidate "$CANDIDATE_BAD_READY" fail-ready
    CANDIDATE_OK_ID=$(cat "$TRIAL/id-${CANDIDATE_OK}")

    write_registry_server
    systemd-run --quiet --unit="${REGISTRY_UNIT%.service}" \
        python3 "$TRIAL/registry.py" "$TRIAL/images" "$REGISTRY_PORT"
    wait_for 30 curl --silent --fail --output /dev/null "http://127.0.0.1:${REGISTRY_PORT}/v2/"

    install -d /etc/containers/registries.conf.d
    cat >"$MAPPING" <<EOF
[[registry]]
prefix = "${IMAGE}"
location = "127.0.0.1:${REGISTRY_PORT}/vikunja-agent-mcp"
insecure = true
EOF
    write_fake_gh

    if "$TRIAL/bin/gh" attestation verify "oci://${IMAGE}:90.9.9" \
        --repo "$REPO" --bundle-from-oci --signer-workflow "$SIGNER_WORKFLOW" \
        --source-ref refs/tags/v90.9.9 --format json >/dev/null 2>&1; then
        fail "fake gh accepted unallowlisted version 90.9.9"
    fi
    if "$TRIAL/bin/gh" attestation verify "oci://${IMAGE}:${CANDIDATE_OK}" \
        --repo "$REPO" --bundle-from-oci --signer-workflow "$SIGNER_WORKFLOW" \
        --source-ref "refs/tags/v${WRONG_VERSION}" --format json >/dev/null 2>&1; then
        fail "fake gh accepted wrong source-ref for ${CANDIDATE_OK}"
    fi
}

run_pty_upgrade() { # ANSWER ARGS...  (returns command exit code; CR-stripped output in $TRIAL/message)
    local answer="$1"
    shift
    local cmd rc=0
    cmd=$(printf '%q ' "$UPDATER_BIN" upgrade "$@")
    env "PATH=${TRIAL}/bin:${PATH}" script --quiet --return --command "$cmd" /dev/null \
        <<<"$answer" >"$TRIAL/raw" 2>&1 || rc=$?
    tr -d '\r' <"$TRIAL/raw" >"$TRIAL/message"
    return "$rc"
}

expect_contains() { # TEXT
    grep -Fq -- "$1" "$TRIAL/message" ||
        fail "expected output containing '$1', got: $(cat "$TRIAL/message")"
}

verify_healthy_pair() {
    wait_for 30 check_healthz
    wait_for 30 check_readyz
}

run_scenarios() {
    step "Scenario 1: invalid bind-mounted board.toml rejected before stopping v${BASE_VERSION}"
    local before_state after_state digest_ok digest_bad rc
    digest_ok=$(cat "$TRIAL/digest-${CANDIDATE_OK}")
    digest_bad=$(cat "$TRIAL/digest-${CANDIDATE_BAD_READY}")
    before_state=$(podman container inspect --format '{{.Id}} {{.State.Pid}} {{.State.StartedAt}}' "$CONTAINER")

    write_board_toml 'unknown_trial_key = true'
    rc=0
    run_pty_upgrade y "$CANDIDATE_OK" --digest "$digest_ok" --health-timeout 30s || rc=$?
    [ "$rc" -ne 0 ] || fail "upgrade accepted invalid board.toml"
    expect_contains "candidate config validation failed (running service untouched)"
    expect_contains "unknown_trial_key"
    after_state=$(podman container inspect --format '{{.Id}} {{.State.Pid}} {{.State.StartedAt}}' "$CONTAINER")
    [ "$after_state" = "$before_state" ] || fail "running container changed: before='$before_state' after='$after_state'"
    [ "$(image_id "$CURRENT_TAG")" = "$BASE_IMAGE_ID" ] || fail ":current tag changed after rejected config"
    if podman image exists "$PREVIOUS_TAG"; then fail ":previous tag created after rejected config"; fi
    verify_healthy_pair
    write_board_toml $'[claims]\nquiet_after = "24h"'
    echo "ok: invalid board.toml rejected with container PID/StartedAt unchanged"

    step "Scenario 2: non-interactive refusal, decline, and valid PTY upgrade (${BASE_VERSION} -> ${CANDIDATE_OK})"
    rc=0
    printf 'y\n' | env "PATH=${TRIAL}/bin:${PATH}" "$UPDATER_BIN" upgrade "$CANDIDATE_OK" \
        --digest "$digest_ok" --health-timeout 30s >"$TRIAL/message" 2>&1 || rc=$?
    [ "$rc" -ne 0 ] || fail "piped non-interactive upgrade succeeded"
    expect_contains "refusing non-interactive upgrade"

    rc=0
    run_pty_upgrade n "$CANDIDATE_OK" --digest "$digest_ok" --health-timeout 30s || rc=$?
    [ "$rc" -ne 0 ] || fail "declined upgrade succeeded"
    expect_contains "upgrade cancelled by operator"
    [ "$(image_id "$CURRENT_TAG")" = "$BASE_IMAGE_ID" ] || fail ":current tag changed after decline"
    if podman image exists "$PREVIOUS_TAG"; then fail ":previous tag created after decline"; fi

    run_pty_upgrade y "$CANDIDATE_OK" --digest "$digest_ok" --health-timeout 30s ||
        fail "valid upgrade failed: $(cat "$TRIAL/message")"
    expect_contains "Upgrade succeeded: running version ${CANDIDATE_OK}"
    [ "$(image_id "$CURRENT_TAG")" = "$CANDIDATE_OK_ID" ] || fail ":current does not match ${CANDIDATE_OK}"
    [ "$(image_id "$PREVIOUS_TAG")" = "$BASE_IMAGE_ID" ] || fail ":previous does not match ${BASE_VERSION}"
    [ "$(podman container inspect --format '{{.Image}}' "$CONTAINER")" = "$CANDIDATE_OK_ID" ] ||
        fail "running container image does not match ${CANDIDATE_OK}"
    verify_healthy_pair
    "$UPDATER_BIN" doctor || fail "doctor failed after valid upgrade"
    echo "ok: valid upgrade swapped :current/:previous and doctor passed"

    step "Scenario 3: explicit rollback (${CANDIDATE_OK} -> ${BASE_VERSION})"
    "$UPDATER_BIN" rollback --health-timeout 30s >"$TRIAL/message" 2>&1 ||
        fail "explicit rollback failed: $(cat "$TRIAL/message")"
    expect_contains "Rollback succeeded: running version ${BASE_VERSION}"
    [ "$(image_id "$CURRENT_TAG")" = "$BASE_IMAGE_ID" ] || fail ":current does not match ${BASE_VERSION} after rollback"
    [ "$(image_id "$PREVIOUS_TAG")" = "$CANDIDATE_OK_ID" ] || fail ":previous does not match ${CANDIDATE_OK} after rollback"
    [ "$(podman container inspect --format '{{.Image}}' "$CONTAINER")" = "$BASE_IMAGE_ID" ] ||
        fail "running container image does not match ${BASE_VERSION} after rollback"
    verify_healthy_pair
    "$UPDATER_BIN" doctor || fail "doctor failed after explicit rollback"
    echo "ok: explicit rollback restored v${BASE_VERSION} and doctor passed"

    step "Scenario 4: failing-readiness candidate (${BASE_VERSION} -> ${CANDIDATE_BAD_READY}) auto-rolls back"
    rc=0
    run_pty_upgrade y "$CANDIDATE_BAD_READY" --digest "$digest_bad" --health-timeout 15s || rc=$?
    [ "$rc" -ne 0 ] || fail "failing-readiness upgrade succeeded"
    expect_contains "/readyz returned HTTP 503"
    expect_contains "automatically rolled back and verified healthy (running version: ${BASE_VERSION})"
    [ "$(image_id "$CURRENT_TAG")" = "$BASE_IMAGE_ID" ] || fail ":current not restored to ${BASE_VERSION}"
    [ "$(podman container inspect --format '{{.Image}}' "$CONTAINER")" = "$BASE_IMAGE_ID" ] ||
        fail "running container not restored to ${BASE_VERSION}"
    verify_healthy_pair
    echo "ok: failing-readiness candidate triggered automatic rollback to v${BASE_VERSION}"
}

main() {
    validate_args "$@"
    refuse_a_used_host
    phase_a_real_v060
    phase_b_setup_substitutes
    run_scenarios
    echo "TRIAL PASSED"
}

if [ "${BASH_SOURCE[0]}" = "$0" ]; then
    main "$@"
fi
