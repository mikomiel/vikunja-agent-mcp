# Sort a backlog

How to check every open bug on a board, and what to do with each one.

Change a task only when somebody asked you to sort the board. Otherwise report what you would change.

1. Read all pages of `vikunja_list_bugs` with `ready_only` set to false, so that you see every open bug. The worst come first.
2. Read each bug with `vikunja_get_task` before you judge it, and its comments with `vikunja_list_comments`.
3. Check whether it still happens. An old report is not wrong because it is old.
4. Then do what fits:
   - It is fixed or gone: close it, as [Close](working.md#close) says.
   - It is the same as another one: keep the one with the better evidence, add to it what is missing, and close the other as `duplicate`.
   - Nobody has confirmed it: `vikunja_list_bugs` with `ready_only` set to true names such a bug in `skipped_blocked`, with the reason `ASSESSMENT` and the label that says so. That label can have any title, and a label `assessment` can mean something else. If the bug holds, say how you confirmed it in a comment, and remove the label that the reason names with `remove_labels` of `vikunja_update_task`. If it does not hold, close it as `notabug`. If you do not see the reason, because only the worst 10 are named or the bug is also blocked or in progress, leave its labels.
   - It waits for another task: `vikunja_relate_tasks` with `kind` set to `blocked`. `task_id` is the one that waits. See [Link tasks](linking.md).
   - Its severity is wrong: if the board has a lane for the right one, and the bug is not in a lane for work in progress or on hold, move it there with `vikunja_move_task`, which also sets a priority. Severities can share a lane, and then it sets that of the worst one. So compare `priority` in the answer. When it is not right, or there is no move, pass the severity as `priority` to `vikunja_update_task`. Say why in a comment.
   - It is too vague to work on: ask one precise question in a comment.
5. Report the numbers: read, changed, closed, and left open with a question.
