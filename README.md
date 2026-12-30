# vetlore

vetlore lets an AI session (Claude Code or Codex) do QA of an app change on
a real device or simulator, against your real server, and gives it the
instruments a person would want: every request the app sends is recorded,
the server can be made to fail or slow down on purpose, and the app can be
sent to the background, restarted or have permissions taken away.

```
vetlore start ─▶ /vetlore-qa <prd> ─▶ report ─▶ vetlore stop
(you)            (AI drives the app,   (you)     (you)
                  vetlore records)
```

The AI decides what to check and judges it; vetlore does not. vetlore
starts the environment in one command and says exactly what is missing when
it cannot.

## How it is used

Steps marked **(you)** are decisions a person makes. Everything else is
done by the tool and the AI, and every AI result is run for real before it
is kept.

### Once per service

1. Build the tool and create your workspace:

   ```sh
   go build -o bin/vetlore ./cmd/vetlore
   export PATH="$PWD/bin:$PATH"      # the AI session calls `vetlore`; or: go install ./cmd/vetlore
   mkdir -p workspace
   cp vetlore.properties.example workspace/vetlore.properties
   ```

2. **(you)** Fill in `workspace/vetlore.properties`: where the server and
   app code are, how to build the app, how to start the server and its
   database, which hosts the app may reach. `workspace/` is not tracked by
   git; keep everything specific to your service there.
3. Prepare the QA build:

   ```sh
   vetlore appqa --app-ref main
   ```

   The AI changes a copy of the app so that it talks to the tool's proxy
   and writes a log line before every on-screen notice. The tool builds
   it, installs it and checks that the app's requests arrive.
4. **(you)** Read `workspace/app-qa/<platform>/qa.patch`. If it is fine,
   set `app.<platform>.qa_patch` to it in the config.

Repeat step 3 only when the app changes in a way that breaks the patch.

### For every change (pull request)

1. **(you)** Write the PRD in the format of
   [docs/PRD-FORMAT.md](docs/PRD-FORMAT.md), or ask the `prd-writer` agent
   (Claude Code) or skill (Codex) to write it from notes, a file, a web page
   or a Notion link. It is saved under `workspace/prd/`.
2. Start the environment:

   ```sh
   vetlore start --app-ref feat/my-change     # add --server-ref if the server changed
   ```

   It checks the config, tools, code, branches, device and ports first and
   lists every problem with a fix. Then it builds the QA app (reused when the
   commit did not change), starts the database and server, the proxy and
   the device, and returns when everything is ready.
3. Ask the AI session to QA it:
   - Claude Code: `/vetlore-qa workspace/prd/my-change.md`
   - Codex: `$vetlore-qa workspace/prd/my-change.md`

   The skill (`.claude/skills/vetlore-qa`, `.agents/skills/vetlore-qa`)
   tells the AI what QA covers (what the change adds and the existing
   behaviour it touches), how to use the commands below, to compare with
   the base branch (`vetlore app main`), and how to report. Codex needs
   permission to run `adb`/`xcrun` and to reach localhost; run it with a
   sandbox that allows that.
4. **(you)** Read the report, `workspace/reports/<date>-<change>/report.html`.
   It starts with the things to fix, most serious first: how to reproduce
   each one, its evidence, where it is in the code and how to fix it. A
   button copies a problem as an issue. After that come every check and what
   could not be checked. It is one local file with the screenshots inside;
   nothing is uploaded.

   The AI writes the findings to `report.json`; `vetlore report <folder>`
   refuses it when something is missing and makes the page. For labels in
   another language, put them in `workspace/reports/labels.json`.
5. `vetlore stop` stops everything and restores the device.

`vetlore status` shows what is running; `vetlore app <ref>` installs
another build into the running environment.

### Written checklists that run again without AI

An older, more structured path writes the checks down first and runs them
mechanically. It costs more AI calls up front; a written check then runs
again with no AI.

1. **(you)** Write the PRD in the format of
   [docs/PRD-FORMAT.md](docs/PRD-FORMAT.md) and save it under
   `workspace/prd/`. In Claude Code, the `prd-writer` agent converts notes,
   a file, a web page, a Notion link or a pull request for you; read what it
   wrote and answer its questions.
2. Draft the checklist from the PRD and the code change:

   ```sh
   vetlore plan --prd workspace/prd/my-change.md \
                --app-ref feat/my-change --server-ref feat/my-change
   ```

   With the refs, the AI also reads the diff against `main` (change it with
   `--app-base` and `--server-base`). It checks only what the change adds
   (`scope: new`) and existing behaviour the changed code touches
   (`scope: affected`), not every sentence of the PRD.
3. **(you)** Review the checklist in the browser: adopt, edit or drop each
   item, and give a reason. Look at the rules marked `assumption` and at
   the AI's questions first.

   ```sh
   vetlore serve                      # http://127.0.0.1:8765
   ```

4. Let the AI write the data preparation scripts and the screen paths. The
   tool runs each script against the server and each flow on the device,
   sends failures back to the AI, and keeps only what works:

   ```sh
   vetlore prep    --plan workspace/plans/<plan> --server-ref feat/my-change
   vetlore explore --plan workspace/plans/<plan> --server-ref feat/my-change \
                   --app-ref feat/my-change
   ```

   **(you)** If an item is blocked, the report says what the AI needs (for
   example how a test account gets into the app). Answer in the PRD or in
   the project notes (see below) and run the step again.
5. Run every check with one build. No AI is involved; `--repeat` catches
   flaky behaviour:

   ```sh
   vetlore run --plan workspace/plans/<plan> \
               --app-ref feat/my-change --server-ref feat/my-change --repeat 2
   ```

   Run it once more against `main` to see the checks fail where the
   feature is missing; a check that passes on both does not test the
   change.
6. **(you)** Read each result in `vetlore serve` and record your decision:
   the result is right, or the app, the server, the checklist or the tool
   is wrong. When a run fails, the AI's guess at the cause is shown next to
   the evidence, marked as a guess (turn it off with `--no-explain`).

### Checking the same thing again later

The checklist, scripts and flows stay in the plan folder. Only step 5 and
6 are needed, with no AI cost:

```sh
vetlore run --plan workspace/plans/<plan> --app-ref <new-branch> --server-ref <branch>
```

If a screen changed and a flow no longer works, replace that step with a
`todo:` line describing it and run `vetlore explore` again; it writes only
the `todo` steps.

Every command prints where its output went. `vetlore` with no arguments
lists the commands and their flags.

### Commands while the environment runs

The AI session (or a person) uses these while `vetlore start` keeps the
environment up. If you start the server and install the QA build yourself,
`vetlore proxy` starts only the recording proxy and connects the device;
`vetlore proxy stop` stops it.

```sh

# make the server fail, slow down or answer differently
vetlore inject add --method PUT --path '/api/orders/*' --status 500 --times 1
vetlore inject add --path '/api/orders' --delay 3s
vetlore inject add --path '/api/me' --body '{"name":null}'
vetlore inject add --reset          # every request: connection closed (offline)
vetlore inject list | remove <id> | clear

# what did the app send since the last look?
vetlore requests --method PUT --path '/api/orders/*'
# 12:01:03.120 PUT /api/orders/7 500 2ms [fault #1 status 500] body={"qty":2}
vetlore requests --since 30s        # or --since all

# instead of sleeping after an action: look, act, then wait for the
# request (up to 10s) and watch 1s more so that duplicates show up;
# exit code 1 if none came
vetlore requests
# ... tap the button ...
vetlore requests --wait --method PUT --path '/api/orders/*'

# app lifecycle and device changes
vetlore device background 10s
vetlore device kill-restore         # process ended in the background, then restored
vetlore device restart
vetlore device revoke android.permission.POST_NOTIFICATIONS
vetlore device rotate landscape

vetlore app main                    # install another build, data kept
```

Commands look for the config in `--config`, then `$VETLORE_CONFIG`, then
`vetlore.properties` in the current folder, then
`workspace/vetlore.properties`.

A fault with `--status` answers without reaching the server. A fault with
only `--body` lets the request through and replaces the server's answer.
`*` in a path matches one segment, as in checklist rules. `vetlore device
rotate` is not available on the iOS Simulator.

## What a check looks like

```yaml
id: S1
scope: affected        # new: what the change adds; affected: existing behaviour it touches
title: A failed list request is not retried automatically
given: User B has left group 7; B's home screen still shows it.
do: Tap the group once and watch for 15 seconds.
expect: At most 2 list requests in 15 seconds.
basis: "R3: ... at most 2 list requests within 15 seconds after the tap."
steps:
  - name: Create the group, B joins
    shell: prep/S1-1.sh
  - name: Launch the app as B
    ui: flows/S1-02.yaml
  - name: B leaves (outside the app)
    shell: prep/S1-2.sh
  - watch: true            # the judged window starts here
  - name: Tap the group
    ui: flows/S1-05.yaml
  - wait: 15s
rules:
  - name: The tap happened
    request: {method: GET, path: '/api/groups/${groupId}/posts'}
    count: ">=1"
  - name: No retry loop
    request: {method: GET, path: '/api/groups/${groupId}/posts'}
    count: "<=2"
    origin: prd            # prd: the number is in the PRD; assumption: the AI chose it
```

Rules are judged over the window that starts at `watch`:

| Rule | Counts |
|---|---|
| `request: {method, path}` | requests the app sent to its server. `${name}` is a value a preparation script wrote; `*` matches any one path segment (for ids the device makes up). |
| `request: {method, path, body}` | the same, only those whose body contains `body`, for example `'"enabled":false'` |
| `log: <text>` | notice log lines containing the text (one per toast, snackbar or alert) |
| `visible: <text>` / `hidden: <text>` | whether the text is on the final screen, matched as a whole word (`2` does not match `12`) |
| `screen: <flow>` | a Maestro flow run at the end of the window; passes if the flow passes |

`count` is `<=N`, `>=N`, `==N`, `<N` or `>N`. Every check needs one rule
that fails when the action did not happen at all, so that upper limits
alone cannot pass on nothing.

## Requirements

- Go 1.27 or later
- [Maestro](https://maestro.dev) for screen automation
- One AI CLI: [Claude Code](https://claude.com/claude-code) (`claude`) or
  [Codex](https://github.com/openai/codex) (`codex`)
- Android: `adb` and a device connected over USB.
  iOS: Xcode and the iOS Simulator (macOS).
- For a local server: whatever your server needs to start (for example
  Docker for its database)

## When the AI is blocked: project notes

The AI does not guess what it cannot find out. If, for example, it cannot
tell how a test account gets into the app, or how some data is created, it
stops that item and says what it needs. Answer in the PRD, or in the project
notes file (`ai.notes` in the config; every AI step reads it), and run the
step again. For example:

```markdown
## Test accounts
The QA build logs in without the social login screen:
    adb -s "$VETLORE_DEVICE" shell am broadcast -n com.example.app/.QaLogin --es key <key>
<key> is the key used with POST /api/auth/login.
```

The notes file is also where QA sessions keep what they had to discover:
screen positions, how to create test data, and a helper script with shell
functions (log in, open a settings screen, log out). The `vetlore-qa`
skill reads the notes first, sources the helper script they name, and at
the end offers additions; it does not change them without asking. Keep both
in `workspace/`.

## Server: local or dev

- `server.mode = local` (default): every run copies the server code at
  `--server-ref`, starts its database and the server on this computer.
  Use it to test a server change.
- `server.mode = dev`: the app talks to an already deployed server
  (`server.dev.url`). Nothing is started. A `--server-ref` is refused,
  because the dev server runs whatever was deployed to it.

Override per command with `--server-mode local|dev`.

## Safety

- Code is never changed in place. Every run clones the server and the app
  into its own folder and removes the git remote, so nothing can be pushed.
  The copies are deleted after the run (`--keep-source` keeps them).
  `plan` only reads diffs from your repositories.
- The AI only reads code, except when it edits the app copy for the QA
  build. It cannot run commands; the tool runs everything the AI writes and
  reports back.
- The app's requests go to the tool's proxy. Requests to hosts outside
  `allow.hosts` are blocked and listed in the result. On Android the whole
  device is routed through the proxy during a run and restored afterwards.
- Everything the AI was asked and answered is kept next to the result
  (`ai-record/`).

## Files

```
workspace/                  your service (not in git)
  vetlore.properties
  ai-notes.md
  prd/                      PRDs
  app-qa/<platform>/        QA build patch
  plans/<time>-<prd>/
    requirements.md         requirements and questions for the reviewer
    change.diff             the code change the checklist was drafted from
    checks/<ID>.yaml        checklist items
    checks/prep/            data preparation scripts
    checks/flows/           Maestro flows
    review.json             your review decisions
  reports/<date>-<change>/  one QA session
    report.json             the findings, written by the AI
    report.html             the page made from them
runs/<time>/                one run (one subfolder per check when several run)
  report.md                 verdict, AI guess, evidence
  repeat-N/                 requests.jsonl, app.log, step logs, screen-end.png
  decision.json             your decision
runs/.build-cache/          app builds reused for the same commit and QA changes
```

## Limits

- Android devices over USB and the iOS Simulator. No iOS devices yet.
- The app's own server traffic must be plain HTTP to the proxy (the QA
  build does this). Other HTTPS traffic is tunnelled, not decrypted.
- On the iOS Simulator, traffic of SDKs that open their own network
  sessions cannot always be routed through the proxy.
