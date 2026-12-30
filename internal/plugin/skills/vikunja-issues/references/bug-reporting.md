# Write a bug report

How to file a defect that somebody else can confirm, fix and close without asking you.

`SKILL.md` has the steps and the arguments of `vikunja_file_bug`. This file says how to fill them.

## Decide what to file

- File what stays broken when your present work ends. What you fix now needs no bug.
- Check how the thing should behave: read its documentation, its tests or the code that uses it. If that does not settle whether it is a defect, file it with `assessment` set to true, and say what would settle it.
- File one bug for each defect. Two defects are separate when one can be fixed without the other. Link them with `related_to`. A bug that holds two can never be closed for one of them.
- Several symptoms with one cause are one bug. Name them all in `evidence`.

## Look for the same bug under another name

The reporter before you may have used other words. Search for the component, for a part of the error text and for what a user sees. A bug that is there already gains from a comment only when you add something: a newer version that still fails, another place, a shorter way to repeat it, or more harm than it says.

## Give evidence

- Say what you ran or did, what you expected, what happened, and the version or commit. Give the shortest way to repeat it. If you cannot repeat it, say when and how often you saw it.
- Quote the lines that matter as text in a code block, not the whole log. Take out passwords, tokens, personal data and private addresses first.
- Name code by path and function, such as `importer/csv.py`, `read_header`. A line number moves with the next change, so add the commit when you give one: `importer/csv.py:88` at `4f2a91c`.
- Keep what you saw apart from what you conclude, and write down what you did not check.

## Keep the cause apart from the symptom

`summary` and `evidence` say what goes wrong. Why it goes wrong is a second claim, and it needs its own evidence. When you have not tested it, call it a guess in `fix`, and name the check that would decide it: "Perhaps the header is read twice. To check: log the offset before the second read." Whoever takes the bug tests the guess before the fix. When it turns out to be wrong, say so in a comment, so that the next person does not follow it again.

## Rate the harm

- In `impact`, say who meets it, how often, what they lose, and the way around it if there is one.
- Rate what happens now. "It can go wrong later" is a reason to write down, not a reason for `P0`.
- A defect that you have just found looks worse than it is. Before you take one of the two highest severities, compare it with an open bug that has that severity.
- A missing test is as bad as what it lets through. While nothing is broken, that is one of the lower severities.

With the default names, on an import that people use every day:

| What happens | Severity |
|---|---|
| Rows are lost without a message | `P0` |
| Every import fails, and there is no other way to load the data | `P1` |
| Files from one program fail, and saving them again helps | `P2` |
| The message at the end has a spelling mistake | `P3` |

## Name the component

Read the titles in `vikunja_list_bugs` and take the name that other bugs of the same part have. Only when there is none, make a short lowercase name for the part itself, not for a file, a team or a symptom. One name for one part lets the next person find all its bugs with one search.

## Write steps for `done_when`

Give steps when it takes more than one check to prove the fix. For most bugs 2 to 6 are enough. Each step states a result that somebody else can see in a command, a page or a merged change. One step is a test that fails without the fix. The last one is a check in the place where the defect was seen.

| Not a step | A step |
|---|---|
| `Clean up the parser` | `A test imports a file with a byte order mark and finds the first column` |
| `Make sure that it works` | `The file from the report imports with version 1.4.1 and gives 120 rows` |

## Weak and strong

| Field | Weak | Strong |
|---|---|---|
| `summary` | `the import is broken` | `a file with a byte order mark loses its first column` |
| `evidence` | `It does not work with some files.` | ``Ran `demo import bom.csv` with version 1.4.0. Expected three columns, got two and no message.`` |
| `impact` | `Bad for users.` | `Files saved by a common spreadsheet program lose the column "id". Way around it: save them without the mark.` |

A whole report, with a cause that is only a guess:

- `component`: `import`
- `summary`: `a file with a byte order mark loses its first column`
- `severity`: `P2`
- `found_while`: `Loading a customer list for the demo.`
- `evidence`: ``Ran `demo import bom.csv` with version 1.4.0. Expected the columns id, name and city. Got name and city, and no message. The same file without the mark gives all three. Not checked: files in UTF-16.``
- `impact`: `Files saved by a common spreadsheet program lose the column "id". Way around it: save them without the mark.`
- `fix`: ``A guess: `read_header` in `importer/csv.py` compares the first name with the mark still in front of it. To check: print the first name with its escapes. If that is it, skip the mark before the header is read.``
- `done_when`: `A test imports a file with a byte order mark and finds the column id`, `The file from the report imports with all three columns`
