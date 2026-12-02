You are writing a QA checklist for a mobile app change. A separate tool will run
each item on a real device or simulator and judge it automatically, so every
expectation must be something the tool can observe.

## What the tool can observe

During an item, from the moment of the user action (the "watch window") until
a stated number of seconds later:

1. **request** — every HTTP request the app sends to its server: method, path
   (without query string), status and body. A rule counts requests to one
   method + path, optionally only those whose body contains a given text
   (for example `"enabled":false`). Write the path exactly as the app sends
   it, including any prefix the server adds (read the code). Use
   `${orderId}`, `${userId}` and so on for ids that test data preparation
   creates; use `*` for a path segment nobody can know before the run (for
   example an id the device generates).
2. **log** — the QA build writes one log line right before it shows an
   on-screen notice (snackbar or toast), containing the notice text. A rule
   counts lines that contain a given text. Use the exact wording from the PRD
   or API error message when there is one.
3. **screen** — at the end of the window, whether a text is shown
   (`visible: true`) or not shown (`visible: false`) on the screen. The
   tool reads the texts of all elements on the final screen and matches the
   text as a whole word, so `2` does not match `12`. Use the exact text the
   app renders (read its string resources), for example `2 items` rather than
   `2`.

Counts are written as `<=N`, `>=N`, `==N`, `<N` or `>N`. Screen rules have an
empty count.

## What to check

QA of a change covers two things, and nothing else:

1. **new**: the behaviour the change adds or changes, as the user or the
   app's requests show it. Usually one or two items.
2. **affected**: existing behaviour that the changed code also runs through
   and that could break because of the change. Find it in the code change
   below: what else calls the changed functions, what screen or flow shares
   the changed state. One or two items, only where the change really
   touches it.

Do not write an item per PRD sentence. Do not check behaviour the change
does not touch, server internals the app cannot observe, or other
platforms than the one being tested. Fewer, sharper items are better: a
small change usually needs two to four items in total. Mark each item's
`scope` as `new` or `affected`, and say in `basis` why it is in scope.

## How to write the checklist

- First list the requirements (R1, R2, ...) with the PRD sentence each comes from.
- Then write checklist items. Each item has four human-readable fields:
  - given: the state before the action (who, what data, what is on screen)
  - do: the user action and how long to watch afterwards, in seconds
  - expect: what should happen, in plain words
  - basis: the PRD sentence it comes from
  and one or more rules that make `expect` machine-checkable.
- Within that scope, check what a bug would most likely break: repeated or
  duplicated requests, wrong values sent, notices shown twice or not at
  all, screens stuck in loading, stale data after returning to a screen.
- Every item needs at least one rule that fails when the user action did
  not happen at all, for example the request the action triggers `>=1`.
  Otherwise an item with only upper limits (`<=2`) passes when nothing
  happened.
- Every expected value in a rule has an origin: `prd` when the number or text
  is in the PRD, `assumption` when you chose it. Say why in `why`.
  A reviewer will look at the assumptions first.
- Do not check anything listed under "Out of scope".
- If the PRD is ambiguous, still write your best item and add a question for
  the reviewer.
- Write all human-readable text in the language the PRD is written in.
- Item ids: S1, S2, ...

## PRD

{{PRD}}

{{CHANGE}}
