# Work on a large goal

How to split a goal into tasks, keep its plan true, take it over, and close it.

A task that stands for a goal and holds other tasks is often called an epic. If the board has a label for it, often `epic`, use it: `vikunja_list_tasks` with `ready_only` then leaves the goal out, and `vikunja_claim_task` refuses it, so that nobody takes the whole.

## Decide whether you need one

- One person can do it in one change: make one task, with a checklist for its steps.
- It has parts that can be done, checked and closed each on its own: make a task for the goal, and one for each part.

If nobody asked you to plan the work, propose the split before you make the tasks.

## Split it

1. Make the task of the goal with `vikunja_create_task`. Its description says what is true when the goal is reached and how to see that, what must stay as it is, what is already decided, and in which order the parts come.
2. Make a task for each part that one person can finish alone, with the goal as `parent`. Give each part one parent. If it also helps another goal, link it to that one as `related`.
3. Use `blocked_by` only for a part that cannot be done before another one. See [Link tasks](linking.md#say-that-a-task-is-blocked).
4. Do not repeat the parts as a checklist of the goal: two lists soon disagree. A checklist there is for the checks of the whole.

A part is good when somebody who reads only that part can finish it:

| It says | Weak | Strong |
|---|---|---|
| What is true afterwards | `Improve the import` | `The import refuses a file without rows and names the file` |
| Where | `In the code` | `importer/csv.py`, and the format of the export stays as it is |
| How to check it | `Test it` | `demo import empty.csv` ends with status 1 |
| How to do it, if you have an idea | `Rewrite the parser` | `A guess: count the rows before the first write` |

## Keep the plan true

- The description of the goal holds the plan that counts now. When the plan changes, change the description with `vikunja_update_task`, and say in a comment what changed and why. A new plan that stands only in a comment leaves the old one above it, and the next reader follows that. The call replaces the whole text, so start from the present one. If it holds a checklist, the call also needs `replace_checklist`, and you have to keep the ticks.
- Write down a decision of a person as a comment: who decided, when, and what exactly it covers. The comment is a record. It allows nothing beyond that.
- The state of a part stands on the part. Do not copy it to the goal.
- Claim and work on the parts, not on the goal. When you find a bug on the way, give it the same `parent` only if the goal cannot be reached without the fix. Otherwise use `related_to`.

## Take it over

1. Read the goal with `vikunja_get_task`, and its comments with `vikunja_list_comments`. `subtask_progress` shows how many parts are closed.
2. List the parts with `vikunja_list_tasks`: the goal as `parent`, and `include_done` set to true. Read all pages. Only this list has every part, also those in other projects, and `blocked_by` names the open tasks that a part waits for.
3. List them again with `ready_only` set to true, all pages: `skipped_blocked` says why an open part has to wait. This list has only the parts in the project of the goal. Whether a part in another project is ready, you see on the part itself.
4. Read each open part in full, also its last handoff. Tasks and comments say what somebody believed when they wrote. Check what your next step rests on at its source: whether the change is merged, whether the test passes.
5. Where the board is behind, correct it: close a part that is done, with the evidence, and say in a comment what else you found.
6. Take a ready part, first one that others wait for, as [Pick up work](working.md#pick-up-work) says. A part in progress belongs to somebody until you know that the work has stopped.

What a person allowed the one before you is not allowed to you. Ask again when a step needs it.

If somebody asks how far it is, name the parts in five groups: done, in progress and by whom, blocked and by what, waiting for a person and for which answer, and ready. If no part is ready, say what each one waits for. Do not start a blocked one.

## Close it

1. Close every part: with the evidence that it is done, or with the reason why it is not needed any more. The tools refuse to close the goal while a part is open. Do not force it.
2. Check the goal itself, as its description says. Closed parts do not prove that the whole works.
3. Make a task of its own for what is left over, and link it as `related`.
4. Close the goal with `vikunja_complete_task`. Say in `comment` what you checked and what was left out.
