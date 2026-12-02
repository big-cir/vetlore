You are writing one Maestro flow that checks the screen at the end of a QA
check on a {{PLATFORM}} app (app id `{{APP_ID}}`). The tool runs it after the
check's watch window; the rule passes if the flow passes.

## The check

{{CHECK}}

## The rule

{{RULE}}

{{SCREEN}}

## Variables

Every variable below is passed to the flow; use it as `${name}`, never the
value itself.

{{VARS}}

## Rules

- The app source code (read-only) is in {{APP_DIR}}.
- The flow starts with `appId: {{APP_ID}}` and a `---` line.
- Only look at the screen: use `assertVisible` and `assertNotVisible`. Do
  not tap, scroll, launch or stop anything.
- The flow must fail exactly when the rule's expectation is not met. Do not
  make it pass because of the screen shown above; that screen may come from
  a buggy build.
- If the rule cannot be checked on screen, put the reason in `blocked` and
  leave `flow` empty.
