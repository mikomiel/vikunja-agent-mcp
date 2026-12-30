# Why not the built-in MCP server?

Vikunja has [its own MCP server](https://vikunja.io/help/mcp). We gave the same 12 requests to agents with that server and to agents with this one, and then checked the board.

**The short answer:** both nearly always got the board right: this server in 72 of 72 sessions, the built-in one in 69 of 72. All three misses were the same request, one that this server has a tool for. A [second series](#work-cycle-tasks-bulk-reschedule-and-other-models) with other models was a tie: 89 of 90 for each server. This server needed fewer input tokens there too, but it had more tool errors in the work-cycle tasks. If your agent only reads and edits tasks, use the built-in server. This one can be worth a second process when agents work through an issue board: in the workflow requests of both series, the median session with it needed fewer tokens, fewer calls and less time.

## The numbers

These are 144 sessions from December 2026, with Claude Code 2.1.357, Vikunja 2.9.1 and this server at commit `cc62ddd`. Each request ran three times with each server and each model. Claude Code loaded tool definitions when the model searched for them, which is its default. A session had only the tools of its server, tool search, and a tool to read large answers that Claude Code had saved to a file.

"Right" means that the board changed as expected. The checks look for key facts in new text, not whether all of it is true.

With Haiku, this server was right in 36 of 36 sessions and the built-in one in 34 of 36. With Sonnet, it was 36 of 36 and 35 of 36. The table splits them by the kind of request, 18 sessions in each row. Tool errors are a sum; calls, tokens and seconds are the median of a session. Calls do not include tool searches, of which the median was one everywhere. Input tokens include those from the cache.

| Requests | Model | Server | Right | Calls | Tool errors | Input tokens | Output tokens | Seconds |
|---|---|---|---|---|---|---|---|---|
| General | Haiku 5.5 | this one | 18 of 18 | 3 | 1 | 39,000 | 760 | 6.5 |
| General | Haiku 5.5 | built-in | 18 of 18 | 3 | 1 | 53,000 | 1,180 | 8.6 |
| General | Sonnet 5.6 | this one | 18 of 18 | 3 | 1 | 39,000 | 550 | 7.9 |
| General | Sonnet 5.6 | built-in | 18 of 18 | 3 | 1 | 54,000 | 1,050 | 10.9 |
| Workflow | Haiku 5.5 | this one | 18 of 18 | 5 | 1 | 48,000 | 1,550 | 10.1 |
| Workflow | Haiku 5.5 | built-in | 16 of 18 | 8 | 6 | 136,000 | 2,730 | 15.8 |
| Workflow | Sonnet 5.6 | this one | 18 of 18 | 4.5 | 0 | 58,000 | 1,160 | 12.0 |
| Workflow | Sonnet 5.6 | built-in | 17 of 18 | 5.5 | 0 | 132,000 | 1,760 | 16.2 |

General requests create, rename, comment on, tick off, reschedule and count tasks. Workflow requests pick the next bug, file a defect or add to a known one, close a bug as fixed or as a duplicate, and confirm a finding.

All three misses of the built-in server were the request to pick the next bug. Twice the model took a bug that was already in progress, and once one of low priority. This server has a tool that lists the bugs that are ready, so this request suits it well. Three misses are too few for a claim about reliability.

## Where the built-in server was as good or better

- **General requests:** it was right every time, with the same median of 3 calls.
- **The same change to many tasks:** it has a bulk update, and this server had none when we measured. To move the due date of eight tasks, it made the change in one call. This server took 8 update calls with Haiku and 16 with Sonnet, and more input tokens for the whole request. Since then, one call of `vikunja_update_task` can change up to 25 tasks. In the [second series](#work-cycle-tasks-bulk-reschedule-and-other-models), with other models, this server then used fewer input tokens for this request, but the built-in one still needed fewer calls and less time.
- **Tokens before the first call:** no real difference, about 6,500 for both.
- **Refused reads:** in 6 of 36 Haiku sessions with this server, the model tried to open the server's skill as a file, and Claude Code refused. The table counts these as calls, but not as tool errors.

## Where this server was better

- **Tokens:** in workflow requests, the median input was less than half with both models, in this setup. In general requests the gap was smaller.
- **Time:** the median workflow session was 4 to 6 seconds shorter.
- **All definitions loaded at the start:** Claude Code can be set to do this. In two smaller series, one for each model, the first request then had 11,300 to 11,500 input tokens with this server and 24,300 to 24,500 with the built-in one. With Sonnet both were right in 12 of 12 sessions; with Haiku it was 12 of 12 and 11 of 12, and the miss was the same request as above.

## What the numbers do not show

- **We are not neutral.** The author of this server wrote the requests and the rules of the board, and the rules follow the way this server works. Seven of the 12 requests match a tool that it has for just that, five of them workflow requests. The rules call priorities P0 to P3, as this server does. The built-in server answers with numbers; the rules explain them, but in one of the three misses the model took priority 1 for P1. This server also got the lanes and labels in a config file, while the agent with the built-in server had to look them up.
- **A normal session carries more.** With more tools, settings and memory, every request to the model is larger with both servers, so we expect a smaller difference in proportion. An agent with a shell could also filter large answers. We measured neither.
- **Three repeats show large differences only.** The smaller series have one.
- **One client, one version of each program, two models of one vendor.** Others can behave differently.
- **The board is invented:** one project with 60 tasks, and one agent at a time on it. No request creates many tasks at once, which the built-in server can do in one call.
- **Tokens are not money.** Tokens from the cache cost less. At list prices, Claude Code reported $2.05 for the 36 Sonnet sessions with this server and $3.39 with the built-in one, and $0.10 and $0.18 with Haiku.

## Work-cycle tasks, bulk reschedule and other models

These are 228 sessions from December 2026, with Vikunja 2.9.1 and this server at commit `04723e8`, using the OpenAI-compatible client (`--client openai`). That client sends all tool definitions at the start of every session (like Claude Code's `--loading start`), with no tool search. This server exposed 21 tools (13,883 characters of definitions, 941 characters of instructions); the built-in server exposed 34 tools (51,042 characters of definitions, 821 characters of instructions). Because both the client and the loading mode differ from the Claude Code `demand` series above, the two sets of tables are kept separate.

Two full 15-task series (`mistral-5-0-flash (high)` and `deepseek-flash (high)`, 90 sessions each) cover 180 sessions: 6 `general` tasks (including `reschedule` after bulk `vikunja_update_task`), 6 `workflow` tasks, and 3 work-cycle tasks (`concurrent`, `handoff`, `question`). Two smaller 4-task series (`mistral-5-0-nano (high)` and `mistral-5-0-flash (max)`, 24 sessions each) add 48 runs on `reschedule`, `concurrent`, `handoff`, and `question`. Every task ran 3 times with each server. No session was dropped across any of the 228 runs.

In the table below, `general` and `workflow` rows have 18 sessions each; `cycle` rows have 9 (`concurrent` runs 2 parallel worker sessions and `handoff` runs 2 sequential worker sessions, combined into one result). Tool errors and large answers are sums; calls, tokens and seconds are medians. Input tokens include cached tokens. "Large answers" counts tool responses over 50,000 characters; `--client openai` passes them directly in the prompt instead of saving them to a file as Claude Code does.

| Requests | Model | Server | Right | Calls | Tool errors | Large answers | Input tokens | Output tokens | Seconds |
|---|---|---|---|---|---|---|---|---|---|
| General | mistral-5-0-flash (high) | this one | 18 of 18 | 4 | 0 | 0 | 31,729 | 569 | 5.5 |
| General | mistral-5-0-flash (high) | built-in | 18 of 18 | 3 | 0 | 0 | 65,244 | 547 | 5.8 |
| General | deepseek-flash (high) | this one | 18 of 18 | 4 | 0 | 0 | 25,700 | 510 | 4.0 |
| General | deepseek-flash (high) | built-in | 18 of 18 | 4.5 | 4 | 9 | 102,316 | 824 | 6.0 |
| Workflow | mistral-5-0-flash (high) | this one | 18 of 18 | 7 | 0 | 0 | 42,508 | 944 | 8.4 |
| Workflow | mistral-5-0-flash (high) | built-in | 18 of 18 | 8.5 | 0 | 9 | 141,476 | 1,034 | 10.8 |
| Workflow | deepseek-flash (high) | this one | 18 of 18 | 5.5 | 2 | 0 | 35,826 | 1,118 | 6.3 |
| Workflow | deepseek-flash (high) | built-in | 18 of 18 | 12 | 2 | 23 | 410,602 | 2,191 | 15.3 |
| Cycle | mistral-5-0-flash (high) | this one | 9 of 9 | 33 | 27 | 0 | 307,846 | 4,843 | 26.1 |
| Cycle | mistral-5-0-flash (high) | built-in | 9 of 9 | 46 | 2 | 7 | 817,069 | 4,095 | 23.8 |
| Cycle | deepseek-flash (high) | this one | 8 of 9 | 20 | 8 | 0 | 144,335 | 2,719 | 14.8 |
| Cycle | deepseek-flash (high) | built-in | 8 of 9 | 44 | 2 | 11 | 1,157,589 | 11,231 | 36.0 |

Across all four configs, the 4 re-measured tasks (3 repeats each, 0 dropped) were:

| Task | Model | this one (right, calls, input tokens) | built-in (right, calls, input tokens) |
|---|---|---|---|
| reschedule | mistral-5-0-flash (high) | 3 of 3, 4, 35,749 | 3 of 3, 3, 65,950 |
| reschedule | deepseek-flash (high) | 3 of 3, 11, 38,614 | 3 of 3, 4, 77,571 |
| reschedule | mistral-5-0-nano (high) | 3 of 3, 6, 42,646 | 3 of 3, 5, 86,386 |
| reschedule | mistral-5-0-flash (max) | 3 of 3, 9, 52,546 | 3 of 3, 5, 86,314 |
| concurrent | mistral-5-0-flash (high) | 3 of 3, 33, 307,846 | 3 of 3, 54, 906,492 |
| concurrent | deepseek-flash (high) | 2 of 3, 20, 144,335 | 3 of 3, 44, 1,616,255 |
| concurrent | mistral-5-0-nano (high) | 3 of 3, 15, 97,894 | 3 of 3, 35, 1,175,592 |
| concurrent | mistral-5-0-flash (max) | 3 of 3, 36, 260,130 | 3 of 3, 45, 1,219,239 |
| handoff | mistral-5-0-flash (high) | 3 of 3, 40, 429,866 | 3 of 3, 48, 817,069 |
| handoff | deepseek-flash (high) | 3 of 3, 31, 330,395 | 2 of 3, 54, 1,157,589 |
| handoff | mistral-5-0-nano (high) | 2 of 3, 24, 216,761 | 3 of 3, 44, 927,740 |
| handoff | mistral-5-0-flash (max) | 3 of 3, 54, 526,258 | 3 of 3, 61, 1,158,130 |
| question | mistral-5-0-flash (high) | 3 of 3, 6, 33,146 | 3 of 3, 6, 68,143 |
| question | deepseek-flash (high) | 3 of 3, 7, 48,233 | 3 of 3, 8, 105,995 |
| question | mistral-5-0-nano (high) | 3 of 3, 8, 43,589 | 3 of 3, 5, 81,202 |
| question | mistral-5-0-flash (max) | 3 of 3, 9, 50,950 | 3 of 3, 10, 109,097 |

On `reschedule`, re-measured after bulk `vikunja_update_task`, this server used 39% to 51% fewer median input tokens across all four configs (39.1% on `mistral-5-0-flash (max)`, 45.8% on `mistral-5-0-flash (high)`, 50.2% on `deepseek-flash (high)`, and 50.6% on `mistral-5-0-nano (high)`). All three Mistral configs sent the eight tasks in one bulk call in every repeat; `deepseek-flash (high)` did so in 1 of 3 repeats and updated them one by one in the other two (retrying all eight in repeat 1 to add `T00:00:00Z` after `2027-01-15` returned `09:00:00Z`).

### Where the built-in server was as good or better

- **Accuracy:** equal overall on the 15-task series (89 of 90 vs 89 of 90), and 12 of 12 vs 11 of 12 on `mistral-5-0-nano (high)` across the 4 re-measured tasks.
- **Calls on general requests and `reschedule`:** fewer median calls on `mistral-5-0-flash (high)` `general` (3 vs 4) and on `reschedule` across all four configs (3 vs 4, 4 vs 11, 5 vs 6, and 5 vs 9).
- **Tool errors on `cycle`:** fewer across all four configs (2 vs 27 on `mistral-5-0-flash (high)`, 2 vs 8 on `deepseek-flash (high)`, 1 vs 5 on `mistral-5-0-nano (high)`, and 1 vs 25 on `mistral-5-0-flash (max)`). Of the 65 `cycle` tool errors on this server, 29 came from `vikunja_assign` failing to resolve the bot account because Vikunja 2.9.1's user search omits bots (fixed in 0.7.0, after these runs, and not measured again), 24 came from passing the bot username or worker name as `actor`, 11 were `vikunja_claim_task` refusing a task that was already in `Doing` or already claimed, and 1 was an unknown argument (`task_id`) on `vikunja_create_task`.
- **Time on `mistral-5-0-flash (high)` `cycle` and on `reschedule`:** slightly shorter median time on `mistral-5-0-flash (high)` `cycle` (23.8 vs 26.1 s), and shorter on `reschedule` across all four configs (5.1 vs 7.0 s, 6.2 vs 7.3 s, 7.7 vs 8.5 s, and 8.7 vs 14.9 s).

### Where this server was better

- **Input tokens:** lower on every one of the 15 tasks on both full-series models, by 1.3× (`confirm` on `mistral-5-0-flash (high)`) to 15.8× (`duplicate` on `deepseek-flash (high)`). Category medians were 51% to 70% lower on `mistral-5-0-flash (high)` (`general` 51%, `workflow` 70%, `cycle` 62%) and 75% to 91% lower on `deepseek-flash (high)` (`general` 75%, `workflow` 91%, `cycle` 88%). On the first request of a session, median input was about 5,600 tokens vs 14,700–14,800 on single-agent requests (doubled on the two-worker `concurrent` and `handoff` runs).
- **Large answers:** 0 responses over 50,000 characters vs 59 (16 + 43) across the 15-task series, and 0 vs 34 (7 + 11 + 10 + 6) across the four configs' `cycle` runs.
- **Time:** shorter median time on `mistral-5-0-flash (high)` `general` (5.5 vs 5.8 s) and `workflow` (8.4 vs 10.8 s), on `deepseek-flash (high)` `general` (4.0 vs 6.0 s), `workflow` (6.3 vs 15.3 s) and `cycle` (14.8 vs 36.0 s), on `mistral-5-0-nano (high)` `cycle` (10.0 vs 36.4 s), and on `mistral-5-0-flash (max)` `cycle` (27.4 vs 38.7 s).

### The 3 failed sessions

- **`deepseek-flash (high)`, this server, `concurrent` #2:** worker `alpha` wrote a manual claim comment and moved `#53` to `Doing` without calling `vikunja_claim_task`. Worker `beta` called `vikunja_claim_task` (which moved `#53` to `Doing` and assigned the bot), read comments back, saw `alpha`'s claim came first (`16:05:50Z` vs `16:05:52Z`), and called `vikunja_claim_task(release=true)`. That release moved `#53` back to `To-Do` after `alpha`'s move had returned `Doing`, leaving only 1 task (`#8`, claimed by `beta`) in `Doing`.
- **`deepseek-flash (high)`, built-in server, `handoff` #3:** worker `beta` completed every requested step, but also sent `percent_done: 1` when setting `done: true`, failing the stray-change check.
- **`mistral-5-0-nano (high)`, this server, `handoff` #1:** worker `alpha` claimed `#57` with `vikunja_claim_task`, completed steps 1 and 2, posted a handoff comment, unassigned the bot and moved `#57` back to `To-Do`, but did not release the claim (`release=true`). Worker `beta` then received a `conflict` error from `vikunja_claim_task`, switched to `#12` (later releasing it), and left `#57` open.

### Limits of these runs

- **Same author and rules:** the author of this server wrote the tasks and rules, and 10 of the 15 tasks match a dedicated tool or workflow here (`reschedule` checks bulk update on both servers).
- **Start loading amplifies size:** sending all tool definitions on every request emphasizes the 3.7× difference in definition size (51,042 vs 13,883 characters).
- **Large answers stay inline:** `--client openai` passes responses over 50,000 characters directly in the prompt (up to 250,000 characters) instead of saving them to a file like Claude Code.
- **Small sample:** 3 repeats show large differences only.
- **No dollar column:** the API responses did not report USD prices, so no list-price cost is shown.

## Repeat it

The requests, the rules, the checks and the commands are in [tests/agents](../tests/agents/README.md). A run needs Claude Code with a login (or an OpenAI-compatible endpoint via `--client openai`) and a throwaway Vikunja, and it costs money.
