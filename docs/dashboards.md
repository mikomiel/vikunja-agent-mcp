# Dashboards

Two separate things, take the one you need:

- [The board](#a-token-only-for-the-dashboard) on [Homepage](#homepage) or [Glance](#glance): open bugs from P0 to P3, tasks in progress, and tasks closed in the last 24 hours. The dashboard reads the Vikunja API directly and does not need this server.
- [The calls of this server](#logs-and-metrics-of-this-server) in Grafana: how many, which failed, and which were slow.

The examples ran in December 2026 in Podman with Vikunja 2.9.1, Homepage 2.11.0, Glance 0.8.9, Alloy 1.23.0 and Loki 3.7.11, unless the text says otherwise. The dashboards were opened at the address of the container, not at the published ports of the commands below. Docker and a reverse proxy in front of them were not tested.

## A token only for the dashboard

1. In Vikunja, open Settings, Bots, and create a second bot, for example `bot-dashboard`. Do not use the token of your agent or your own.
2. Share only the project of the board with it, read-only.
3. On the same page, create an API token for the bot with an expiry date and one permission: `tasks`, `read_all`.
4. Save the token in a file. Run this line in bash or zsh, paste the token and press Enter; nothing is shown:

```sh
(umask 077; read -rs T; printf '%s' "$T" > vikunja_token)
```

## The three ids

Vikunja filters by id and not by name. Ask your agent, which has this server, to call:

| Id | Tool | Field | In the examples |
|---|---|---|---|
| Project | `vikunja_list_projects` | `projects[].id` | 2 |
| Bug label | `vikunja_manage_labels` with `{"action": "list"}` | `id` of the label `bug` in `labels` | 1 |
| Lane for work in progress | `vikunja_list_lanes` with your project | `id` of the lane `Doing` in `lanes` | 8 |

Replace the three numbers in every query of the example that you use.

- **Several labels with the title `bug`:** the server counts them all. In the queries, write `labels in 1, 5` in place of `labels = 1`, for Homepage `labels%20in%201%2C%205`.
- **Lanes filled by filters:** if your kanban view does this, Vikunja does not say in which lane a task is, and the number for the lane is wrong, often 0, without an error. Leave out that widget, or replace the `bucket_id` condition with the filter of the lane.

## Homepage

Put this into `config/services.yaml`. The filters are the ones that the [Glance](#glance) example shows in plain text. In the URL, `%20` is a space, `%3D` is `=` and `%26` is `&`, so the label is in `labels%20%3D%201` and the lane in `bucket_id%20%3D%208`.

```yaml
- Vikunja:
    - Open bugs:
        href: "{{HOMEPAGE_VAR_VIKUNJA_PUBLIC_URL}}"
        description: By severity
        widgets:
          - type: customapi
            url: "{{HOMEPAGE_VAR_VIKUNJA_URL}}/api/v2/projects/2/tasks?per_page=1&page=999999&filter=done%20%3D%20false%20%26%26%20labels%20%3D%201%20%26%26%20priority%20%3D%204"
            headers: &auth
              Authorization: Bearer {{HOMEPAGE_FILE_VIKUNJA_TOKEN}}
            refreshInterval: 60000
            mappings: [{field: total, label: P0, format: number}]
          - type: customapi
            url: "{{HOMEPAGE_VAR_VIKUNJA_URL}}/api/v2/projects/2/tasks?per_page=1&page=999999&filter=done%20%3D%20false%20%26%26%20labels%20%3D%201%20%26%26%20priority%20%3D%203"
            headers: *auth
            refreshInterval: 60000
            mappings: [{field: total, label: P1, format: number}]
          - type: customapi
            url: "{{HOMEPAGE_VAR_VIKUNJA_URL}}/api/v2/projects/2/tasks?per_page=1&page=999999&filter=done%20%3D%20false%20%26%26%20labels%20%3D%201%20%26%26%20priority%20%3D%202"
            headers: *auth
            refreshInterval: 60000
            mappings: [{field: total, label: P2, format: number}]
          - type: customapi
            url: "{{HOMEPAGE_VAR_VIKUNJA_URL}}/api/v2/projects/2/tasks?per_page=1&page=999999&filter=done%20%3D%20false%20%26%26%20labels%20%3D%201%20%26%26%20priority%20%3D%201"
            headers: *auth
            refreshInterval: 60000
            mappings: [{field: total, label: P3, format: number}]
    - Work:
        href: "{{HOMEPAGE_VAR_VIKUNJA_PUBLIC_URL}}"
        description: Lane Doing and closed tasks
        widgets:
          - type: customapi
            url: "{{HOMEPAGE_VAR_VIKUNJA_URL}}/api/v2/projects/2/tasks?per_page=1&page=999999&filter=done%20%3D%20false%20%26%26%20bucket_id%20%3D%208"
            headers: *auth
            refreshInterval: 60000
            mappings: [{field: total, label: In progress, format: number}]
          - type: customapi
            url: "{{HOMEPAGE_VAR_VIKUNJA_URL}}/api/v2/projects/2/tasks?per_page=1&page=999999&filter=done%20%3D%20true%20%26%26%20done_at%20%3E%20now-24h"
            headers: *auth
            refreshInterval: 60000
            mappings: [{field: total, label: Closed 24h, format: number}]
```

Start it, with your address of Vikunja:

```sh
podman run -d --name homepage --http-proxy=false -p 127.0.0.1:3000:3000 \
  -v ./config:/app/config -v ./vikunja_token:/run/secrets/vikunja_token:ro \
  -e HOMEPAGE_ALLOWED_HOSTS=localhost:3000 \
  -e HOMEPAGE_VAR_VIKUNJA_URL=https://vikunja.example.com \
  -e HOMEPAGE_VAR_VIKUNJA_PUBLIC_URL=https://vikunja.example.com \
  -e HOMEPAGE_FILE_VIKUNJA_TOKEN=/run/secrets/vikunja_token \
  ghcr.io/gethomepage/homepage:v2.11.0
```

Open `http://localhost:3000`. `HOMEPAGE_VAR_VIKUNJA_URL` is the address that the container can reach, such as `http://vikunja:3456` in the same container network. `HOMEPAGE_VAR_VIKUNJA_PUBLIC_URL` is the one for the links in your browser.

The built-in `vikunja` widget of Homepage cannot show these numbers.

## Glance

Put this into `config/glance.yml`:

```yaml
pages:
  - name: Home
    columns:
      - size: full
        widgets:
          - type: custom-api
            title: Vikunja
            title-url: ${VIKUNJA_PUBLIC_URL}
            cache: 1m
            url: ${VIKUNJA_URL}/api/v2/projects/2/tasks
            headers: &auth
              Authorization: Bearer ${secret:vikunja_token}
            parameters: {per_page: 1, filter: "done = false && labels = 1 && priority = 4"}
            subrequests:
              p1:
                url: ${VIKUNJA_URL}/api/v2/projects/2/tasks
                headers: *auth
                parameters: {per_page: 1, filter: "done = false && labels = 1 && priority = 3"}
              p2:
                url: ${VIKUNJA_URL}/api/v2/projects/2/tasks
                headers: *auth
                parameters: {per_page: 1, filter: "done = false && labels = 1 && priority = 2"}
              p3:
                url: ${VIKUNJA_URL}/api/v2/projects/2/tasks
                headers: *auth
                parameters: {per_page: 1, filter: "done = false && labels = 1 && priority = 1"}
              doing:
                url: ${VIKUNJA_URL}/api/v2/projects/2/tasks
                headers: *auth
                parameters: {per_page: 1, filter: "done = false && bucket_id = 8"}
              closed:
                url: ${VIKUNJA_URL}/api/v2/projects/2/tasks
                headers: *auth
                parameters: {per_page: 1, filter: "done = true && done_at > now-24h"}
            template: |
              {{ $p1 := .Subrequest "p1" }}{{ $p2 := .Subrequest "p2" }}{{ $p3 := .Subrequest "p3" }}
              {{ $doing := .Subrequest "doing" }}{{ $closed := .Subrequest "closed" }}
              {{/* Glance runs the template on a 401 or 403 too, and a missing "total" reads as 0. */}}
              {{ if and (eq .Response.StatusCode 200) (eq $p1.Response.StatusCode 200) (eq $p2.Response.StatusCode 200) (eq $p3.Response.StatusCode 200) (eq $doing.Response.StatusCode 200) (eq $closed.Response.StatusCode 200) }}
              <div class="flex justify-between text-center">
                <div><div class="color-highlight size-h3">{{ .JSON.Int "total" }}</div><div class="size-h6">P0</div></div>
                <div><div class="color-highlight size-h3">{{ $p1.JSON.Int "total" }}</div><div class="size-h6">P1</div></div>
                <div><div class="color-highlight size-h3">{{ $p2.JSON.Int "total" }}</div><div class="size-h6">P2</div></div>
                <div><div class="color-highlight size-h3">{{ $p3.JSON.Int "total" }}</div><div class="size-h6">P3</div></div>
                <div><div class="color-highlight size-h3">{{ $doing.JSON.Int "total" }}</div><div class="size-h6">DOING</div></div>
                <div><div class="color-highlight size-h3">{{ $closed.JSON.Int "total" }}</div><div class="size-h6">DONE 24H</div></div>
              </div>
              {{ else }}
              <p class="color-negative">Vikunja refused a request: HTTP {{ .Response.StatusCode }}, {{ $p1.Response.StatusCode }}, {{ $p2.Response.StatusCode }}, {{ $p3.Response.StatusCode }}, {{ $doing.Response.StatusCode }}, {{ $closed.Response.StatusCode }}</p>
              {{ end }}
```

Glance runs the template also when Vikunja answers 401 or 403, and a missing `total` reads as 0. Keep the check of the status codes: it shows the error instead of six zeros.

Start it, with an address of Vikunja that the container can reach as `VIKUNJA_URL`, and open `http://localhost:8080`:

```sh
podman run -d --name glance --http-proxy=false -p 127.0.0.1:8080:8080 \
  -v ./config:/app/config:ro -v ./vikunja_token:/run/secrets/vikunja_token:ro \
  -e VIKUNJA_URL=https://vikunja.example.com \
  -e VIKUNJA_PUBLIC_URL=https://vikunja.example.com \
  docker.io/glanceapp/glance:v0.8.9
```

## Check the numbers

**A wrong label or lane id shows 0, without an error.** A label or lane that was deleted and made again has a new id, also under the same name. Compare the dashboard once with `by_severity` of `vikunja_list_bugs`, and again after such a change.

- **Keep `/projects/2/tasks` in the address.** It answers with an error when the bot loses the project. `/api/v2/tasks` with a filter for the project answers 0.
- **Keep `page=999999` for Homepage.** Homepage sends the whole answer to the browser. This page is past the end, so the answer has the total and no task. Without it, every viewer can read the title and description of a task.
- **Everyone who can open the dashboard sees the counts,** the number of open P0 bugs included. The token stays on the server. Homepage also shows the browser the address that it uses for Vikunja.
- **Another name for Homepage** needs an entry in `HOMEPAGE_ALLOWED_HOSTS`, such as `board.example.com`. Otherwise it answers 400.
- **Your own [`[severities]`](configuration.md#config-file)** need their own `priority` values in the queries. The examples use the default: 4 for P0 down to 1 for P3.
- **Proxy variables:** Podman passes `HTTP_PROXY` and `HTTPS_PROXY` of the host to the container, and Glance then failed to reach Vikunja. `--http-proxy=false` prevents this.
- **Vikunja is down:** Homepage shows `API Error`. A running Glance keeps the last numbers and adds a red icon.

## Logs and metrics of this server

The server has no metrics endpoint. Its [log](configuration.md#log) has one line for each tool call, with the tool, the result, the duration and the size, and no task text. The line does name the `actor`, often a person, so limit who can read the logs.

This configuration of [Grafana Alloy](https://grafana.com/docs/alloy/latest/) sends a log file to Loki:

```alloy
local.file_match "vikunja_mcp" {
  path_targets = [{"__path__" = "/logs/server.log", "service_name" = "vikunja-agent-mcp"}]
}

loki.source.file "vikunja_mcp" {
  targets    = local.file_match.vikunja_mcp.targets
  forward_to = [loki.write.default.receiver]
}

loki.write "default" {
  endpoint { url = "http://loki:3100/loki/api/v1/push" }
}
```

The log goes to standard error, so where you find it depends on how the server runs:

- **Over stdio,** the MCP client gets it. To have a file, let the client start `sh` with the arguments `-c` and `exec vikunja-agent-mcp 2>>/path/to/server.log`. Several processes can write to one file. The file grows until you rotate it: use `logrotate` with `copytruncate`, because the server keeps the file open. A line written during the rotation can be lost.
- **In a container,** point `__path__` at its log file. The files of Podman's `k8s-file` driver and of Kubernetes need a `loki.process` block with `stage.cri { }` before `loki.write`.
- **As a [systemd service](container.md#run-as-a-systemd-service-with-podman-quadlet),** it is in the journal. Replace the first two blocks with the one below. `alloy validate` accepts it, but it was not run on a real journal.

```alloy
loki.source.journal "vikunja_mcp" {
  matches    = "_SYSTEMD_UNIT=vikunja-agent-mcp.service"
  labels     = {"service_name" = "vikunja-agent-mcp"}
  forward_to = [loki.write.default.receiver]
}
```

Queries for Grafana, with the Loki data source. In a panel, use `$__auto` in place of `1h`:

```logql
# Calls by result
sum by (code) (count_over_time({service_name="vikunja-agent-mcp"} |= "msg=call" | logfmt [1h]))
# Failed calls
sum(count_over_time({service_name="vikunja-agent-mcp"} |= "msg=call" | logfmt | code!="ok" [1h])) or vector(0)
# Slow tools: 95th percentile in milliseconds
quantile_over_time(0.95, {service_name="vikunja-agent-mcp"} |= "msg=call" | logfmt | unwrap ms [1h]) by (tool)
# Lines that need action
{service_name="vikunja-agent-mcp"} |= "level=ERROR"
```

The section [Log](configuration.md#log) explains the codes and levels and has a sample alert.

With Prometheus and no Loki, [`stage.metrics`](https://grafana.com/docs/alloy/latest/reference/components/loki/loki.process/#stagemetrics) in Alloy can count the lines. Set `max_idle_duration` to a long time such as `720h`: with the default of 5 minutes the counters disappear while no agent works.

Vikunja has [metrics of its own](https://vikunja.io/docs/config-options) at `/api/v1/metrics` when `VIKUNJA_METRICS_ENABLED` is `true`: totals of tasks, projects and users, but nothing by priority or lane. They answer without a password unless you set `VIKUNJA_METRICS_USERNAME` and `VIKUNJA_METRICS_PASSWORD`.
