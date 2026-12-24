# Migration notes

The tool names, argument names and result fields are those of the server that this one replaces. These are the intended differences. A case in [the contract](../tests/contract) or in [the shared cases](../tests/cases) with the field `difference` covers most numbers.

1. A change that fails part way says what exists and which step failed: `task_id` and `identifier` of the task, or the id of the project, then `failed_step`, and `comment_id` when a comment was already written. This covers creating tasks and projects, filing, updating, completing, resolving, assigning and checking an item. `failed_step` is `read` when the change was made and only reading it back failed.
2. A new project is never shared with a team unless a call asks for it.
3. A redirect is refused, so the token never goes to another address.
4. The project pin takes only an exact match of one project, over all pages of the project list.
5. A bug cannot be resolved as a duplicate of itself, and open subtasks keep a bug open as they keep a task open.
6. Descriptions and comments have one Markdown input format and keep literal text such as `<sample>` and `2 < 3`.
7. Every call has a deadline. A read is tried once more after a transient failure. A write is sent once more only after a 401, which Vikunja answers before it changes anything. After a timeout, a network failure or a 5xx answer, a write is not sent again. A write that was sent is waited for also when the call was cancelled or its deadline passed, at most `VIKUNJA_TIMEOUT` seconds longer; after a 401 each further request has its own `VIKUNJA_TIMEOUT`. If that time runs out too, the change can still land later and overwrite a newer one, so read the task before you try again.
8. A list reply without its total, or with fewer rows than the total, is an error and not a short success.
9. `create_project_if_missing` creates a project only after a complete lookup found none.
10. A pinned project that was replaced is looked up again.
11. `vikunja_list_projects` shows archived projects with `include_archived`. A server with a pinned project ignores it.
12. The tools that create and share projects and manage teams are off unless `VIKUNJA_MCP_ADMIN_TOOLS` is on. `create_project_if_missing` of `vikunja_create_task` works without it.
13. A refused request names the permission that the token lacks, or says that the token is not valid. When the server cannot find out which of the two it is, it names both.
14. A task without a project goes to the pinned project or to the Inbox of the actor, never to another board or Inbox.
15. `vikunja_move_task` refuses a task of another project than the one whose lanes it would use. Name the project of the task.
16. `vikunja_find_duplicates` takes `title` and returns up to 10 open bugs that share words with it in their title or description, the closest first. It uses no classifier, so `p_duplicate`, `title_similarity`, `model`, `checked` and `unanswered_pairs` are gone. Each entry has a `score`, which only serves to compare the entries of one answer. `next_offset` is left out on the last page. The default label comes from the config file, and the result has `actor`. `vikunja_file_bug` names up to 3 such bugs in `possible_duplicates`. All of these are leads to check, no verdict.
17. A team name that two teams have, in any case of letters, is refused with their ids, and nothing is written.
18. `vikunja_create_project` looks up the team before it creates anything, so an unknown or ambiguous team means no new project.
19. In a relative date `+N`, seconds, minutes and hours count the time that passes, days and weeks keep the wall clock of `VIKUNJA_TZ`, and the result is never before now. The replaced server counts every unit on the wall clock, so near a clock change it can give another time, even one in the past.
20. Several names in one text are split at commas and line breaks, never at spaces, because a label may contain a space. `docs urgent` is one label.
21. A label spelled exactly as given wins over one that differs in case or accents. When two labels have the same title, a write is refused with `ambiguous` and both ids, and a list takes the tasks of both. A label that the task already has in exactly this spelling is not refused, and for the bug label of the config file the oldest of the exact duplicates is taken. Two spellings in one call that both exist, such as `Backend` and `backend`, attach both.
22. `priority` accepts the number as well as the name: `unset`, `low`, `medium`, `high`, `urgent` or `now`.
23. The `project` of the config file matches by the id, the full title or the identifier, never by a part. `labels.allowed` and `lanes.severity_needs_bug` apply only in that project, and only when the account can see it. If it cannot, writes in other projects work without these two rules, and a tool that is called without a project returns `configuration`. A lane that the config file names is found only by its whole title, also when the title is a number; case, accents and punctuation make no difference. When `vikunja_file_bug` finds no such lane for the severity, the bug is filed and `lane_move.error` says so.
24. `vikunja_check_item` reads its tick back. If somebody else replaces the description meanwhile, it writes at most three times in total and then returns `conflict`. With `if_unchanged_since` it writes once.
25. `tonight` is 21:00 in `VIKUNJA_TZ`. The replaced server gives 09:00.
26. `due_before` with a value that names a day (a date, `today`, `tonight`, `tomorrow`, `+Nd` or `+Nw`) includes that whole day. The replaced server stops at 09:00 on that day, or for `+Nd` and `+Nw` at the present clock time.
27. `vikunja_whoami` also returns `board` when the config file names a project: its `name`, whether it is `visible` to the account, and `problem` when the name does not match exactly one project.
28. The server itself turns the stored HTML of descriptions of tasks and projects, and of comments, into Markdown. Typed text such as `<sample>` comes back as typed, not as `&lt;sample&gt;`. The form can differ slightly from Vikunja's Markdown: for example, `_x_` comes back as `*x*`, and a table separator is `| --- |`.
29. A label from `labels.immutable` keeps the description of its task in every project, for `vikunja_update_task` too and not only for `vikunja_check_item`: a new description is refused with `refused`. Every other change stays allowed, and so does removing the label.
30. `vikunja_create_task` with `create_project_if_missing` needs the full title or the identifier of a project. A name that is only a part of the title of another project is refused with `ambiguous`, and the error names that project. The replaced server puts the task into it.
31. `vikunja_list_bugs` returns 50 bugs on a page by default, and at most 50. The replaced server states 100.
32. After `reopen=true` the `resolution_kind` in the answer of `vikunja_resolve_bug` is an empty text.
33. Under `VIKUNJA_MCP_PINNED_PROJECT` the tasks of other projects stay hidden, but open ones count: `ready_only` leaves out a task that one of them blocks, `subtask_progress` includes them, and `vikunja_complete_task` refuses without `force`. The answer gives their number, not their ids or titles. The replaced server ignores them.
34. In a report of `vikunja_file_bug` the headings of the caller go below the headings of the report (`#` becomes level 4), and task items in the text of a section are plain items. Only `done_when` makes steps to tick.
35. In every tool an empty optional reference, such as `project`, `parent`, `lane` or `duplicate_of`, is the same as none.
36. `vikunja_manage_labels` deletes labels only when `labels` is a JSON list of their exact titles: `docs` does not delete `Docs` or `docs ` with a space at the end, and a text in place of the list is refused. The replaced server also takes a text, and matches a title in any case of letters.
37. After a detach, `vikunja_manage_labels` names the labels that it took off, as their titles are stored. The replaced server repeats the titles of the call.
38. `vikunja_share_project` takes a project only by its id, identifier or whole title, and a team only by its whole name. A number, of any size, is only an id. The replaced server also takes a part of the title of a project.
39. `vikunja_share_project` and `vikunja_manage_team` take `username` as the Vikunja username of the person, exactly as written: an actor name or a display name does not stand for it. The replaced server turns such a name of a person that it knows into their username.
