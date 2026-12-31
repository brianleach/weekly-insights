---
name: weekly-insights
description: Run the real Claude Code /insights report over a time window (last N days) instead of all history, build the week's bundle, coach proposals for CLAUDE.md and the allow list, and track week-over-week trends. Use when the user says "weekly insights", "insights for the last week", "run insights for the last N days", "how did this week go", "what should I change in my CLAUDE.md", or "did last week's corrections stick".
---

# Weekly insights

Drives the `weekly-insights` binary. The main job is one command:

```bash
weekly-insights --days 7 --open
```

That stages a config directory holding only the window's sessions, runs the user's
own `claude -p /insights` against it, and copies the resulting report to
`~/claude-weekly-insights/insights-7d-<end>.html`. It is the builtin report, same
sections and format, restricted to the window. Do not summarize it back to the user
unless asked: they read it themselves.

## The week and the coach

For the full picture of a week, run:

```bash
weekly-insights week --days 7 --open
```

That writes one bundle directory with the report, facet extraction, the snapshot,
the weekly and trend pages, the failures summary, the coach proposals, the
`coach check` verdicts on fixes applied earlier, and `projects.html`: every project in
the window, worst first, higher or lower than the week before, with its next fix and the
command to run for it. Each applied fix's name in `coach.html`, and its label on the trend
page, links to that fix's story page in the same directory. Print the index path it returns.
Add `--progress` only when the user asks for the progress memo, since it sends
their global CLAUDE.md to the model.

For the coach on its own:

```bash
weekly-insights coach --days 7          # ranked proposals with IDs; reads only
weekly-insights coach show <id>         # what is behind any proposal: the failed calls, your corrections with the turn before, or the sessions with that friction; reads only
weekly-insights coach apply <id>        # dry run: prints the exact diff
weekly-insights coach revert <id>       # dry run: takes back that one fix, the rest of the file stays
weekly-insights coach reword <id> --text "- ..."  # dry run: other words for that fix, still measured (--project DIR for a project's)
weekly-insights coach accept <id>       # dry run: the user edited that fix by hand, go on measuring their words
weekly-insights coach check             # verdicts on fixes already applied, with the next command for each that regressed
weekly-insights coach show --after <id>  # what still happened since a fix was applied (--project DIR for a project's); reads only
weekly-insights coach track --list      # what a line the user wrote can be tracked for; reads only
weekly-insights coach track --line "- ..." --for NAME --since YYYY-MM-DD  # dry run: measure a line the user wrote (--project DIR for a project's)
weekly-insights coach untrack <id>      # dry run: stop measuring it
weekly-insights coach history           # what stuck, per fix and per kind; reads only
weekly-insights coach history --projects  # the same for the fixes in every project; reads only
weekly-insights coach history <id>      # one fix week by week: proposed, applied, every check, reworded, reverted (--project DIR for a project's); reads only
weekly-insights coach history <id> --html > fix.html  # the same story as a page with one chart of the fix's life; reads only
weekly-insights coach --projects        # every project in the window, worst first, higher or lower than last week, with its top fix; writes nothing
weekly-insights coach --project DIR     # proposals for DIR/CLAUDE.md from DIR's sessions; reads only
weekly-insights coach show --project DIR <id>     # what is behind a project proposal
weekly-insights coach apply --project DIR <id>    # dry run of a project fix
weekly-insights coach revert --project DIR <id>   # dry run of its undo
weekly-insights coach check --project DIR         # verdicts on DIR's applied fixes, from DIR's sessions
weekly-insights coach history --project DIR       # what stuck in DIR, per fix and per kind; reads only
```

When a fix regressed, run the `coach show --after` command that `coach check` prints before you
suggest to reword, drop or keep it. `cannot be shown` means the files are gone, not a clean week.
To drop it, `coach revert <id>` takes back that one fix, whatever was applied or written elsewhere in
the file since; without `--write` it prints the exact diff. If it refuses because the fix itself was
edited, show the user the difference it prints and leave the file to them.
When `coach check` says `edited`, the user changed the fix's words. Run the `coach accept` command it
prints, without `--write`, and show them the lines it takes to be the fix. If they agree, `--write`
records those words and leaves CLAUDE.md alone; only the weeks after that judge them.
To reword it, agree on the words with the user first, then `coach reword <id> --text "- ..."`: 1 to 3
lines that each start with `- `. The old words keep their verdict and the new ones are judged by
the weeks after them. An allow rule cannot be reworded.
When the user asks whether a line of their own works, find the problem it is for in `coach track
--list`, ask them which day they added it, and show them the dry run of `coach track`. If nothing on
the list fits, say that it cannot be measured; do not pick the nearest one. `coach check` then lists
it under `yours`. When that says `not found`, the line was edited or taken out: show the user the
`track` command it prints. When facets are missing, `track` and `check` print the command that fills
them, or why that week cannot be used. The command calls the model once per session, so ask the user
before you run it. When there is none, tell them what the message says to do next.
When `aggregate` or `week` refuses because something the saved week was counted from is gone, the
saved week is fine as it is. Never add `--replace` unless the user asks for it.

Show the user the dry-run diff. **Never run `coach apply <id> --write` (or
`coach revert <id> --write`, `coach reword <id> --write`, `coach accept <id> --write`,
`coach track --write`, `coach untrack <id> --write`, or any of them with
`--project DIR`) unless the user has said yes to that
specific ID or line in this conversation.** All but `accept`, `track` and `untrack` edit their
global CLAUDE.md or settings.json, or the project's DIR/CLAUDE.md. A yes to one
ID is not a yes to others.

**Do not pass `--draft` to `coach` (or `--coach-draft` to `week`) unless the user
asked for model-drafted fixes.** It sends the window's uncovered friction counts
and redacted friction descriptions to the model; plain `coach` makes no model call.

To run `week` every week, `weekly-insights schedule install` prints the timer it
would install (dry run). Installing it with `--write` changes the user's launchd or
systemd setup, so ask first; it needs the stored token (`weekly-insights auth
--check`). `weekly-insights schedule status` reports it and how the last run went, and exits 1 when
that run failed a step, was missed or stopped early, or when the schedule runs another binary.
`higher` or `lower` for a project is a comparison of two weeks: do not tell the user a fix
worked because of it, `coach check --project DIR` judges that.

Install if missing:

```bash
go install github.com/brianleach/weekly-insights/cmd/weekly-insights@latest
```

## Running the report

```bash
weekly-insights --days 7 --open              # this week
weekly-insights --days 7 --end 2026-09-04    # a past week
weekly-insights --days 30                    # a month
```

The run takes a few minutes; it is a real `/insights` run, just over fewer sessions.
Print the path it returns.

If it exits with "not logged in", the one-time token setup has not been done.
`claude setup-token` is an interactive login and `weekly-insights auth` takes a
pasted secret, so ask the user to run both themselves in a terminal:

```bash
claude setup-token        # prints a token
weekly-insights auth      # paste it; stored per platform, outside any repo
weekly-insights auth --check
```

Never handle the token value yourself, and never write it into a repo checkout.

## Trends across weeks (optional)

The builtin cannot compare weeks. When the user wants that, build canonical facets
for the window and snapshot it. Facets also get seeded into the next `insights` run,
which makes the builtin's charts use a stable vocabulary.

### 1. Check coverage

```bash
weekly-insights select --days 7
```

### 2. Extract facets

```bash
weekly-insights extract --days 7
```

This runs each session through `claude -p` and lands only facets that pass
`validate --fix`. Add `--dry-run` first to see the worklist, `--all` to go past
the default cap of 20.

Alternatively, extract by hand from this session:

```bash
WORK=$(mktemp -d)
weekly-insights prepare --days 7 --out "$WORK"
```

Fan out subagents over the prepared transcripts, 4 to 6 sessions each, launched in a
single message. Mandate:

> Run `weekly-insights prompt` and follow it exactly. For each transcript file
> listed below, read it and write the resulting JSON object to
> `~/.claude/usage-data/weekly-facets/<session_id>.json`. Use only the
> vocabularies in that prompt, never invent a label. One file in, one file out.
> Do not modify anything else. Report only the count written.

Delegated volume work like this runs on the cheaper coding model, not the
session's model.

### 3. Validate, snapshot, report

```bash
weekly-insights validate --fix
weekly-insights aggregate --days 7
weekly-insights report --trend
weekly-insights report --html --out ~/claude-weekly-insights
```

### 4. Judgment

Only when asked. Ground every claim in the snapshot, lead with the answer, and cover:
did last week's corrections recur; what moved beyond noise (at ~30 sessions a week,
one or two events is not a trend; if `sessions.facet_source` differs between the
two windows say the comparison is measurement, not behavior); one concrete change.
Do not restate what the report already shows.

## Caveats

Hours are wall clock and weak. Satisfaction skews positive. Only `session-meta`
counters are exact; everything from facets is a model's reading of a transcript.
