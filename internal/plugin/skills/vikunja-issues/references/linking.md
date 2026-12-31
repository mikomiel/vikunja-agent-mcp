# Link tasks

Which link says what, and in which direction to write it.

## Choose the link

`vikunja_relate_tasks` reads like a sentence: `task_id`, then `kind`, then `other_task_id`.

| `kind` | The sentence | Use it when |
|---|---|---|
| `blocked` | `task_id` waits for `other_task_id` | the first one cannot be done before the second one |
| `blocking` | `task_id` holds up `other_task_id` | the same, seen from the other side |
| `subtask` | `task_id` has the part `other_task_id` | the second one is a part of the first one, see [Work on a large goal](epics.md) |
| `parenttask` | `task_id` is a part of `other_task_id` | the same, seen from the other side |
| `duplicateof` | `task_id` repeats `other_task_id` | both are the same; to close the bug as well, use `vikunja_resolve_bug` with `duplicate_of` |
| `related` | they have something to do with each other | a reader of one should know of the other |

- One call is enough. Vikunja writes the other side of the link itself. A second call with the ids swapped says the opposite, except for `related`.
- Link when you make the task: `vikunja_file_bug` takes `parent` and `related_to`, and `vikunja_create_task` also takes `blocked_by`.
- To correct a link, call `vikunja_relate_tasks` with the same ids and `kind` and with `remove` set to true. Then make the right one.

## Say that a task is blocked

A blocked task is not in the lists with `ready_only`, so nobody picks it up. It comes back when the task that it waits for is closed.

- Use `blocked` only when the work cannot be done before the other task. Two tasks that change the same file are `related`: say in a comment which one should go first.
- Do not let an urgent bug wait for an idea or a large plan.
- Waiting for the decision of a person is not a link. Ask, as [Ask a person](working.md#ask-a-person) says.
