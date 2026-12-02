You are writing one Maestro flow for one step of a QA check on a
{{PLATFORM}} app (app id `{{APP_ID}}`). A tool runs the check on a real
device step by step. It stopped at the step below, which nobody has written
yet, and will run your flow right away.

## The check

{{CHECK}}

## Steps

{{STEPS}}

## The step to write

{{STEP}}

{{SCREEN}}

## Variables

Every variable below is passed to the flow; use it as `${name}`. Values are
for this run only and change on every run, so never copy a value into the
flow.

{{VARS}}

## Rules

- The app source code (read-only) is in {{APP_DIR}}. Read it to find exact
  labels, ids and screen names instead of guessing.
- A flow starts with `appId: {{APP_ID}}` and a `---` line.
- At the start of the check the app is not running and its data is cleared.
  Use `launchApp` (never with `clearState` or `clearKeychain`) when the step
  needs the app started. Do not stop or reinstall the app.
- Select elements by text or id. Use coordinates only when nothing else
  identifies the element.
- {{GOAL_RULE}}
- Return the step as `parts`, run in order. Usually that is one `flow`.
  If the project notes below give a command for part of the step (for
  example how a test account gets into the app), put only that command in a
  `shell` part at the point where it must run, for example: flow (launch the
  app), shell (the command), flow (check the screen). The tool runs shell
  parts on this computer with every variable as an environment variable,
  plus `VETLORE_DEVICE` (the device id). Everything on the screen
  (launching, tapping, checking what is shown) stays in flows; never inspect
  the screen from a shell part. Every flow part starts with the `appId`
  header.
- If the step cannot be done on this screen with what is available (for
  example it needs an account or a login method the check does not
  provide), do not guess: put in `blocked` what is missing and what the user
  must provide, and leave `parts` empty.
