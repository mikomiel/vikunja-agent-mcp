"""The wheels of a release: what PyPI, the installer and the release check read."""

import base64
import hashlib
import json
import re
import sys
import zipfile
from pathlib import Path

sys.path.insert(0, str(Path(__file__).parents[1] / "scripts"))
import build_wheels  # noqa: E402

PLATFORM = "manylinux_2_17_x86_64.musllinux_1_2_x86_64"
README = "See [the settings](docs/configuration.md#accounts), [here](#here) and [there](https://example.com/a)."


def made(out: Path, epoch: int = 1_800_000_000, platform: str = PLATFORM) -> Path:
    licenses = {"LICENSE": b"text", "third_party/go/LICENSE": b"more text"}
    return build_wheels.wheel(out, "1.2.3", platform, b"program", licenses, README, epoch)


def test_the_release_check_reads_the_name_of_every_wheel():
    # The pattern of merge-guard's release-finalize: project, version and three tags.
    pattern = re.compile(r"([^-]+)-([^-]+)(?:-[^-]+)?(?:-[^-]+){3}\.whl")
    for platform in build_wheels.PLATFORMS.values():
        match = pattern.fullmatch(f"vikunja_agent_mcp-1.2.3-py3-none-{platform}.whl")
        assert match and match[1] == "vikunja_agent_mcp" and match[2] == "1.2.3"


def test_a_wheel_holds_the_program_its_licenses_and_true_hashes(tmp_path: Path):
    with zipfile.ZipFile(made(tmp_path)) as archive:
        program = archive.getinfo("vikunja_agent_mcp-1.2.3.data/scripts/vikunja-agent-mcp")
        assert program.external_attr >> 16 == 0o100755
        info = "vikunja_agent_mcp-1.2.3.dist-info"
        assert archive.read(f"{info}/licenses/third_party/go/LICENSE") == b"more text"
        assert "Tag: py3-none-musllinux_1_2_x86_64" in archive.read(f"{info}/WHEEL").decode()
        record = archive.read(f"{info}/RECORD").decode().splitlines()
        assert [line.split(",")[0] for line in record] == archive.namelist()
        for line in record[:-1]:
            name, digest, size = line.split(",")
            content = archive.read(name)
            expected = base64.urlsafe_b64encode(hashlib.sha256(content).digest()).rstrip(b"=")
            assert digest == f"sha256={expected.decode()}"
            assert int(size) == len(content)


def test_windows_gets_its_tag_and_a_program_that_it_can_start(tmp_path: Path):
    script = "vikunja_agent_mcp-1.2.3.data/scripts/vikunja-agent-mcp"
    # An installer asks for the tag of sysconfig.get_platform(): win-amd64 or win-arm64.
    windows = {"amd64": "win_amd64", "arm64": "win_arm64"}
    for (system, arch), platform in build_wheels.PLATFORMS.items():
        with zipfile.ZipFile(made(tmp_path, platform=platform)) as archive:
            names = archive.namelist()
            tags = archive.read("vikunja_agent_mcp-1.2.3.dist-info/WHEEL").decode()
        if system == "windows":
            assert names[0] == f"{script}.exe"
            assert re.findall("^Tag: (.+)$", tags, re.M) == [f"py3-none-{windows.pop(arch)}"]
        else:
            assert names[0] == script
    assert not windows  # Both were built.


def test_one_input_gives_one_file(tmp_path: Path):
    for folder in ("first", "second"):
        (tmp_path / folder).mkdir()
    first, second = made(tmp_path / "first"), made(tmp_path / "second")
    assert first.read_bytes() == second.read_bytes()


def test_links_in_the_description_lead_to_the_release(tmp_path: Path):
    with zipfile.ZipFile(made(tmp_path)) as archive:
        metadata = archive.read("vikunja_agent_mcp-1.2.3.dist-info/METADATA").decode()
    assert f"{build_wheels.SOURCE}/blob/v1.2.3/docs/configuration.md#accounts)" in metadata
    assert metadata.startswith("Metadata-Version: 2.4\nName: vikunja-agent-mcp\nVersion: 1.2.3\n")
    assert "[here](#here)" in metadata
    assert "[there](https://example.com/a)" in metadata


def test_the_description_names_the_entry_in_the_mcp_registry():
    # The registry refuses a PyPI version without this line, and a published version cannot change.
    name = json.loads((build_wheels.ROOT / "server.json").read_text(encoding="utf-8"))["name"]
    readme = (build_wheels.ROOT / "README.md").read_text(encoding="utf-8")
    assert f"<!-- mcp-name: {name} -->" in build_wheels.description(readme, "1.2.3").splitlines()
