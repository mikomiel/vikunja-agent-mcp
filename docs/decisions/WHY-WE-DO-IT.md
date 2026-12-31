# Why we do it

These are the choices this project keeps. An agent proposes and the maintainer decides.
An entry is never rewritten; a new entry supersedes it.

## WHY-001: A separate server beside Vikunja's built-in MCP

- **Status:** active, 2026-12-24
- **Decision:** We keep this server for agents that share a board and follow its rules.
  For simply reading and editing tasks, we tell users to use the built-in one.
- **Why:** It adds work by several agents on one board, defect filing and board rules.
- **Rejected:** Relying only on the built-in Vikunja MCP server for board work.
- **Evidence:** [README.md](../../README.md), [comparison](../comparison.md), pull
  request #39.
- **Revisit when:** not recorded
