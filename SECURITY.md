# Security

## What the tool touches

- **Session transcripts** under `~/.claude/projects/`. These contain your prompts,
  file paths, and project names. `insights` copies the window's transcripts into a
  temporary staging directory for the duration of one run and deletes it afterwards.
  `prepare` writes rendered transcripts to a directory you name; treat that
  directory as sensitive and delete it when extraction is done.
  `coach show` prints parts of them to your terminal: whole commands, errors, and what
  you or Claude wrote before or after, with any secret they hold. It also prints the
  friction note and the correction quotes in a session's facets. With `--after` it reads every
  session since the fix was applied, and the file the fix is in. It saves and sends nothing.
- **Your global `~/.claude/CLAUDE.md`.** `progress` reads it and sends it to the
  model as part of the prompt (see Network below).
- **A project's `CLAUDE.md`.** `coach --project DIR` reads `DIR/CLAUDE.md` locally
  to mark fixes already present. `coach --projects` reads the `CLAUDE.md` of every
  project it lists, checks for a `.git` entry in and above each recorded session path,
  writes nothing and sends nothing. `week` does the same for the projects in its window
  and sends none of it to the model; its `projects.html` holds project names and paths and
  what the saved weeks hold for each project, counts under fixed names, and
  is written 0600 like the rest of the bundle. A project's `CLAUDE.md` is written only by
  `coach apply`, `coach revert` and `coach reword` with `--project DIR --write`, which resolve DIR first and
  refuse a target that is or reaches the global `CLAUDE.md` or leaves DIR.
  `coach revert --write`, global or project, takes one fix out of a `CLAUDE.md` or
  `settings.json` that changed since the apply. It keeps a 0600 copy of the file from before
  under the reports directory, and refuses a target that is now a symlink or a fix that
  is not as applied.
  `coach reword --write`, global or project, changes the words of one fix in a `CLAUDE.md` and no
  other byte, with the same copy and the same refusals. It reads the file again just before the
  write and refuses when it changed. The words come from you and are saved in `applied.jsonl`. A
  later `coach --draft` does not send them; `progress` sends the whole global file, as above.
  `coach` and `week` save the words of a fix you edited by hand with their proposals and show them on
  the coach pages, all under the reports directory; no model input holds them but the whole file
  `progress` sends.
  `coach accept`, global or project, reads the `CLAUDE.md` a fix is in and never writes it. With
  `--write` it saves the lines it prints, the words you gave that fix by hand, in `applied.jsonl`.
  `coach track`, global or project, reads the `CLAUDE.md` your line is in and never writes it. With
  `--write` it saves that one line, with what you track it for, in `tracked.jsonl` in the owner-only
  reports directory, and `coach check` saves it again with each verdict in `tracked-checks.jsonl`.
  Neither file is part of any model input. `coach untrack` opens no `CLAUDE.md` and deletes neither.
  `coach check --project DIR` opens no `CLAUDE.md` but the target file recorded at
  apply time, judges from that project's sessions and, when some of them are gone, from the numbers
  the saved weeks hold for it (0600, counts and fixed names), and sends nothing. Each verdict line it
  appends to `checks.jsonl` or `tracked-checks.jsonl` (0600) may then name those weeks and say in one
  word why a week has no count. If that
  target was later replaced by a symlink, the check reads the file it points to, the
  global `CLAUDE.md` included, and still writes nothing to it. Nothing from a project's `CLAUDE.md`
  is sent anywhere: a project run makes no model call (`--draft` with
  `--project` is refused).
- **The saved weeks** under `~/.claude/usage-data/weekly/`. `aggregate` and `week` write one per
  week, mode 0600. It holds your corrections as you typed them, the friction notes, and the directory
  of each project with its numbers: sessions, transcripts read, failed and avoidable calls, and counts
  under fixed names. No command, error text or prompt is in those numbers, and this tool adds them
  to no model input. But `aggregate` without `--quiet` prints the whole saved week, and `report`
  prints the numbers of each project. `report --project DIR` prints those of one project for every
  saved week, and with `--kinds` also the counts under fixed names; it reads the saved weeks only,
  opens nothing in DIR and writes nothing. `report --kind NAME` prints the count under one of those
  names for every project that had it, from the saved weeks only, and writes nothing. When Claude runs one of these for you, as `skill/SKILL.md` has
  it do with `aggregate --days 7`, what it prints is sent to the model as part of your session. It is
  then also in that session's transcript, which `insights` sends (see Network below).
  `report` and `week` print the project paths, and check for a `.git` entry in and above each
  to group them; they open no file there.
- **The reports directory and the log of the scheduled run.** `schedule status` reads the
  `bundle.json` of each 7 day bundle in the directory the installed schedule writes to, and
  the end of `logs/week.log` there when a run seems to have stopped early, of which it prints
  the last 5 lines. It writes nothing and sends nothing.
- **Your account file** (`~/.claude.json`) and, where present, `.credentials.json`.
  `insights` copies these into the staging directory so the child process is logged
  in as you, then deletes the stage. Nothing is written back to the originals.
- **A long-lived token** from `claude setup-token`, if you store one with
  `weekly-insights auth`. It goes to the macOS keychain, or to a file in the platform
  user config directory created with mode 0600. It is read at run time, placed in the
  child's environment, and never logged or written elsewhere. `auth --clear` removes it.

## File permissions

Sensitive outputs are written with mode 0600 inside directories created 0700:
staged transcripts and caches, transcripts rendered by `prepare`, the HTML reports,
the snapshots, and the progress memo.

## Network

Four commands make network calls, all by running your installed Claude Code
(`claude -p`) on your own subscription: `insights` (the default report),
`extract`, `progress` and `coach --draft`. `week` runs them as its steps (`progress`
only with `--progress`, the coach draft only with `--coach-draft`), and the
scheduled run is plain `week`. Nothing else in this tool makes a network request,
and the tool itself uploads nothing anywhere.

`insights` runs the builtin `/insights` against the staged config directory, so the
child sends what a normal `/insights` sends: the session transcripts in the window
(prompts, assistant replies, file paths, project names) and their cached metadata.

`progress` sends, in one prompt:

- the extracted text of the last N weekly reports: at-a-glance summaries, project
  areas, wins, friction categories and their verbatim examples, suggested
  `CLAUDE.md` additions, suggested features, and horizon items
- **your current global `~/.claude/CLAUDE.md`, in full, truncated only at 24000
  characters.** If that file holds anything you do not want sent to the model, do
  not run `progress`.
- the numeric trend table, when snapshots exist

`extract` sends, one session per call, the rendered transcript of each session in
the window that lacks canonical facets (prompts and replies, truncated per turn,
plus the session id, start time and project path), with the embedded extraction
prompt.

`coach --draft` (and `week --coach-draft`) is opt-in and sends, in one call, for
each uncovered gap (at most 3, at most 16 KiB): its key, the friction label or the
failure class and key, the event count, the sessions, the substantive sessions and
the window label; for friction at most 3 friction descriptions, each at most 300
characters with URLs, absolute paths and hashes replaced (a relative path such as
`hooks/guard.sh` is sent as written); for failures the normalized signature, with
URLs, absolute paths, hashes and numbers replaced, at most 100 characters; and the earlier model-drafted fixes for the same gap from
`applied.jsonl`, at most 3 the user rejected (reverted, removed or regressed) and
at most 1 that stuck, each one line this tool itself wrote into `CLAUDE.md`,
truncated to 300 characters and redacted the same way. No other `CLAUDE.md` text
is sent: it never sends the rest of `CLAUDE.md`, `settings.json`, transcripts, correction
quotes, session ids, project names or paths. `coach` without `--draft` makes no
model call. A drafted fix is only proposed: it passes the same validator as every
proposal and is applied only by `coach apply <id> --write`.

## What is never committed

The token lives outside any repository by design, and `.gitignore` excludes `.env`
and token files as a backstop. Test fixtures are synthetic; no real transcripts,
facets, or snapshots belong in this repository.

## Reporting

To report a vulnerability, open a private security advisory on the repository rather
than a public issue.
