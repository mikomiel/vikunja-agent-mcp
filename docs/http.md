# HTTP transport

The server uses stdio unless you set `VIKUNJA_MCP_TRANSPORT=http`. Then it serves MCP at `/mcp`, by default on `127.0.0.1:8000`. `VIKUNJA_MCP_HOST` and `VIKUNJA_MCP_PORT` change the address. All [environment variables](configuration.md#environment-variables) are in Configuration.

Use HTTP to run one shared server for several agents. Calls that write one description wait for each other inside one server process, and with stdio each client starts its own process.

## Start the server

```sh
export VIKUNJA_URL=https://vikunja.example.com
export VIKUNJA_USERNAME=alex
# VIKUNJA_TOKEN and VIKUNJA_MCP_AUTH_TOKEN come from your secret store.
VIKUNJA_MCP_TRANSPORT=http vikunja-agent-mcp
```

A client entry, here for Claude Code (`.mcp.json`):

```json
{
  "mcpServers": {
    "vikunja": {
      "type": "http",
      "url": "http://127.0.0.1:8000/mcp",
      "headers": { "Authorization": "Bearer ${VIKUNJA_MCP_AUTH_TOKEN}" }
    }
  }
}
```

## Security

- Over HTTP, everyone who can call the server acts with its Vikunja token. `VIKUNJA_MCP_AUTH_TOKEN` is one token for all callers: it does not tell them apart.
- With `VIKUNJA_MCP_AUTH_TOKEN` set, every request but `GET` and `HEAD` of [`/healthz`](#health-and-readiness) needs `Authorization: Bearer <that token>`, on loopback too. Without it, every program on the machine can use the server.
- Without `VIKUNJA_MCP_AUTH_TOKEN`, the server starts only when `VIKUNJA_MCP_HOST` is `localhost` or a loopback IP address and the address that it then listens on is loopback.
- `VIKUNJA_MCP_AUTH_TOKEN_FILE` gives the same token [as a file](configuration.md#tokens-from-files). Prefer a file on a host that you share with other people or services. Only the user that runs the server may read it, for example after `chmod 600`.
- The server speaks plain HTTP. Outside loopback, put a proxy with TLS in front of it.
- A request that arrives on a loopback address gets 403 when its `Host` header names neither loopback nor a host of `VIKUNJA_MCP_ALLOWED_HOSTS`. This stops DNS rebinding, where a web page makes a browser call the server under the name of that page.
- With `VIKUNJA_MCP_ALLOWED_HOSTS` set, that rule holds on every address. Without it, a request that arrives on another address can name any host.
- The [log](configuration.md#log) shows requests that were refused for their `Host` header or their token.

## Reverse proxy

A proxy with TLS on the same machine can forward the host name that the clients use. Leave the server on `127.0.0.1` and allow that name before you start it:

```sh
export VIKUNJA_MCP_ALLOWED_HOSTS=mcp.example.com
```

Several names have commas between them. Each one is a host name without a scheme, a port or a path. A request can name it with any port and in any case. There are no wildcards. The server does not start with this variable and without `VIKUNJA_MCP_AUTH_TOKEN` or `VIKUNJA_MCP_AUTH_TOKEN_FILE`. The clients then use `https://mcp.example.com/mcp`.

Caddy forwards the `Host` header and gets a certificate itself:

```caddyfile
mcp.example.com {
	reverse_proxy 127.0.0.1:8000
}
```

Nginx sends the address of the server as `Host` unless you set the header:

```nginx
server {
    listen 443 ssl;
    server_name mcp.example.com;
    ssl_certificate /path/to/cert.pem;
    ssl_certificate_key /path/to/key.pem;
    client_max_body_size 4m; # What the server takes. The default is 1m.

    location / {
        proxy_pass http://127.0.0.1:8000;
        proxy_set_header Host $host;
    }
}
```

It needs no `proxy_buffering off`: the server turns buffering off for its streams with the header `X-Accel-Buffering: no`.

Traefik forwards the `Host` header. In a file of its file provider, with the names of your entry point and certificate resolver:

```yaml
http:
  routers:
    vikunja-mcp:
      rule: "Host(`mcp.example.com`)"
      entryPoints: ["websecure"]
      service: vikunja-mcp
      tls:
        certResolver: "letsencrypt"
  services:
    vikunja-mcp:
      loadBalancer:
        servers:
          - url: "http://127.0.0.1:8000"
```

These examples also forward `/healthz`, which needs no token.

## Health and readiness

The HTTP transport has two routes for a monitor:

| Route | Token | Answer | What it proves |
|---|---|---|---|
| `GET /healthz` | none | 200 `ok` | The process serves HTTP. It does not ask Vikunja, so it says nothing about the address or the API tokens |
| `GET /readyz` | as `/mcp` | 200 `ok`, or 503 with a [code](configuration.md#log) | Vikunja answers at `VIKUNJA_URL` and takes each API token that the server can act with. It does not check the permissions of a token |

- Use `/healthz` to decide on a restart. A failed `/readyz` is a reason for an alert, not for a restart: a restart does not renew a token or bring Vikunja back.
- `/readyz` asks Vikunja once for each token, waits at most 10 seconds and keeps the answer for 30 seconds, so frequent probes add no load. A change can take that long to show.
- The body of a failed `/readyz` is only the code, such as `token` (an actor has no token), `http_401`, `network` or `timeout`. The [log](configuration.md#log) names the setting of the token.
- The rule about the `Host` header above applies to both routes. A probe of `http://127.0.0.1:8000/healthz` or `http://localhost:8000/healthz` passes it.
