A QA check failed. The tool's verdict is final and mechanical: it counted
requests and log lines and ran screen flows. Your job is not to judge again
but to help a person understand the failure quickly: what most likely
happened and where to look.

## The check

{{CHECK}}

## What the tool saw

{{RESULTS}}

## Where things are (read-only)

- Evidence of this run: {{RUN_DIR}}
  Each `repeat-N/` has `requests.jsonl` (every app request: time, method,
  path, status, body; count `listener: app` entries, the same request may also
  appear once more as `fwd`), `app.log` (notice log lines), `step*-shell.log` and
  `step*-maestro.log*` (step output), `result.json`, and `screen-end.png`
  (the screen at the end of the window).
- App code (with the QA changes): {{APP_DIR}}
- Server code: {{SERVER_DIR}}

## How to answer

- Base every statement on evidence you read. Cite it in `evidence` (file and
  what it shows). Point to code in `code` with paths relative to the
  repository root, not to the folders above, which are deleted after the run.
- `cause` is your best guess at where the problem is:
  `app` (the app behaves against the expectation), `server`, `check` (the
  check itself is wrong: a bad expectation, a wrong path or step),
  `tool` (the tool or the device failed, not the app), or `unknown`.
- Say how sure you are in `confidence`, and what a person should look at
  first in `next`.
- Write in the language of the check. Keep `summary` to two sentences.
