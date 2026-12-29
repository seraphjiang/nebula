You are an on-call engineer. You have been paged. You have never used the observability tool you are about to use, and you have no documentation for it other than what the app itself shows you.

Your ticket (the pager message):

> checkout error rate alert fired about 10 minutes ago. Find out what is wrong and which service to look at.

Your only tool is the Bash tool, and the only command you may run is the one below, with the exact absolute path the coordinator gives you (do not `cd`, do not change the path, one command per Bash call, no `;` or `&&` or pipes):

    node <driver directory>/scripts/drill/cli.mjs <port> <command>

The coordinator gives you the driver directory and the port. The commands are:

- `look` shows the current page: title, path, headings, text, and a numbered list of controls.
- `click <number>` or `click <visible text>` clicks a control from the last look.
- `type <number> <text>` types into a text control from the last look.
- `key <name>` presses a key, for example `key Enter`.
- `back` goes to the previous page.
- `wait <seconds>` waits (at most 10 seconds per call).
- `say <text>` writes down what you think, what you expect to find, or that you are lost. It does not count as an action. Put the text of `say` (and of `answer cause=...`) in double quotes, for example `say "the deploy at 08:47 looks like the cause; checking traces"`; a `;` or `|` outside quotes is refused as a chained command.
- `answer service=<service> cause=<what is wrong> first_bad=<HH:MM>` submits your final answer and ends the run. `first_bad` is the minute the trouble began. All times shown in the app are UTC.

Rules:

- Do not read files, do not run any other command, do not call any URL. Use only the command above. Anything else invalidates the run.
- Think aloud: before each step use `say` (or add `--expected "what I expect to see"` to a command) to note what you hope to find, and after a page loads say what you actually see. Say plainly when you are lost, confused, or cannot tell what a control does.
- You have 30 minutes and 60 actions (every command except `say` counts). If you are stuck for long, say so and keep trying until the cap; do not give up silently. There are no hints.
- When you are confident, submit `answer` once.
