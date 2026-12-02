# PRD format

`vetlore plan --prd <file>` reads a PRD written in this format. The AI turns it
into a checklist, so every requirement must be something a person could see
happen in the app.

Write the body in any language. Keep the headings below exactly as they are;
the tool checks for them before calling the AI.

```markdown
# <Title>

## Background
Why this change is made. One or two paragraphs.

## API changes
Endpoints that are added or changed: path, request, response, error codes.
Write "None" if the change is server-only behaviour.

## Requirements
- R1: One observable behaviour per line.
- R2: Say what the user does and what they should see,
      e.g. "A user who left a group cannot see its posts; the app shows an
      error notice once and does not keep retrying."

## Out of scope
What this change does not cover and should not be checked.
```

Rules:

- `## Background`, `## Requirements` are required. `## API changes` and
  `## Out of scope` are optional but help the AI avoid wrong checks.
- Every requirement line starts with an id: `R1:`, `R2:`, ...
  Checklist items point back to these ids.
- Prefer numbers to adjectives: "at most 2 requests within 15 seconds" rather
  than "should not spam the server". When the PRD has no number, the AI marks
  its own guess as an assumption so a reviewer can see it.

A Claude Code agent that converts notes, Notion pages or other links into this
format is in `.claude/agents/prd-writer.md`.
