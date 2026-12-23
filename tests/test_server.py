"""The installed command and the server report this package's version."""

import asyncio
from importlib.metadata import version

import pytest
from fastmcp import Client

from vikunja_agent_mcp import server

VERSION = version("vikunja-agent-mcp")


def test_version_option_answers_without_configuration(
    monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
) -> None:
    monkeypatch.setattr("sys.argv", ["vikunja-agent-mcp", "--version"])
    with pytest.raises(SystemExit) as stopped:
        server.main()
    assert stopped.value.code == 0
    assert capsys.readouterr().out == f"vikunja-agent-mcp {VERSION}\n"


def test_clients_see_this_package_and_version() -> None:
    async def server_info():
        async with Client(server.build_server()) as client:
            return client.server_info

    info = asyncio.run(server_info())
    assert (info.name, info.version) == ("vikunja-agent-mcp", VERSION)
