# Why not the built-in MCP server?

Vikunja has [its own MCP server](https://vikunja.io/help/mcp). We gave the same 12 requests to agents with that server and to agents with this one, and then checked the board.

**The short answer:** both nearly always got the board right: this server in 72 of 72 sessions, the built-in one in 69 of 72. All three misses were the same request, one that this server has a tool for. If your agent only reads and edits tasks, use the built-in server. This one can be worth a second process when agents work through an issue board: there it needed fewer tokens, fewer calls and less time in our setup.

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
- **The same change to many tasks:** it has a bulk update, and this server had none when we measured. To move the due date of eight tasks, it made the change in one call. This server took 8 update calls with Haiku and 16 with Sonnet, and more input tokens for the whole request. Since then, one call of `vikunja_update_task` can change up to 25 tasks. We have not measured that again.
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

## Repeat it

The requests, the rules, the checks and the commands are in [tests/agents](../tests/agents/README.md). A run needs Claude Code with a login and a throwaway Vikunja, and it costs money.
