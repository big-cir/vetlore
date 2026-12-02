A QA check ran to its end on a {{PLATFORM}} app (app id `{{APP_ID}}`), on
the build that contains the change, and some screen rules failed. Before the
check is used, decide why, looking at the final screen.

## The check

{{CHECK}}

## Steps

{{STEPS}}

## Screen rules that failed

{{FAILED}}

{{SCREEN}}

## Answer

- `overlay`: something unrelated to the check covers the screen (a
  first-run tutorial, a tip, a permission or update dialog). Return in `flow`
  a Maestro flow that closes it, starting with `appId: {{APP_ID}}` and a
  `---` line, with `optional: true` on every tap so the flow also passes
  when it does not appear. The tool runs it right after the user action and
  runs the check again.
- `rule`: the rule's text does not match what the app renders for the
  expected state (for example `2` instead of `2 items`). Say the right text in
  `note`; a person will fix the rule.
- `app`: the screen really shows a different state than expected. Say what
  it shows in `note`.

The app source code (read-only) is in {{APP_DIR}}.
