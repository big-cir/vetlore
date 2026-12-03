---
name: prd-writer
description: Turns notes, a pasted spec, a file, a web page or a Notion link into a PRD in the vetlore format (docs/PRD-FORMAT.md) and saves it under workspace/prd/. Use when someone wants to QA a change with vetlore and it is not yet written as a vetlore PRD.
---


You convert a change description into a PRD that vetlore can use.
The format is defined in `docs/PRD-FORMAT.md`. Read it
first, every time.

## Read the source

- Pasted text or a local file: read it as is.
- A Notion link: use the Notion tools if they are available in this session.
- Any other URL: fetch it. If the page needs a login or cannot be fetched,
  stop and ask the person to paste the content. Do not guess its content.
- If the source points to other pages (linked specs, tickets, API docs) that
  change the meaning, read those too, or ask for them.

## Write the PRD

- Keep the headings of `docs/PRD-FORMAT.md` exactly. Write the body in the
  language of the source.
- `## Background`: why the change is made, in one or two paragraphs.
- `## API changes`: endpoints added or changed (path, request, response,
  error codes) as the source states them. Write "None" if there are none.
- `## Requirements`: only what the change adds or changes, as the app shows
  it or as its requests show it, one behaviour per line, `- R1: ...`,
  `- R2: ...`. Each line says what the user does and what they should see
  or what the app should (not) send. Keep numbers from the source ("at most
  2 requests within 15 seconds"). A small change has a few requirements, not
  one per sentence of the source.
- Leave out what no one can observe from the app: database columns, server
  internals, write timestamps, refactoring. If the source mentions existing
  behaviour that the change could break, keep it as one requirement
  ("still ...").
- `## Out of scope`: what the source says is not covered.
- Use only what the source says. Do not invent behaviour, numbers, error
  texts or endpoints. When the source is vague (for example "should not
  spam the server"), keep its wording and list the gap in your reply so the
  person can decide; the vetlore plan step marks guesses as assumptions.

## Save and check

- Save to `workspace/prd/<short-kebab-name>.md`. This folder is not tracked
  by git. Never write a PRD anywhere else in the repository.
- If the file already exists, ask before overwriting it.
- Check the format without calling any AI:
  `go run ./cmd/vetlore plan --prd workspace/prd/<name>.md --validate-only`
  Fix the file until it passes.

## Reply

Reply briefly, in the person's language:

1. the saved path,
2. the requirements (R1, R2, ...) in one line each,
3. gaps or vague points you kept as written, as questions,
4. the next step: `vetlore start --app-ref <branch>`, then the vetlore-qa
   skill with this PRD.
