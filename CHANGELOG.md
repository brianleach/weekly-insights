# Changelog

## Unreleased

- `coach --project DIR`: ranked fixes for one project's `CLAUDE.md` from that
  project's own sessions, over windows built in memory, saved apart from the
  global proposals; allow rules and drafts stay global, and nothing is written to
  DIR.
- `coach apply --project DIR <id>` and `coach revert --project DIR <id>`: apply and
  undo a project fix in `DIR/CLAUDE.md`, dry run first, with a backup and a
  project line in `applied.jsonl` that global readers skip; DIR and the target are
  resolved before any write.
- `coach check --project DIR`: judge each fix applied to `DIR/CLAUDE.md` against
  windows of DIR's own sessions; the verdicts are kept with the project, and the
  next `coach --project DIR` marks a regressed or removed fix `reapply_suggested`.
- `coach history --project DIR`: that project's track record, and `coach --project
  DIR` now ranks, demotes and suppresses by it and by nothing else (`--no-learn`
  gives the base order). A verdict no longer speaks for a fix re-applied or
  reverted since, and an empty `--project` is an error in every `coach` command
  instead of running the global one.
- `coach show <id>`: the failed calls behind a proposal, read from your own transcripts:
  the full command, the error and what Claude did next, with `--project DIR` for a
  project's. It writes and sends nothing.
- `coach show` opens every proposal. For R1 it prints your own words with what Claude said and
  ran before them. For R2 and fixes drafted for friction it lists the sessions where the
  friction was counted, with what the extraction noted. For fixes drafted for a kind of
  failure it prints the failed calls. R2 and drafted proposals now save their session IDs, which are
  never sent to the model.
- `coach show --after <id>`: what still happened after a fix was applied, in the windows `coach
  check` judges it on, with its count beside each, and in the days not judged yet, with
  `--project DIR` for a project's. A window whose files are gone says `cannot be shown`, and one
  with some of them gone says so beside its count. `coach check` prints the command for every fix
  that regressed.
- `coach check --project DIR` spells out control characters in the path it prints.
- `coach show` takes `--root`, as `coach` does, leaves out the words of other agents, prints a slash
  command as it was typed, and says `not found in the turns read` for a quote it does not find.
- A terminal escape in the name of a proposals file is spelled out in the error that names it.
- `coach --projects`: every project worked on in the window, most avoidable failures
  per session first, each with its top fix and the exact `coach --project` command
  that shows the rest (`--json` for the data). Sessions are grouped by repository, so
  a subdirectory counts toward its project, and nothing is written. A project whose
  directory no longer exists gets no proposal.
- `week` judges the fixes still applied to every project in a new `project-check` step,
  and the next `coach --project` run suggests a regressed or removed one again.
- `week` writes `projects.html`: every project in the window, worst first, each with its
  first proposal, the verdicts on the fixes applied before, and the command that saves its
  proposals for `coach apply`.
- `coach --projects` and `projects.html` say whether each project's avoidable failures per
  session are `higher`, `lower` or the `same` as the week before, with the last three windows.
  The rate now divides by the sessions whose transcript could be read, in the ranking too, and
  a window with fewer than 3 of them has no rate and is not compared.
- `coach history --projects`: the fixes applied in every project, those that regressed, were
  removed or were reverted first, and each kind of fix summed over the projects.
- `coach history <id>` tells one fix's story week by week: when it was proposed, applied, reworded
  and reverted, and every weekly check with its counts, also for a fix you reverted and after the
  transcripts are gone. `--project DIR` for a project's fix, `--json` for the data.
- `coach history <id> --html` prints one fix's story as a standalone page: the same text under a
  chart of its checks, with a mark where it was applied, reworded and reverted.
- A fix's story where you already look: `week` writes a story page for every fix into its
  bundle, and `coach.html` and the labels on `trend.html` link to it. A reverted fix has one
  too, listed under the table of applied fixes.
- `schedule status` says how the last weekly run went: when it finished, its failed steps, and
  whether a run was missed or stopped early (`--json` for the data). It exits 1 when something
  went wrong.
- `coach check` says `unmeasurable`, with how many sessions it could read, when a week's
  transcripts or facets are gone, instead of calling the fix `stuck`, and such a week no longer
  replaces an earlier verdict. With the facets of at least ten sessions and half of the week it can
  still judge: unread sessions are taken to be no worse than before the fix.
- `coach revert <id>` takes back any one fix, in any order, after other fixes were applied or
  you edited the rest of the file. It takes out that fix only, keeps a copy of the file from
  before, and still refuses when the fix itself was edited.
- `coach reword <id> --text "- ..."` changes the words of a fix in `CLAUDE.md` and goes on
  measuring it, with `--project DIR` for a project's. The new words are judged by the weeks after
  them, apart from the old ones, in `coach check` and `coach history`. For a fix that regressed and
  is still in the file, `coach` now says `reword or revert`, with both commands.
- Edit a fix in your own editor and keep measuring it. `coach check` now says `edited`, not
  `removed`, and `coach accept <id>` takes your words as the fix, with `--project DIR` for a
  project's. It never changes `CLAUDE.md`. The weeks after you accept them judge the new words.
- Find out whether a line you wrote yourself works. `coach track --line "- ..." --for NAME` measures
  a line of your `CLAUDE.md`, or of a project's with `--project DIR`, against the week before you
  added it. `coach check` and `coach history` list it apart as `yours`, and it never counts for or
  against the coach's own fixes. `coach track --list` prints what a line can be tracked for, and
  `coach untrack <id>` stops. Neither changes `CLAUDE.md`.
- `coach apply`, `coach revert` and `coach reword` look at the file again right before they replace
  it. When you edited it meanwhile they leave it alone and say to run the command again.
  `coach accept` and `coach track` look again before they record your words. When a change cannot be
  recorded, the file is put back as it was, or the error names the copy from before. Two `coach`
  commands no longer write at the same time: the second one waits a few seconds, then says so and
  changes nothing. `coach check` beside one of them no longer calls a fix removed or edited that you
  did not touch.
- `aggregate` and `week` no longer save an old week over one that holds more. When sessions,
  metadata, transcripts or facets it was counted from are gone, they say so, keep the saved week and
  exit 1. `--replace` saves anyway and copies the old file first. A week saved by an older version
  is copied before it is saved again, since not every loss can be seen in it.
- `coach check` judges a fix for a correction only when the week before it has all its facets, and
  otherwise prints the command that fills them. A fix for failed calls is judged also when the
  facets came from somewhere else.
- When `coach track` or `coach check` cannot use a week, it says what to do next.
- A saved week keeps each project's numbers. `report` and the weekly page list every project with its
  sessions, failed calls and how many of those were avoidable, beside the week before, also after
  Claude Code deleted the transcripts. A project whose transcripts were already gone says `not
  known`, not 0. So a week is now also kept when one of its transcripts is gone and it had no failed
  calls.
- `coach check --project` no longer reads a week as clean when a saved week shows that sessions of it
  were deleted. It reads the numbers the saved week holds for the project and says `from the saved
  week`. Where no saved week holds them, it says why in one word (`not saved`, `mixed`, `not known`,
  `not kept`) in place of a count. `week` and `coach show --after --project` do the same. A week that
  nobody saved before its files went still leaves no trace.
- `report --project DIR` shows one project over every week you saved, with `--html` as a chart, also
  after the transcripts are gone. A week that is not known says why and is never a 0.
- `projects.html` charts each project over every week you saved, also after the transcripts are
  gone, in place of its last three windows.
- See what goes wrong in one project: `report --project DIR --kinds` names each kind of avoidable
  failed call and of friction, for the latest saved week, the one before and the worst one, also after
  the transcripts are gone.
- See what goes wrong in every project: `projects.html` names each kind of avoidable failed call and of
  friction in a project and charts the top ones over every week you saved, also after the transcripts
  are gone.
- See where a habit happens most: `report --kind NAME` ranks your projects by one kind of avoidable
  failed call or friction, over every week you saved, also after the transcripts are gone.

## v0.2.0

Everything since v0.1.0: one command for the week, a coach that proposes,
applies, reverts and checks changes to your setup, and a coach that learns from
what stuck. Numbers in parentheses are the pull requests that shipped each item.

### Week

- `week`: the whole week in one command and one owner-only bundle directory
  (0700, files 0600): the insights report, `extract`, `validate --fix`, the
  snapshot, `weekly.html`, `trend.html`, failures and the coach page, with a
  `bundle.json` recording each step. A failed step is recorded and the others
  still run (#13).
- `extract`: canonical facets extracted headless through your own `claude -p`,
  one session per call, bounded by `--limit`, `--concurrency`, `--timeout` and
  `--budget`, and validated before anything is written; `--dry-run` lists the
  worklist and writes nothing (#11, #12).
- The trend page is drawn as deterministic inline SVG line charts, with no
  scripts: failures per session, the self-inflicted share, facet-source
  boundary marks and annotations (#16).

### Coach

- `coach`: ranked, evidence-backed fix proposals for your global `CLAUDE.md`
  and the `settings.json` allow list, from five rules (recurring corrections,
  friction rates that are not going down, repeated harness guardrails,
  classifier-denied commands, recurring shell errors). Risky commands never get
  an allow rule. `week` writes `coach.html` into the bundle (#17, #18).
- `coach apply <id>` and `coach revert <id>`: dry run by default with the exact
  unified diff; `--write` takes a backup, writes atomically and appends a dated
  record to `applied.jsonl`. `settings.json` is round-tripped with key order
  and formatting kept. Revert restores the backup only while the file still
  matches what apply wrote (#23, #24).
- `coach check`: a dated, computed verdict for every applied fix against the
  weeks after it (stuck, holding, not_yet, regressed, removed or
  unmeasurable), with named noise-floor constants. A stuck fix is not proposed again;
  `week` runs it as a step and the trend page marks each applied fix (#25).
- `schedule install`, `uninstall` and `status`: a weekly launchd agent on
  macOS or systemd user timer on Linux that runs `week`. Install and uninstall
  are dry runs unless `--write`; install refuses without a stored token unless
  `--force` (#29).

### Learns

- `coach history`: the track record of every applied fix and every kind of
  fix across weeks, read from the coach's own files; it writes nothing (#33).
- Learned ranking: proposals are scored by what stuck before, fixes you
  rejected twice stand down (listed with `--all`), and every score is
  explained on a `learned:` line. `--no-learn` gives the plain ranking (#36).
- `coach --draft`: your own `claude -p` drafts `CLAUDE.md` fixes for friction
  no rule covers, labelled `[model-drafted]`. One validator checks every
  proposal, drafted or rule-made. `--dry-run` prints the exact input and sends
  nothing (#37).
- Drafted fixes are measured by the gap they were drafted for, shown on the
  trend chart and in `coach history`, and earlier drafts that were rejected or
  that stuck are fed, capped and redacted, into the next draft (#39).
- An end-to-end demo test plays the whole loop over a synthetic six-week
  history and a recorded draft reply, with no model and no real data (#40).

### Hardening and tests

- Safer handling of the Claude config directory: atomic owner-only writes,
  session ids validated before they reach a path, the setup token kept out of
  argv, no harvest writes through a symlink, and interrupted runs still clean
  up the stage (#8).
- `staticcheck ./...` runs clean (#41).
- The read-only write test skips under root, and the store and safeio failure
  paths are covered (#9, #10).
- Tests generated and accepted by covergen (#3, #4, #5, #6, #7, #14, #15, #19,
  #20, #21, #22, #26, #27, #28, #30, #31, #32, #34, #35, #38, #42).

### What leaves your machine

Four commands call the model, all by running your installed Claude Code
(`claude -p`) on your own subscription: the default report, `extract`,
`progress` and `coach --draft`. `week` runs the insights report and `extract`
unless skipped, `progress` only with `--progress`, and the coach draft only with
`--coach-draft`; `coach --draft` and `week --coach-draft` are opt-in. The job
that `schedule install --write` sets up is `week --days 7` once a week, so it
sends what the report and `extract` send, never the `progress` memo or a coach
draft. Every other command is local only. The README section "Network and what
leaves your machine" is the full statement, including exactly what each
model-calling command sends.

### Upgrading

- Existing snapshots stay readable (CONTRIBUTING.md, "Snapshot
  compatibility": the format is only added to).
- After an upgrade that moves the binary, run `weekly-insights schedule install`
  again; `schedule status` says whether the installed schedule runs the binary
  you are running now.

## v0.1.0

First release, 2026-09-14.
