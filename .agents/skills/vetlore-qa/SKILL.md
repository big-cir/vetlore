---
name: vetlore-qa
description: QA one app change on a real device or simulator with vetlore. Checks what the change adds and the existing behaviour it touches, with recorded requests, fault injection and app lifecycle commands, compares with the base branch, and writes a report. Use when someone asks to QA a change, a PR or a PRD with vetlore.
---

# QA one change with vetlore

You do the QA yourself: read the change, drive the app, judge what you see.
`vetlore` gives you the environment and the instruments. It does not judge.

## Inputs

- A PRD (usually `workspace/prd/<name>.md`) or a description of the change.
- The app branch with the change, and the base to compare with (default
  `main`). If the person did not say, take them from the PRD or ask once.

## 1. Environment

Run `vetlore status`.

- Not running: run `vetlore start --app-ref <branch>` (add
  `--server-ref <branch>` if the server changed too). It checks everything
  first. If it prints `✗` lines, show them to the person with their `fix:`
  lines and stop: those need a person (a cable, a setting, Docker).
- Running with another app ref: `vetlore app <branch>`.

`vetlore status` shows the app code copy, the server code, the request log
and the project notes file. Read code there, not in the person's working
tree.

## 2. Decide what to check

QA of a change covers two things, and nothing else:

- **new**: the behaviour the change adds or changes.
- **affected**: existing behaviour that the changed code also runs through
  and that could break.

Read the PRD, then `git diff <base>...<branch>` in the app code copy (and
the server code if it changed). Find who else calls the changed code. Write
a short list before touching the device: id, scope (new/affected), what you
will do, what you expect. A small change needs a handful of items. Include
the failure cases the code handles (errors, retries, slow answers, app sent
to background, process restarted) only where the change touches them.

Then rework that list, without making it longer. Checks that each do one
thing from a clean start miss bugs that need two things to meet. Where the
list has an action that leaves something unfinished or unsaved, and an event
that can happen meanwhile (leaving and coming back, a changed mind, a second
request, a failure, the target being replaced or removed), merge them into
one check:

start -> leave the work unfinished -> the event happens -> finish the work ->
compare with what was there before the event

Name the concrete thing that must survive or win (the text entered, the item
picked, the last value sent), so that losing it fails the check. Merge only
what a user could really do, and keep what each original check was for.

Preserve distinct ways of performing the same user action when they exercise
different code paths. Before finalizing the plan, check for paths lost during
merging and restore them or briefly explain why they can be omitted.

## 3. Check each item

Read the project notes file first (`notes:` in `vetlore status`). It says
how to log in and other facts earlier QA sessions found, and may name a
helper script: source it and use its functions instead of finding screen
positions and commands again.

Drive the app with the platform's own tools: `adb shell input`, `adb shell
uiautomator dump` (Android), `xcrun simctl` (iOS Simulator), or Maestro
flows if Maestro is installed.

Instruments:

```sh
vetlore requests                       # requests since you last looked (also marks "now")
# ... do the action ...
vetlore requests --wait --method PUT --path '/api/items/*'
                                       # new since the last look; waits up to 10s, then 1s more for duplicates
vetlore requests --since all --full    # everything, whole bodies
vetlore inject add --method PUT --path '/api/items/*' --status 500 --times 1
vetlore inject add --path '/api/items' --delay 5s
vetlore inject add --reset             # every request fails (offline)
vetlore inject clear
vetlore device background 5s | restart | kill-restore | revoke <perm> | grant <perm> | rotate landscape
vetlore app <ref>                      # install another build (data kept)
```

Rules that save time and avoid wrong verdicts:

- Look once (`vetlore requests`), act, then `vetlore requests --wait`. Do
  not use `sleep` to wait for requests; use it only for screen animations,
  and keep it short (1-2s).
- `vetlore inject clear` after every item that used faults.
- Count requests, not just their presence: a duplicate request is a finding.
- When something fails, repeat it once before calling it a failure, and say
  how many times it happened ("5 of 5").
- If you do the same multi-step action twice, put it in a small shell
  function and reuse it (in the helper script if the notes name one).
- Do not change the app or server code, and never push.

## 4. Compare with the base

For the items that show the change (and any failure you found), install the
base build with `vetlore app <base>`, repeat them, then go back with
`vetlore app <branch>`. A requirement that already holds on the base is not
evidence that the change works; a failure that also happens on the base is
an existing problem, not one this change added.

Where a problem came from and whether it is safe to release are separate
questions. An existing problem that harms users is still a release risk. The
base may also differ from the released version, so a failure on the base does
not show that users already have it.

## 5. Report

The point of the QA is the list of things to fix. Always save it to a file;
do not leave it only in the conversation.

Make a folder `reports/<date>-<change>/` next to the project notes file.
Copy the screenshots you use as evidence into it and write `report.json`, in
the language of the PRD (or of the person, without a PRD):

```json
{
  "title": "", "lang": "en", "date": "2026-01-31",
  "app": "name and commit", "base": "commit", "device": "model, OS version",
  "summary": "two or three sentences: what must be fixed and what works",
  "problems": [{
    "id": "P1", "title": "",
    "risk": "high | medium | low",
    "risk_reason": "how badly it harms users, how likely it is, whether they can recover",
    "origin": "change | existing | unknown",
    "symptom": "what the user sees",
    "steps": ["one action per step, from a state anyone can reach"],
    "expected": "", "actual": "", "reproduced": "3 of 3",
    "cause": "", "cause_confirmed": false,
    "code": ["path/File.kt: function()"],
    "fix": "what to change",
    "requests": ["request lines with times"],
    "screenshots": [{"file": "p1.png", "caption": ""}]
  }],
  "checks": [{
    "id": "C1", "item": "", "scope": "new | affected",
    "did": "", "expected": "", "result": "",
    "base": "result on the base, or why it was not compared",
    "verdict": "PASS | FAIL", "problems": ["P1"]
  }],
  "not_checked": [{"item": "", "why": "", "how": "what would make it checkable"}]
}
```

- Read the code behind each problem to fill in `cause`, `code` and `fix`.
  Set `cause_confirmed` only if the code or a test shows it; otherwise say
  what is still a guess.
- `origin` and `risk` are separate questions. Judge the risk the same way
  whatever the origin.
- In `reproduced`, say it if a fault was injected or data was made by hand.
- Leave tokens, passwords and personal data out of the requests and
  screenshots.

Then run `vetlore report <folder>`. It checks that nothing is missing and
writes `report.html`, one file with the screenshots inside. If it prints
errors, correct `report.json` and run it again. Do not write the HTML
yourself. For a language other than English, put the translated labels in
`reports/labels.json` once; the names are in `internal/report/report.go`.

Look at the page once, then tell the person: the things to fix, most
important first, what could not be checked, and the path of the page with
the command that opens it. Do not upload it anywhere.

Also list notes worth keeping for next time: facts you had to discover
(login steps, screen positions, how to create test data) and helper
functions you wrote. Offer to add them to the project notes file and its
helper script; do not edit either without asking.

Leave the environment running and tell the person `vetlore stop` stops it.
