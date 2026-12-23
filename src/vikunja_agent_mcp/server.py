"""The MCP server and its command line entry point."""

import argparse
from importlib.metadata import version

from fastmcp import FastMCP

NAME = "vikunja-agent-mcp"


def build_server() -> FastMCP:
    return FastMCP(NAME, version=version(NAME))


def main() -> None:
    parser = argparse.ArgumentParser(
        prog=NAME, description="MCP server for agents that track work in Vikunja."
    )
    parser.add_argument("--version", action="version", version=f"%(prog)s {version(NAME)}")
    parser.parse_args()
    build_server().run(show_banner=False)
