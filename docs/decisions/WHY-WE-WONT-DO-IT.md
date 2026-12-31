# Why we won't do it

These are things this project does not do on purpose. An agent proposes and the
maintainer decides. An entry is never rewritten; a new entry supersedes it.

## WONT-001: A task claim is not a lock

- **Status:** active, 2026-12-27
- **Decision:** A claim is an agreement between agents, written as a comment. It blocks
  no writes and never expires by itself.
- **Why:** People and other tools write to the board without this server, so a lock
  would only look like one.
- **Rejected:** not recorded
- **Evidence:** [configuration](../configuration.md), [README.md](../../README.md), pull
  request #138.
- **Revisit when:** not recorded

## WONT-002: A write is never sent again

- **Status:** active, 2026-12-24
- **Decision:** A failed read is tried once more after a transient error. A write is
  never sent again, also after a timeout.
- **Why:** A change that timed out can still arrive, and sending it again can make a
  duplicate.
- **Rejected:** not recorded
- **Evidence:** [configuration](../configuration.md), note 7 of the
  [migration notes](https://github.com/mikomiel/vikunja-agent-mcp/blob/8f7bd585a3801cfd941bd9b76521223b71bfa0ad/docs/migration-notes.md), pull request #53.
- **Revisit when:** not recorded

## WONT-003: No classifier for duplicate detection

- **Status:** active, 2026-12-31
- **Decision:** Duplicate search matches shared words in open bugs. It returns leads for
  the agent to check and gives no verdict.
- **Why:** A percentage looks like a verdict. The agent should judge whether two texts
  describe the same defect.
- **Rejected:** A classifier with probability and similarity scores, as in the replaced
  server.
- **Evidence:** note 16 of the
  [migration notes](https://github.com/mikomiel/vikunja-agent-mcp/blob/8f7bd585a3801cfd941bd9b76521223b71bfa0ad/docs/migration-notes.md),
  [README.md](../../README.md).
- **Revisit when:** not recorded

## WONT-004: Closing rules are not a security boundary

- **Status:** active, 2026-12-29
- **Decision:** The optional closing rules only guide agents. We do not claim that they
  stop anyone, and the server does not check that evidence text is true.
- **Why:** Anyone who holds the API token can call Vikunja's API directly.
- **Rejected:** not recorded
- **Evidence:** [configuration](../configuration.md), pull request #153.
- **Revisit when:** not recorded
