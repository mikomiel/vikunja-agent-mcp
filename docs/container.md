# Container image

`ghcr.io/mikomiel/vikunja-agent-mcp` holds the same program as the package on PyPI, for Linux on x86-64 and arm64. The image exists from the first release that contains it. The [GitHub releases](https://github.com/mikomiel/vikunja-agent-mcp/releases) list the versions.

A version tag has no `v`, as in `ghcr.io/mikomiel/vikunja-agent-mcp:X.Y.Z`. It does not move to another image. `latest` is the highest released version.

The image has no shell. The program runs as the user with the id 65532. It writes no files and needs no Linux capabilities, so run it with `--read-only --cap-drop=ALL`.

With Podman, write `podman` instead of `docker`. To use Podman as an ordinary user, read [Without root](#without-root) first: your token file needs one more option there.

## Run it from an MCP client

The client starts the container and talks to it over stdin and stdout. In Claude Code, for example, `.mcp.json`:

```json
{
  "mcpServers": {
    "vikunja-ticket": {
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

`-p 127.0.0.1:8000:8000` keeps the port on this machine. The server speaks plain HTTP, so put a proxy with TLS in front of it before others can reach it. See [HTTP transport](http.md) for the client entry, the security rules and the health routes, and [Traefik with Docker labels](reverse-proxy.md#traefik-with-docker-labels) for a proxy on the same container network.

## Check where an image comes from

Each image has an attestation that names the workflow and the commit that built it. Each GitHub release includes the immutable `ghcr.io/mikomiel/vikunja-agent-mcp:X.Y.Z@sha256:<digest>` reference and the exact command to verify it. With the [GitHub CLI](https://cli.github.com/):

```sh
gh attestation verify oci://ghcr.io/mikomiel/vikunja-agent-mcp:X.Y.Z@sha256:<digest> \
  --repo mikomiel/vikunja-agent-mcp \
  --bundle-from-oci \
  --signer-workflow mikomiel/vikunja-agent-mcp/.github/workflows/release.yml \
  --source-ref refs/tags/vX.Y.Z
```

## Run as a systemd service with Podman Quadlet

For a long-running HTTP deployment on Linux, run the image through a Podman Quadlet unit that points at the local tag `localhost/vikunja-agent-mcp:current` with `Pull=never`. That keeps the unit file unchanged across upgrades and retains `localhost/vikunja-agent-mcp:previous` for rollback.

The sample unit is [`examples/systemd/vikunja-agent-mcp.container`](../examples/systemd/vikunja-agent-mcp.container). It runs with `--read-only`, `--cap-drop=ALL`, `NoNewPrivileges=true`, token files instead of token environment variables, and port `8000` bound to `127.0.0.1` for a TLS reverse proxy (see [HTTP transport](http.md)).

This unit and the steps below need root. For a service of your own user, see [Without root](#without-root).

### First setup

1. Create `/etc/vikunja-agent-mcp`, write the non-secret environment file (`VIKUNJA_URL`, `VIKUNJA_USERNAME`, and any optional settings such as `VIKUNJA_MCP_ALLOWED_HOSTS` or `VIKUNJA_TZ`), and create both token files readable by user `65532`:

   ```sh
   sudo install -d -o root -g root -m 0755 /etc/vikunja-agent-mcp
   sudo install -o root -g root -m 0600 /dev/null /etc/vikunja-agent-mcp/env
   sudo install -o 65532 -g 65532 -m 0600 /dev/null /etc/vikunja-agent-mcp/vikunja_token
   sudo install -o 65532 -g 65532 -m 0600 /dev/null /etc/vikunja-agent-mcp/auth_token
   # Put VIKUNJA_URL=https://vikunja.example.com and VIKUNJA_USERNAME=alex in /etc/vikunja-agent-mcp/env.
   # Write each token on a single line into its pre-created 0600 file.
   ```

2. Verify the release image attestation with pinned workflow and tag constraints, note the verified `sha256:...` digest from the JSON output, pull strictly by digest, and tag it as `:current`:

   ```sh
   gh attestation verify oci://ghcr.io/mikomiel/vikunja-agent-mcp:X.Y.Z \
     --repo mikomiel/vikunja-agent-mcp \
     --bundle-from-oci \
     --signer-workflow mikomiel/vikunja-agent-mcp/.github/workflows/release.yml \
     --source-ref refs/tags/vX.Y.Z \
     --format json
   sudo podman pull ghcr.io/mikomiel/vikunja-agent-mcp@sha256:DIGEST
   sudo podman tag ghcr.io/mikomiel/vikunja-agent-mcp@sha256:DIGEST localhost/vikunja-agent-mcp:current
   ```

3. Install the Quadlet file, reload systemd, start the unit, and verify both health endpoints:

   ```sh
   sudo install -D -o root -g root -m 0644 examples/systemd/vikunja-agent-mcp.container \
     /etc/containers/systemd/vikunja-agent-mcp.container
   sudo systemctl daemon-reload
   sudo systemctl start vikunja-agent-mcp.service
   curl -fsS http://127.0.0.1:8000/healthz
   sudo sed 's/^/header = "Authorization: Bearer /; s/$/"/' /etc/vikunja-agent-mcp/auth_token | \
     curl -fsS -K - http://127.0.0.1:8000/readyz
   ```

### Migrate from `podman run` to Quadlet

1. Record the current container's mounts, published ports, and configured env keys (URL, username, optional board config, CA file, and allowed hosts):

   ```sh
   sudo podman inspect vikunja-agent-mcp --format '{{json .Mounts}}'
   sudo podman inspect vikunja-agent-mcp --format '{{json .NetworkSettings.Ports}}'
   sudo podman inspect vikunja-agent-mcp --format '{{json .Config.Env}}' | jq -r '(. // [])[] | split("=")[0]'
   ```

   This prints environment variable names without values; if you inspect raw `Config.Env` to copy non-secret settings (such as `VIKUNJA_URL` or `VIKUNJA_USERNAME`), do it in a private terminal and do not paste token values into logs or shell history. Move `VIKUNJA_TOKEN` and `VIKUNJA_MCP_AUTH_TOKEN` into `/etc/vikunja-agent-mcp/vikunja_token` and `/etc/vikunja-agent-mcp/auth_token` owned by `65532:65532` with mode `0600`.
2. Write the remaining settings into `/etc/vikunja-agent-mcp/env` (mode `0600`, owned by `root:root`).
3. Verify, pull, and tag the release image you are migrating to as `localhost/vikunja-agent-mcp:current` (step 2 of [First setup](#first-setup)). If you want an immediate fallback tag, also tag the currently running image ID as `localhost/vikunja-agent-mcp:previous`.
4. Stop and remove the old container, then install and start the Quadlet unit:

   ```sh
   sudo podman stop vikunja-agent-mcp
   sudo podman rm vikunja-agent-mcp
   sudo install -D -o root -g root -m 0644 examples/systemd/vikunja-agent-mcp.container \
     /etc/containers/systemd/vikunja-agent-mcp.container
   sudo systemctl daemon-reload
   sudo systemctl start vikunja-agent-mcp.service
   curl -fsS http://127.0.0.1:8000/healthz
   ```

### Manual update without the updater

1. Verify the target release attestation with pinned flags and pull by the verified immutable digest:

   ```sh
   gh attestation verify oci://ghcr.io/mikomiel/vikunja-agent-mcp:X.Y.Z \
     --repo mikomiel/vikunja-agent-mcp \
     --bundle-from-oci \
     --signer-workflow mikomiel/vikunja-agent-mcp/.github/workflows/release.yml \
     --source-ref refs/tags/vX.Y.Z \
     --format json
   sudo podman pull ghcr.io/mikomiel/vikunja-agent-mcp@sha256:DIGEST
   ```

2. Validate configuration in the candidate image before stopping the running service (add any optional `board.toml` or `ca.pem` mounts and variables that your unit uses):

   ```sh
   sudo podman run --rm --network none --read-only --cap-drop=ALL \
     --env-file /etc/vikunja-agent-mcp/env \
     -e VIKUNJA_MCP_TRANSPORT=http \
     -e VIKUNJA_MCP_HOST=0.0.0.0 \
     -e VIKUNJA_MCP_PORT=8000 \
     -e VIKUNJA_TOKEN_FILE=/run/secrets/vikunja_token \
     -e VIKUNJA_MCP_AUTH_TOKEN_FILE=/run/secrets/vikunja_mcp_auth_token \
     -v /etc/vikunja-agent-mcp/vikunja_token:/run/secrets/vikunja_token:ro \
     -v /etc/vikunja-agent-mcp/auth_token:/run/secrets/vikunja_mcp_auth_token:ro \
     ghcr.io/mikomiel/vikunja-agent-mcp@sha256:DIGEST check-config
   ```

3. Move `:previous` to the current image, move `:current` to the candidate, restart the unit, and verify `/healthz` and `/readyz`:

   ```sh
   sudo podman tag localhost/vikunja-agent-mcp:current localhost/vikunja-agent-mcp:previous
   sudo podman tag ghcr.io/mikomiel/vikunja-agent-mcp@sha256:DIGEST localhost/vikunja-agent-mcp:current
   sudo systemctl restart vikunja-agent-mcp.service
   curl -fsS http://127.0.0.1:8000/healthz
   sudo sed 's/^/header = "Authorization: Bearer /; s/$/"/' /etc/vikunja-agent-mcp/auth_token | \
     curl -fsS -K - http://127.0.0.1:8000/readyz
   ```

### Manual rollback without the updater

1. Check which version is tagged as `:previous`:

   ```sh
   sudo podman image inspect --format '{{index .Config.Labels "org.opencontainers.image.version"}}' \
     localhost/vikunja-agent-mcp:previous
   ```

2. Point `:current` back at `:previous`, restart the unit, and verify `/healthz` and `/readyz`:

   ```sh
   sudo podman tag localhost/vikunja-agent-mcp:previous localhost/vikunja-agent-mcp:current
   sudo systemctl restart vikunja-agent-mcp.service
   curl -fsS http://127.0.0.1:8000/healthz
   sudo sed 's/^/header = "Authorization: Bearer /; s/$/"/' /etc/vikunja-agent-mcp/auth_token | \
     curl -fsS -K - http://127.0.0.1:8000/readyz
   ```

### Automated helper (`vikunja-agent-mcp-updater`)

The standalone CLI `cmd/vikunja-agent-mcp-updater` wraps these steps with mandatory pinned `gh attestation verify`, interactive terminal confirmation, pre-restart `check-config` inside the candidate image, automatic rollback on restart or readiness failure, and read-only diagnostics.

It reads token and config files only from bind mounts, and it stops before it changes the service when the container has a named volume, or when a file that a setting names is a Podman secret or is on a tmpfs. For such a container, use the manual steps above.

Install it with Go 1.27.5 or later using a pinned release tag `vX.Y.Z` (never `@latest`):

```sh
go install github.com/mikomiel/vikunja-agent-mcp/cmd/vikunja-agent-mcp-updater@vX.Y.Z
```

Run it as root, with its full path if `sudo` does not find it:

```sh
vikunja-agent-mcp-updater doctor
vikunja-agent-mcp-updater upgrade X.Y.Z [--digest sha256:DIGEST]
vikunja-agent-mcp-updater rollback
```

For another unit name, container name or port, see the flags in `vikunja-agent-mcp-updater doctor --help`.

There is no flag to skip attestation verification, candidate `check-config`, or interactive confirmation on `upgrade`.

## Without root

Rootless Podman runs the same image as an ordinary user. The user 65532 of the container is then not you, so it cannot read your token file with mode 600. `--userns=keep-id:uid=65532,gid=65532` makes your user the user 65532 inside the container. The file stays yours and needs no `chown`. In return, the program runs with your user id on the host. With the token in `VIKUNJA_TOKEN` instead of a file, you do not need this option.

```sh
podman run -i --rm --read-only --cap-drop=ALL \
  --userns=keep-id:uid=65532,gid=65532 \
  -e VIKUNJA_URL -e VIKUNJA_USERNAME \
  -v ~/.config/vikunja-agent-mcp/vikunja_token:/run/secrets/vikunja_token:ro \
  -e VIKUNJA_TOKEN_FILE=/run/secrets/vikunja_token \
  ghcr.io/mikomiel/vikunja-agent-mcp:latest
```

In the config of an MCP client, write the full path instead of `~`.

For a service over HTTP, use the sample unit [`examples/systemd/vikunja-agent-mcp-user.container`](../examples/systemd/vikunja-agent-mcp-user.container):

1. Create the files. Put `VIKUNJA_URL` and `VIKUNJA_USERNAME` in `env`, and one token on a single line in each token file:

   ```sh
   install -d -m 0700 ~/.config/vikunja-agent-mcp
   install -m 0600 /dev/null ~/.config/vikunja-agent-mcp/env
   install -m 0600 /dev/null ~/.config/vikunja-agent-mcp/vikunja_token
   install -m 0600 /dev/null ~/.config/vikunja-agent-mcp/auth_token
   ```

2. Verify, pull and tag the image as in step 2 of [First setup](#first-setup), but without `sudo`. Your user has its own images, so an image that root pulled is not there.
3. Install and start the unit. It needs no `systemctl --user enable`: Podman reads `WantedBy=default.target` and enables it at `daemon-reload`. `enable-linger` starts your services at boot and keeps them running after you log out:

   ```sh
   install -D -m 0644 examples/systemd/vikunja-agent-mcp-user.container \
     ~/.config/containers/systemd/vikunja-agent-mcp.container
   systemctl --user daemon-reload
   systemctl --user start vikunja-agent-mcp.service
   loginctl enable-linger
   curl -fsS http://127.0.0.1:8000/healthz
   sed 's/^/header = "Authorization: Bearer /; s/$/"/' ~/.config/vikunja-agent-mcp/auth_token | \
     curl -fsS -K - http://127.0.0.1:8000/readyz
   ```

- **Vikunja on the same machine:** use `http://169.254.1.2:3456` as `VIKUNJA_URL`. Inside the container, Podman gives the machine this address. If that Vikunja listens only on `127.0.0.1`, also add `--network=pasta:--map-host-loopback,169.254.1.2`, or remove the `#` from the `Network=` line in the unit. The container can then reach every service on the loopback address of the machine.
- **SELinux (Fedora, RHEL):** write `:ro,z` instead of `:ro` for each mounted file. `:ro,Z` allows only one container, and the `check-config` command of an update mounts the same files while the service runs.
- **Slow start:** if the unit always needs about 90 seconds to start, see the `[Quadlet]` lines in the sample unit.
- **Updates:** `vikunja-agent-mcp-updater` works only with the service of root. Follow [Manual update](#manual-update-without-the-updater) without `sudo`, with `systemctl --user` and with your paths. Add `--userns=keep-id:uid=65532,gid=65532` to the `check-config` command. The [manual rollback](#manual-rollback-without-the-updater) changes in the same way.

The command and the unit were run with version 0.9.0 on Podman 5.4.2 and 6.2.1, in test containers with a simulated Vikunja. There, root ran `enable-linger` for the user, and the image came from a local file. Not run: SELinux, a complete update or rollback, and rootless Docker, which has no `keep-id` according to its documentation.
