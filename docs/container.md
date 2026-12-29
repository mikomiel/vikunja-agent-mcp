# Container image

`ghcr.io/mikomiel/vikunja-agent-mcp` holds the same program as the package on PyPI, for Linux on x86-64 and arm64. The image exists from the first release that contains it. The [GitHub releases](https://github.com/mikomiel/vikunja-agent-mcp/releases) list the versions.

A version tag has no `v`, as in `ghcr.io/mikomiel/vikunja-agent-mcp:X.Y.Z`. It does not move to another image. `latest` is the highest released version.

The image has no shell. The program runs as the user with the id 65532. It writes no files and needs no Linux capabilities, so run it with `--read-only --cap-drop=ALL`.

## Run it from an MCP client

The client starts the container and talks to it over stdin and stdout. In Claude Code, for example, `.mcp.json`:

```json
{
  "mcpServers": {
    "vikunja": {
      "command": "docker",
      "args": [
        "run", "-i", "--rm", "--read-only", "--cap-drop=ALL",
        "-e", "VIKUNJA_URL", "-e", "VIKUNJA_TOKEN", "-e", "VIKUNJA_USERNAME",
        "ghcr.io/mikomiel/vikunja-agent-mcp:latest"
      ],
      "env": {
        "VIKUNJA_URL": "https://vikunja.example.com",
        "VIKUNJA_TOKEN": "${VIKUNJA_TOKEN}",
        "VIKUNJA_USERNAME": "alex"
      }
    }
  }
}
```

- Keep `-i`: without it the server gets no input and stops. Do not add `-t`.
- Always set `VIKUNJA_URL`. The default is `http://localhost:3456`, and inside the container `localhost` is the container itself. For a Vikunja in another container, put both on one network and use the name of that container.
- Pass every other [environment variable](configuration.md#environment-variables) that you use in the same way: its name after `-e`, its value in `env`.
- A config file needs a mount, such as `-v /path/to/board.toml:/etc/vikunja/board.toml:ro` with `-e VIKUNJA_MCP_CONFIG=/etc/vikunja/board.toml`.

## Pass the token

Write only the name, `-e VIKUNJA_TOKEN`. With `-e VIKUNJA_TOKEN=<token>`, other users of the machine can read the token in the list of processes. Even with the name alone, everyone who can use Docker on the machine can read it with `docker inspect`.

A file keeps the token out of both. Mount it and name it in `VIKUNJA_TOKEN_FILE`, instead of `VIKUNJA_TOKEN`:

```sh
docker run -i --rm --read-only --cap-drop=ALL \
  -e VIKUNJA_URL -e VIKUNJA_USERNAME \
  -v /path/to/token:/run/secrets/vikunja_token:ro \
  -e VIKUNJA_TOKEN_FILE=/run/secrets/vikunja_token \
  ghcr.io/mikomiel/vikunja-agent-mcp:latest
```

The user 65532 must be able to read the file. For a file with mode 600, make that user the owner: `sudo chown 65532 /path/to/token`. If the server cannot read the file, it starts, logs `permission denied`, and every call fails.

## HTTP

One container can serve several agents over HTTP. Inside a container the server has to listen on all addresses, and for that it requires `VIKUNJA_MCP_AUTH_TOKEN` or `VIKUNJA_MCP_AUTH_TOKEN_FILE`:

```sh
# The values of the variables without `=` come from your environment.
docker run -d --name vikunja-agent-mcp --read-only --cap-drop=ALL \
  -p 127.0.0.1:8000:8000 \
  -e VIKUNJA_MCP_TRANSPORT=http -e VIKUNJA_MCP_HOST=0.0.0.0 \
  -e VIKUNJA_URL -e VIKUNJA_USERNAME -e VIKUNJA_TOKEN -e VIKUNJA_MCP_AUTH_TOKEN \
  ghcr.io/mikomiel/vikunja-agent-mcp:latest
```

`-p 127.0.0.1:8000:8000` keeps the port on this machine. The server speaks plain HTTP, so put a proxy with TLS in front of it before others can reach it. See [HTTP transport](http.md) for the client entry, the security rules and the health routes.

## Check where an image comes from

Each image has an attestation that names the workflow and the commit that built it. Each GitHub release includes the immutable `ghcr.io/mikomiel/vikunja-agent-mcp:X.Y.Z@sha256:<digest>` reference and the exact command to verify it. With the [GitHub CLI](https://cli.github.com/):

```sh
gh attestation verify oci://ghcr.io/mikomiel/vikunja-agent-mcp:X.Y.Z@sha256:<digest> \
  --repo mikomiel/vikunja-agent-mcp \
  --bundle-from-oci \
  --signer-workflow mikomiel/vikunja-agent-mcp/.github/workflows/release.yml \
  --source-ref refs/tags/vX.Y.Z
```
