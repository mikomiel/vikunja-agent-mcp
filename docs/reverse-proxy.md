# Reverse proxies and tunnels

How to put the [HTTP transport](http.md) behind a proxy or a tunnel. Read [the security rules](http.md#security) first, and then only your case:

- Proxy: [Caddy](#caddy), [Nginx](#nginx), [Traefik](#traefik), [Traefik with Docker labels](#traefik-with-docker-labels), [HAProxy](#haproxy), [Apache](#apache)
- Any proxy: [several names](#several-names), [path prefix](#path-prefix), [health checks](#health-checks), [timeouts](#timeouts)
- Tunnel: [Cloudflare Tunnel](#cloudflare-tunnel), [Tailscale and WireGuard](#tailscale-and-wireguard)

The proxies were tested locally in December 2026 with Nginx 1.31.11, Caddy 2.11.9, Traefik 3.8.3, HAProxy 3.5.2, Apache 2.4.72 and version 0.9.0 of the [container image](container.md). The tests used their own certificates and ran in Podman. Docker Engine and Docker Compose were not tested.

For a proxy, set a token in `VIKUNJA_MCP_AUTH_TOKEN` or `VIKUNJA_MCP_AUTH_TOKEN_FILE`, and [allow the name](http.md#reverse-proxy) that the clients use:

```sh
export VIKUNJA_MCP_ALLOWED_HOSTS=mcp.example.com
```

The clients then use `https://mcp.example.com/mcp`. In the examples for Caddy, Nginx, Traefik, HAProxy and Apache, the proxy runs on the same machine as the server, which stays on `127.0.0.1`. They also forward `/healthz`, which needs no token.

A client that runs in a browser, on a page from another origin, is refused.

## Caddy

Caddy forwards the `Host` header and gets a certificate itself:

```caddyfile
mcp.example.com {
	reverse_proxy 127.0.0.1:8000
}
```

## Nginx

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

## Traefik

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

## Traefik with Docker labels

For a Traefik that reads Docker labels. The server is a container on a network that it shares with Traefik:

```yaml
services:
  vikunja-mcp:
    image: ghcr.io/mikomiel/vikunja-agent-mcp:latest
    read_only: true
    cap_drop: [ALL]
    environment:
      VIKUNJA_MCP_TRANSPORT: http
      VIKUNJA_MCP_HOST: 0.0.0.0
      VIKUNJA_MCP_ALLOWED_HOSTS: mcp.example.com
      VIKUNJA_MCP_AUTH_TOKEN: ${VIKUNJA_MCP_AUTH_TOKEN}
      VIKUNJA_URL: https://vikunja.example.com
      VIKUNJA_USERNAME: alex
      VIKUNJA_TOKEN: ${VIKUNJA_TOKEN}
    labels:
      - traefik.enable=true
      - traefik.http.routers.vikunja-mcp.rule=Host(`mcp.example.com`)
      - traefik.http.routers.vikunja-mcp.entrypoints=websecure
      - traefik.http.routers.vikunja-mcp.tls=true
      - traefik.http.services.vikunja-mcp.loadbalancer.server.port=8000
```

- Keep the port label. The image declares no port, so without the label every request gets 404.
- `VIKUNJA_MCP_HOST=0.0.0.0` lets Traefik reach the server from its own container.
- If Traefik runs in another Compose project, put both on one network: Compose gives each project its own.
- Add your certificate resolver as usual. Token files keep the tokens out of the environment: see [Pass the token](container.md#pass-the-token).

## HAProxy

HAProxy forwards the `Host` header. The `crt` file holds the certificate and its key:

```haproxy
defaults
    mode http
    timeout connect 5s
    timeout client 60s
    timeout server 60s

frontend https
    bind :443 ssl crt /path/to/cert-and-key.pem
    default_backend vikunja-mcp

backend vikunja-mcp
    server mcp 127.0.0.1:8000
```

## Apache

Apache needs `ProxyPreserveHost On`, and the modules `ssl`, `proxy` and `proxy_http`:

```apache
<VirtualHost *:443>
    ServerName mcp.example.com
    SSLEngine on
    SSLCertificateFile /path/to/cert.pem
    SSLCertificateKeyFile /path/to/key.pem
    ProxyPreserveHost On
    ProxyPass / http://127.0.0.1:8000/
</VirtualHost>
```

## Several names

`VIKUNJA_MCP_ALLOWED_HOSTS` needs every name that callers use. A container on the same network that calls `http://vikunja-mcp:8000/mcp` sends the service name, so list it too:

```sh
export VIKUNJA_MCP_ALLOWED_HOSTS=mcp.example.com,vikunja-mcp
```

Without it, that caller gets 403.

## Path prefix

The server has no setting for a prefix. To serve it at `https://mcp.example.com/vikunja-mcp/mcp`, let the proxy remove `/vikunja-mcp`. Change the examples above like this.

Caddy, in place of the `reverse_proxy` line:

```caddyfile
handle_path /vikunja-mcp/* {
	reverse_proxy 127.0.0.1:8000
}
```

Nginx, in place of the `location` block. Both trailing slashes matter:

```nginx
location /vikunja-mcp/ {
    proxy_pass http://127.0.0.1:8000/;
    proxy_set_header Host $host;
}
```

Traefik, in the file provider:

```yaml
http:
  routers:
    vikunja-mcp:
      rule: "Host(`mcp.example.com`) && PathPrefix(`/vikunja-mcp/`)"
      middlewares: ["strip"]
      # The rest as above.
  middlewares:
    strip:
      stripPrefix:
        prefixes: ["/vikunja-mcp"]
```

HAProxy, in the frontend above `default_backend`:

```haproxy
http-request replace-path ^/vikunja-mcp/(.*) /\1
```

Apache, in place of the `ProxyPass` line:

```apache
ProxyPass /vikunja-mcp/ http://127.0.0.1:8000/
```

## Health checks

With `VIKUNJA_MCP_ALLOWED_HOSTS` set, [`/healthz`](http.md#health-and-readiness) answers 403 to a check whose `Host` is neither loopback nor an allowed name. A check of a proxy or an orchestrator may send the address of the container. The proxy then answers 503 to every client; with Traefik this starts only at its first check, so all looks well at first. Let the check send an allowed name.

Traefik, as more labels:

```yaml
- traefik.http.services.vikunja-mcp.loadbalancer.healthcheck.path=/healthz
- traefik.http.services.vikunja-mcp.loadbalancer.healthcheck.hostname=mcp.example.com
```

HAProxy, where `check` at the end of the `server` line turns the check on:

```haproxy
backend vikunja-mcp
    option httpchk
    http-check send meth GET uri /healthz ver HTTP/1.1 hdr Host mcp.example.com
    server mcp 127.0.0.1:8000 check
```

Caddy, for a server in another container:

```caddyfile
reverse_proxy vikunja-mcp:8000 {
	health_uri /healthz
	health_headers {
		Host mcp.example.com
	}
}
```

## Timeouts

A response stream of `/mcp` sends something at least every 30 seconds, also during a long tool call. A read or idle timeout of 60 seconds in the proxy is therefore enough. A call of more than 70 seconds passed through all five proxies.

## Cloudflare Tunnel

Point the tunnel at the server, such as `http://127.0.0.1:8000`, and do one of these:

- Allow the public name in `VIKUNJA_MCP_ALLOWED_HOSTS`.
- Or set [`httpHostHeader`](https://developers.cloudflare.com/tunnel/reference/origin-parameters/#httphostheader) to `127.0.0.1`, for a server that listens on loopback.

Set `VIKUNJA_MCP_AUTH_TOKEN` or `VIKUNJA_MCP_AUTH_TOKEN_FILE` in both cases. With `httpHostHeader` and no token, everyone who can reach the public name can use the server.

Use a named tunnel. A quick tunnel (`trycloudflare.com`) [does not support Server-Sent Events](https://developers.cloudflare.com/tunnel/get-started/quick-tunnels/), and the server answers with event streams.

With Cloudflare Access in front of this server, a client sends the headers `CF-Access-Client-Id` and `CF-Access-Client-Secret` of a [service token](https://developers.cloudflare.com/cloudflare-one/access-controls/service-credentials/service-tokens/) next to its `Authorization` header. The Access policy needs the action Service Auth.

No real tunnel was run. This section follows the Cloudflare documentation, and the `Host` rules were tested only locally.

## Tailscale and WireGuard

With [`tailscale serve`](https://tailscale.com/docs/features/tailscale-serve), which gives HTTPS on your tailnet name, leave the server on `127.0.0.1`. Serve keeps that name in `Host`, so allow it. With the auth token set:

```sh
export VIKUNJA_MCP_ALLOWED_HOSTS=machine.tailnet-name.ts.net
# Start the server, then:
tailscale serve 8000
```

The clients then use `https://machine.tailnet-name.ts.net/mcp`. `tailscale serve --bg 8000` keeps it running after you close the terminal.

Without `serve`, or with WireGuard, set `VIKUNJA_MCP_HOST` to the tunnel address of this machine. The server then requires its auth token, and the clients use `http://<name>:8000/mcp`. If you also set `VIKUNJA_MCP_ALLOWED_HOSTS`, list every name and IPv4 address that the clients use. Use names, not IPv6 addresses: an IPv6 address cannot be listed.

The tunnel must be up before the server starts: otherwise the server ends with `cannot assign requested address`, so let the service manager restart it.

Plain HTTP is acceptable when the address is reachable only through the tunnel, which encrypts the traffic between the two peers. It is not encrypted beyond a subnet router or a gateway. The server still logs its warning about plain HTTP.

This comes from the Tailscale documentation and source and from a local imitation. It was not run in a real tailnet or over WireGuard.
