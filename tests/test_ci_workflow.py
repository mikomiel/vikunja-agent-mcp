"""Runs the contract step of ci.yml with a stand-in for Python."""

import os
import subprocess
import textwrap
from pathlib import Path

import pytest

WORKFLOW = Path(__file__).parents[1] / ".github" / "workflows" / "ci.yml"
STEP = "      - name: Run the contract cases over stdio and HTTP\n        run: |\n"
PYTHON = """#!/bin/sh
case " $* " in
  *" --http "*) echo "ran http"; exit "$HTTP_CODE" ;;
  *) echo "ran stdio"; exit "$STDIO_CODE" ;;
esac
"""


@pytest.mark.parametrize(("stdio", "http"), [(0, 0), (1, 0), (0, 1), (1, 1)])
def test_the_contract_step_fails_when_a_transport_fails(
    tmp_path: Path, stdio: int, http: int
) -> None:
    script = textwrap.dedent(WORKFLOW.read_text().split(STEP)[1].split("\n\n")[0])
    python = tmp_path / "python"
    python.write_text(PYTHON)
    python.chmod(0o755)
    env = {
        "PATH": f"{tmp_path}:{os.environ['PATH']}",
        "RUNNER_TEMP": str(tmp_path),
        "STDIO_CODE": str(stdio),
        "HTTP_CODE": str(http),
    }
    # GitHub runs a step with `bash -e`.
    done = subprocess.run(
        ["bash", "-e", "-c", script], env=env, capture_output=True, text=True, check=False
    )
    assert done.returncode == (1 if stdio or http else 0), done.stderr
    assert done.stdout.splitlines() == ["ran stdio", "Over HTTP:", "ran http"]
