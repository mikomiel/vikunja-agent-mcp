# Contract cases

These files say what the MCP server does, without saying how it is written. A server in any
language passes when `run.py` passes.

| File | Content |
|---|---|
| `tools.json` | The tools, their arguments (types, defaults), their hints and the fields of their results |
| `cases/*.json` | Board before, tool calls, expected results, board after |
| `permissions.json` | The permissions that the API token of the server needs, those of a read-only server, and those of the admin tools |
| `fake_vikunja.py` | A small Vikunja over HTTP, in its own process |
| `run.py` | The driver: seeds the board, starts the server, calls the tools, compares |
| `measure.py` | What a tool call costs on a large board; no case and no check |

The programs need Python 3.12 or later and nothing else. They run on Linux, macOS and Windows;
`measure.py` needs Linux. On Windows, write `python` for `python3`.

```bash
python3 tests/contract/run.py -- vikunja-agent-mcp                    # stdio, on the fake
python3 tests/contract/run.py --http -- vikunja-agent-mcp             # the same cases over HTTP
python3 tests/contract/run.py --only 'bugs: .*duplicate' -- vikunja-agent-mcp
python3 tests/contract/run.py --real -- vikunja-agent-mcp             # on a throwaway Vikunja
python3 tests/contract/run.py --real --check-boards                   # is the fake like the real one?
```

`--real` deletes every project and label of the account after each case, and empties its Inbox. The
projects do not stay in the trash, because a project there keeps its identifier. So it first checks
that there is nothing to lose, and refuses to start, before any change, unless the account has
exactly one project, the Inbox, without tasks and shares, and no labels and no projects in the
trash. Teams, saved filters and the trash for tasks are neither checked nor emptied.

CI runs that throwaway Vikunja on Postgres, not on SQLite, because on SQLite a request that meets
one of Vikunja's background writes can fail with `database is locked`.

It leaves out the cases that need the fake to misbehave; a run that leaves out every case fails.
The docstring of `run.py` lists the variables that it reads. The driver removes the tokens that it
knows from the server log and from the reasons it prints.

## Cost of a call

`measure.py` prints, for the most used tools, the requests to Vikunja, the time, the CPU time and
the peak memory of the server process, for one call and for 12 at the same time, on a synthetic
board with 50 and with 500 open bugs. `find_pairs` is `vikunja_find_duplicates` without a title. It
runs on Linux, on the fake, and takes under a minute.

```bash
go build -o vikunja-agent-mcp ./cmd/vikunja-agent-mcp
python3 tests/contract/measure.py -- ./vikunja-agent-mcp                  # 20 ms per request
python3 tests/contract/measure.py --delay 0.2 --only file_bug -- ./vikunja-agent-mcp
go test -run '^$' -bench Duplicates ./internal/tools                      # the ranking, 500 and 1,000 bugs
```

Each request waits `--delay` seconds. Every column is the median of `--runs` runs; for the requests
and the hints, an even number of runs gives the lower of the two middle values. The routes below
the table are those of one call in a run with the median number of requests. The times compare runs
on one machine only.

## Person and account

The *person* is the one a call serves: `${me}`. The *account* is the one that writes: `${account}`.
Each case runs twice: with a token of the person, and with a token of a bot that the person owns
and shares the projects with. `--account user` or `--account bot` runs one of the two.

The token has the permissions of `permissions.json` and no more. With `VIKUNJA_MCP_READ_ONLY` in the `env` of a case, the fake gives it the set `read_only`. Vikunja gives the same 401 to a
bad token and to one that lacks a permission, and so does the fake.

Every case gets its own server process, so no case depends on what another one left in a cache.

## A case

```json
{
  "name": "complete closes a task and records the evidence",
  "board": {"tasks": [{"title": "Work", "lane": "Doing"}]},
  "steps": [
    {"tool": "vikunja_complete_task", "args": {"task_id": "DEMO-1", "comment": "Shipped"},
     "expect": {"task": {"done": true}}}
  ],
  "after": {"tasks": {"DEMO-1": {"done": true, "comments": {"$exact": ["<p>Shipped</p>"]}}}}
}
```

| Key | Meaning |
|---|---|
| `env`, `config` | Variables for the server; the lines of its TOML config file |
| `token_file` | Give the token in a file that `VIKUNJA_TOKEN_FILE` names, not in `VIKUNJA_TOKEN` |
| `admin` | Enable the admin tools and give the server the token with more rights |
| `account` | `user` or `bot`: run the case for this kind of account only |
| `permissions` | `add` and `remove`: how the token differs from `permissions.json` |
| `transport` | `http` for a case about HTTP |
| `start` | `refused`: the server must stop instead of listening. Only with `"transport": "http"`; `after` and the limits on requests hold here too |
| `board` | `tasks`, `lanes` and `labels` of the project Demo, and other `projects` with their own |
| `steps` | Tool calls, in order |
| `after` | The board after the last step, or `"unchanged"` |
| `faults` | What the fake does wrong; the fields are those of `Fault` in `fake_vikunja.py` |
| `fake_only` | Why the case cannot run on a real Vikunja |
| `max_requests`, `not_requested` | Limits on the requests that reach the fake |
| `more_projects` | How many more projects the fake has, for a list that is too long to read |
| `more_labels` | The same for labels |

The board always has the project Demo with the identifier `DEMO`, shared with the second person and
with the bot. In `after`, `inbox` lists the titles in the Inbox, and `users` leaves out the bot.
Its tasks are `DEMO-1`, `DEMO-2` and so on, in the order of the list. Descriptions and comments in
`board` and `after` are HTML, as Vikunja stores them.

## A step

- `tool` with `args` (which may be `null`), and `expect` for the result. `save` keeps the result under a name.
- With `error`, the call must fail and its message must contain each of the texts. `expect` then
  looks at the other fields of the error, such as `code`. The texts are codes, identifiers and names from the call,
  so that a server can choose its own wording.
- `within` limits the seconds that the call may take.
- `doctor` runs the server command with `doctor --json` and the same settings. It must exit with 0, and `expect` looks at
  the report.
- `tools` (`without admin` or `with admin`) compares the tools that the server lists with `tools.json`.
- `mcp` with a method and `params` sends another MCP request, which must succeed; `expect` looks at its result.
- `api` with a method, a path and a body changes the board directly, as another client would. `times` repeats the request that many times.
- `wait` with a number of seconds only waits, so that what comes next has a later time. `later` moves the clock of the fake on instead.
- `at_once` with a list of arguments calls `tool` once for each of them at the same moment, each through a server process of its own. `expect` lists the results and errors, in any order.
- `http` sends an `initialize` request with these headers changed (`null` removes one); `status`
  lists the accepted answers.

`${name}` stands for a value: `${me}` and `${other}` for the two people, `${account}` for the
account that writes, `${Inbox}` for the Inbox of the person, `${vikunja}` for the address, `${DEMO-1}`, `${Demo}` and `${label docs}` for ids, `${saved.task.id}` for a saved result.

## Comparing

An object must have the keys that the case names, and may have more. A list must have an item for
each one that the case names, in any order; `[]` means an empty list. These need more or less:

| Matcher | Passes when |
|---|---|
| `{"$exact": ...}` | A list has just these items in this order, an object just these keys |
| `{"$length": 2}` | A list or object has this many items |
| `{"$contains": "text"}` | A text contains this, or each text of a list, in any case |
| `{"$any": true}` | There is a value |
| `{"$absent": true}` | There is no such key |

Inside an `$exact` list, each item is still compared as above: an object there must have the keys
that the case names, and may have more.

The driver also compares every successful result with `tools.json`: a field that is not listed
there fails the case, and a full run names each listed field that no case has produced. Every result
names its `actor`.
