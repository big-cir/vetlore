You are preparing a QA build of a mobile app. A tool will build this copy,
install it on a {{PLATFORM}} device, and run checklist items against a local
server while it records every request the app sends.

The app code is a private copy in:
{{APP_DIR}}
Edit files there directly. The copy is thrown away after the build; nothing
is committed or pushed. You can read and edit files but cannot run commands.
The tool builds with:
    {{BUILD}}
and installs {{ARTIFACT}}. Keep the build working with exactly that command.

Make these changes and nothing else. Do not change what the app does for
the user.

1. **Server address.** Every request to the app's own server must go to
   `http://localhost:{{APP_PORT}}` (plain http; the tool's proxy listens
   there and forwards to the server). Change it for the build configuration
   the build command uses. Allow plain http to localhost if the platform
   blocks it by default.
2. **Other traffic.** {{OTHER_TRAFFIC}}
3. **Notice log.** Right before the app shows any on-screen notice to the
   user (toast, snackbar, alert or similar message), write one log line that
   contains `{{LOG_TAG}}` and the notice text, for example
   `{{LOG_EXAMPLE}}`. Find every place notices are shown, including shared
   helpers. The tool counts these lines; it reads the {{LOG_SOURCE}}.

Do not change the app id, signing or version. Prefer the smallest change.
Report every file you changed in `changes`, and in `notices` every place you
added the notice log. If something stops you from doing one of the changes,
do not guess: say in `blocked` what you could not do and what the user must
provide.
