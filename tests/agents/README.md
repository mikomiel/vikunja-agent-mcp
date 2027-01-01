# Comparison with the MCP server inside Vikunja

Vikunja has [its own MCP server](https://vikunja.io/help/mcp). This tool gives the same 16 requests (6 `general`, 6 `workflow`, 4 `cycle`: `concurrent`, `handoff`, `question`, `epic`) to an agent with that server (`native`) and to one with this server (`agent`), and then checks the board through the REST API. The words of the answer do not count. Where a task adds text to the board, the check looks for key facts in it, not whether all of it is true. It is not part of CI: the sessions cost money and differ from run to run.

## Run it

You need Python 3.12 or later, Go, Claude Code with a login, and the throwaway Vikunja of [the demo](../../examples/demo/README.md) (without its seed script). From the root of the repository:

```sh
docker compose -f examples/demo/compose.yaml up -d
go build -o /tmp/vikunja-agent-mcp ./cmd/vikunja-agent-mcp
python3 tests/agents/compare.py prove
python3 tests/agents/compare.py sizes --server /tmp/vikunja-agent-mcp
python3 tests/agents/compare.py run --server /tmp/vikunja-agent-mcp --results /tmp/results.jsonl
python3 tests/agents/compare.py summary --results /tmp/results.jsonl
docker compose -f examples/demo/compose.yaml down
```

`prove` needs no model. For each task, the untouched board has to fail, a right solution through the REST API has to pass, and the same solution with one more change elsewhere has to fail. Then it tries wrong boards and other right wordings, and it ticks a box through the native server in Markdown. It takes a few minutes, because Vikunja limits how many people can register in a minute.

`run` makes 192 benchmark runs: 2 servers, 2 models, 16 tasks, 3 repeats (`concurrent` launches 2 parallel sessions on one board; `handoff` runs 2 sequential sessions). Use `--limit`, `--tasks`, `--models` or `--repeats` for fewer.

- `--loading` says when Claude Code loads the tool definitions, in both arms alike. `demand` is the default, because it is what a user gets without a setting: the model sees only the names of the tools and the instructions of the server, and loads definitions with [tool search](https://code.claude.com/docs/en/mcp#scale-with-mcp-tool-search). With `start`, all definitions are in the context from the first request.
- `--skill` adds the two tools with which Claude Code lists and reads MCP resources, in both arms alike. The instructions of our server name its skill, so a session can read it as a user's session does. Nothing makes it read the skill: `summary` counts the resources that the agents asked for. To compare two versions of the skill, build the server of each version, run `--arms agent --skill` with a result file for each, and compare the two summaries.
- It writes one JSON line for each session and skips those that are in the file, so start it again after a stop. Ctrl-C lets the present sessions end first.
- It refuses a file with sessions of another Claude Code, Vikunja, server, request, board or loading, or with `--skill` in only one of them.
- A usage limit, a lost network or a crash of Claude Code says nothing about a server. Such a session is written as dropped, the run stops, and the next run repeats it. `summary` counts them for each server. Every other error, such as a context that is too long, is a result.
- Each line holds the board before and after. After a change of a check, `score --results FILE` judges the same sessions again.
- In `epic`, the agent gets only the number of a large goal with 10 parts. It writes on the goal which parts are done, in progress, blocked, waiting for a person and ready, and then takes the right one. For this task, `summary` also shows how many calls came before that comment, and how many parts of each comment are not in their group.
- `--keep DIR` saves the transcripts. Keep them and the result file out of the repository.

### OpenAI-compatible endpoints

Pass `--client openai` to run the same benchmark against any OpenAI-compatible `/chat/completions` endpoint (such as DeepSeek or Mistral):

```sh
export OPENAI_API_KEY=...
python3 tests/agents/compare.py run \
  --client openai \
  --api-base https://api.deepseek.com/v1 \
  --api-key-env OPENAI_API_KEY \
  --models deepseek-chat \
  --server /tmp/vikunja-agent-mcp \
  --results /tmp/results-openai.jsonl
```

- `--api-base` requires `https://` (or `http://` for loopback hosts only) without embedded credentials, query strings, or fragments.
- `--api-key-env` names the environment variable holding the API key (default `OPENAI_API_KEY`). The key is never printed or saved in transcripts.
- `--models` is required for `run`. `--reasoning-effort` is forwarded only when set, and `--max-turns` caps the turns per session (default `30`).
- All MCP tool definitions are sent at the start of every session (like `--loading start`); `--loading demand` is not supported with `--client openai`. Compare results only within the same client and model setup.

## What is the same for both

- The model, the client and [the rules of the board](rules.md), which name no tool and give the ids of the project, the owner (`{owner}`) and the bot (`{bot}`), plus plain-language rules for named-worker claims, handoffs and questions.
- A new board for each session, with 60 invented tasks (Vikunja returns 50 on a page), an owner and a bot. The bot sees only that board. Only the board of `epic` also has the goal and its parts.
- One more tool, `Read`, only for the files in which Claude Code saves large answers, and with `--loading demand` also `ToolSearch`. No other tools, settings, memory or skills. Both servers offer skills. Without `--skill`, a session cannot read them.
- The requests and the checks in [tasks.py](tasks.py).

## What to know when you read the numbers

- **The author of this server wrote the tasks and the rules.** The rules follow the model of this server: what a ready bug is, what a bug report says, and the reasons for closing a bug. They use its names P0 to P3 for priorities and explain the numbers, which are all that `native` returns. Eleven tasks match a tool or workflow it has for just that: `tick`, `count`, `next`, `known`, `file`, `fixed`, `duplicate`, `concurrent`, `handoff`, `question` and `epic` (its lists take a parent and say why a task is not ready). For `reschedule`, both servers can now change several tasks in one call, so re-measuring `reschedule` checks that. No task creates many tasks at once, which `native` can do in one call. So read the `general`, `workflow` and `cycle` tasks apart.
- [board.toml](board.toml) gives our server the project, the lanes and the labels of the rules, as its documentation recommends. The native server has no such file: its agent has the rules only as text, and finds the ids of lanes and labels with calls.
- `native` gets a bot token as the preset "Full access" makes it. With the default preset, an agent can change labels but cannot link two tasks. Our server gets the [permissions it documents](../../docs/configuration.md#token-permissions).
- Make no claim about tokens without the loading. With `start`, each request to the model sends all definitions again, which costs `native` more, because it has more of them. With `demand`, it sends only those that the model has loaded. `summary` shows the input of the first request, which is almost only the fixed part. `sizes` measures all definitions, so it describes the first request of `start` only.
- Claude Code [saves a text answer of more than 50,000 characters to a file](https://code.claude.com/docs/en/mcp#mcp-output-limits-and-warnings) and shows the model only its beginning. A full task list of `native` on this board is that long. `summary` counts these answers.
- `summary` adds fresh tokens and tokens from the cache. How they split depends on what ran shortly before; the result file has them apart. `cost_usd` there is what Claude Code reports, at list prices.
- A tool error is a call that the server or Claude Code refused, such as one with a wrong argument. A call of `Read` counts as a call, but not as a tool error. A call of `ToolSearch` has a number of its own and is neither. It still costs time and a request to the model, which are in the seconds and the tokens.
- A session that ran out of time (`--timeout`) or ended with an error has no complete totals and is not in the medians. Its board is still checked.
- Not checked: the order of the tasks, and what belongs to the bot alone, such as favourites and subscriptions.
- Three repeats show large differences only. Say "34 of 36" and not a percentage, and make no claim for a single task. Read the transcript of each failed session before you publish a number.
