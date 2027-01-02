# weekly-insights

The real Claude Code `/insights` report, scoped to a time range.

```
weekly-insights --days 7 --open
```

Claude Code's builtin `/insights` is good, but it is cumulative over all history
and takes no arguments. If you read it every week looking for things to fix, a week
of changed behavior gets averaged against months of the old pattern and nothing
ever visibly moves. This tool runs the builtin over just the sessions inside a
window and hands you the report it writes. Same sections, same format, one week.

## How it works

`/insights` reads everything under the Claude config directory and honors
`CLAUDE_CONFIG_DIR`. So the tool builds a temporary config directory that contains
only the window:

- copies of the transcripts and per-session caches for the sessions in range
  (the builtin skips symlinked transcripts when it lists the directory, so these
  have to be real files)
- symlinks to your real settings, plugins, commands and hooks, so the child behaves
  like your normal install
- a copy of the account file, so the child is logged in as you

then runs `claude -p /insights` against it, copies the report out, and deletes the
stage. Nothing in the builtin is reimplemented; the report is whatever your installed
Claude Code produces. Everything the stage copies is written with mode 0600 inside
directories created 0700, and the whole stage is removed when the run ends,
including when the run is interrupted with Ctrl-C. A stage older than a day, left
behind by a run that was killed outright, is removed on the next run.

Two useful side effects. The child computes session metadata for every transcript
it sees, and the tool harvests that back into your real cache, so sessions the
cumulative builtin never got to (it caps new analysis per run) stop being invisible.
And if you have canonical facets for the window (see below), they are seeded into
the stage, so the builtin's charts use a stable vocabulary and the run skips
extraction entirely.

## Install

You need [Claude Code](https://claude.com/claude-code) installed and logged in; the
tool runs your own `claude` binary and does nothing without it.

**With Go 1.26 or newer:**

```
go install github.com/brianleach/weekly-insights/cmd/weekly-insights@latest
```

or, pinned to a release:

```
go install github.com/brianleach/weekly-insights/cmd/weekly-insights@v0.2.0
```

That puts the binary in `$(go env GOPATH)/bin`, usually `~/go/bin`. If
`weekly-insights version` says "command not found", add that directory to your
`PATH` or symlink the binary somewhere already on it, for example
`ln -s ~/go/bin/weekly-insights ~/.local/bin/`.

Check the install:

```
weekly-insights version                          # v0.2.0 for a go install build
weekly-insights coach -h                         # lists -draft
weekly-insights coach --days 7 --draft --dry-run # the gaps and the exact input; nothing sent
weekly-insights schedule status
```

The [Coach quick start](#coach-quick-start) needs v0.2.0 or later; what changed in
each release is in [CHANGELOG.md](CHANGELOG.md).

**Without Go:** download the binary for your platform from the
[releases page](https://github.com/brianleach/weekly-insights/releases), verify it
against the `SHA256SUMS` file published with it, and put it on your `PATH`. Builds
are provided for macOS and Linux on arm64 and amd64.

**From a checkout:** `make build` produces `./weekly-insights`; `make install` puts
it in `$(go env GOPATH)/bin`; `make dist` cross-compiles into `dist/`. Standard
library only, no cgo.

Then, once:

```
claude setup-token        # interactive; prints a token
weekly-insights auth      # paste it (see Authentication for why and where it goes)
weekly-insights --days 7 --open
```

## Authentication

A staged config directory cannot see the login stored for your real one, so the
child needs a long-lived token minted on your subscription (not API billing).
One-time setup, two commands:

```
claude setup-token        # interactive; prints a token
weekly-insights auth      # paste it; stored in the right place for your platform
```

Where it goes:

| Platform | Storage |
|---|---|
| macOS | keychain item `weekly-insights` |
| Linux | `$XDG_CONFIG_HOME/weekly-insights/token` (default `~/.config/...`), mode 0600 |
| Windows | `%AppData%\weekly-insights\token` |

`weekly-insights auth --check` says whether a token is available and where, without
printing it. `--clear` removes it. Setting `CLAUDE_CODE_OAUTH_TOKEN` in the
environment overrides storage for a single run.

The token is stored outside any repository on purpose. A `.env` in a checkout is one
careless `git add` from being committed, and the binary is run from arbitrary
directories anyway, so it would not be found. The repository's `.gitignore` excludes
`.env` and `token` files regardless, as a backstop.

On Linux you may not need a token at all: Claude Code there keeps credentials in a
file inside the config directory, and the stage carries that file along. This is
untested; if the run reports "not logged in", use the token.

On macOS the token is handed to `security` on standard input rather than as a
command-line argument, so it is not visible to anything that can list processes
while it is being stored.

The stage, which holds a copy of your account file, is removed when the run ends,
including on Ctrl-C.

## Platform support

macOS is tested. Linux is untested, including the credentials-file path described
under Authentication. Windows is not supported: the stage symlinks your shared config
entries, and creating symlinks on Windows needs Developer Mode or elevation.
`make dist` builds darwin and linux only. `schedule` supports launchd on macOS and
systemd user timers on Linux; elsewhere it says scheduling is unsupported.

## Usage

```
weekly-insights --days 7                  # this week's report
weekly-insights --days 7 --open           # and open it
weekly-insights --days 7 --end 2026-09-04 # a past week
weekly-insights --days 30                 # a month
```

Reports land in `~/claude-weekly-insights/insights-<days>d-<end>.html` by default.
The report is the default action; `weekly-insights run` and `weekly-insights insights`
are the same thing spelled out. Flags:

- `--days N` window length (default 7); `--end YYYY-MM-DD` window end (default now)
- `--out DIR` report directory (default `~/claude-weekly-insights`)
- `--open` open the report when done
- `--keep-stage` leave the staged config directory in place for inspection
- `--include-scratch` disable the project exclusions described below
- `--config FILE` exclusion config; `--claude PATH` Claude Code binary (default `claude`)

## Coach quick start

The whole loop, once the token is set up (see Authentication):

```
weekly-insights week --days 7 --open        # the week's bundle, coach proposals included
weekly-insights coach --days 7              # the ranked proposals on their own, with IDs
weekly-insights coach show <id>             # the failed calls, corrections or sessions behind one of them
weekly-insights coach apply <id>            # dry run: the exact diff, nothing written
weekly-insights coach apply <id> --write    # apply it to CLAUDE.md or settings.json
weekly-insights coach check                 # later weeks: did the fix stick?
weekly-insights coach show --after <id>     # what still happened since the fix was applied
weekly-insights coach reword <id> --text "- ..."   # other words for a fix that does not help (dry run)
weekly-insights coach accept <id>           # you edited a fix by hand: go on measuring your words (dry run)
weekly-insights coach track --line "- ..." --for NAME   # does a line you wrote yourself work? (dry run)
weekly-insights coach history               # what stuck, per fix and per kind of fix
weekly-insights coach --draft --dry-run     # the exact input a model draft would send; nothing sent
weekly-insights schedule install            # dry run of a weekly timer that runs week
weekly-insights schedule install --write    # install it
```

`week` and `coach` only read the Claude config directory. Only `coach apply`, `coach revert`
and `coach reword` with `--write` change it, and only for the IDs you name. `coach accept`
and `coach track` only read it. The scheduled run is `week`, so each week's bundle carries new proposals and the `coach check`
verdicts on the fixes already applied; it never applies anything. Details:
[One command for the week](#one-command-for-the-week),
[Coach](#coach-proposed-changes-to-your-setup),
[Scheduling the week](#scheduling-the-week).

## One command for the week

```
weekly-insights week --days 7            # the whole week, one bundle
weekly-insights week --days 7 --progress # and the progress memo
weekly-insights week --days 7 --coach-draft # and model-drafted coach fixes
```

`week` runs every step in order: the insights report, `extract` (with its bounds:
`--limit`, `--all`, `--concurrency`, `--timeout`, `--budget`), `validate --fix` on
the weekly facets, `aggregate` (snapshot saved, failures included), the weekly page
against the previous snapshot, the trend page, the `failures` summary, the
`coach` proposals, `coach check`, whose verdicts head `coach.html` above the new
proposals (see below), `project-check`, which judges the fixes still applied to
every project's `CLAUDE.md`, and `projects`, which ranks the window's projects and
finds what to change in each. The trend page marks each applied fix at its week, labelled
with the proposal title, on the chart of the metric it targets (a model-drafted fix
as `applied (model-drafted): <title>`, on the friction rate chart for a friction gap
and on failures per session for a failure gap).

The bundle also holds one story page for each fix ever applied to the global
`CLAUDE.md` or allow list, `story-<id>.html`: the page `coach history <id> --html`
prints, the story text under the chart of the fix's life, with a link back to
`coach.html`. You reach it from where you already look. In the Applied fixes table of
`coach.html` each fix's name links to its story, and a fix with a story and no row in
the table, a reverted one for example, is listed under the table as `Not checked this
week, each with its story`. On `trend.html` each applied-fix label links to the same
page. The links are relative, so they work from the files on disk with no network. The
pages are made after `coach check`, so each holds that week's check, and from
`applied.jsonl`, `checks.jsonl` and the `proposals-*.json` files only, so they are the
same bytes with the transcripts gone. When there is at least one, `bundle.json` gains a
`stories` step that counts them. A week with no applied fix has no page, no link and
no such step, and neither has a week whose coach step failed. A fix whose ID is not
plain letters, digits, `-` and `_` gets no page, and the step counts it as left out.
Fixes applied to a project's `CLAUDE.md` have no page in the bundle yet: `coach
history <id> --project DIR --html` prints theirs.

`week` writes
them into one directory, `<out>/week-<days>d-<end>/` (`--out` defaults to
`~/claude-weekly-insights`, where the insights report itself also lands), with an
`index.html` linking each file and showing each step's status, and a `bundle.json`
listing the window, each step as `ok`, `skipped` or `failed` with a one-line reason,
the file names and the tool version. The directory is 0700 and every file in it
0600. A rerun for the same window builds the new bundle beside the old one and
renames it into place, so a reader never sees half a week.

For a week that was saved before, `week` first looks whether `aggregate` may save it again (see
step 5 of [Path 2](#path-2-the-numeric-trend)). If not, it stops there: no step runs, no model
is called, the saved week and its bundle stay, and it exits 1. The next week is saved as always.
`--replace` saves the old week anyway and keeps a copy of the saved week. The old report bundle is
replaced, and no copy of that is kept.

`projects.html` is the page of the last two. It has one section per project worked on in
the window, in the order of `coach --projects` (see
[Coach](#coach-proposed-changes-to-your-setup)): its numbers, whether they are higher or
lower than the week before, the project over every week you saved, what goes wrong in it by kind, the
first proposal with its change and evidence, how many more there are, the verdict on each fix applied to it or to
a directory inside it, and its `coach --project` command. Projects with too few sessions to
rank follow, then fixes applied in other directories, then the sessions that belong to no
project. `project-check` runs first, so a fix that just regressed is already suggested
again. The page saves no proposals: run a project's command, which does, then `coach apply
--project`. The command names the window's end as a date, and a date covers that whole
day, so for a `week` run without `--end` it starts its window later on the first day than
the page did. The top of the page counts the projects that are higher, lower, the same and
not compared, and the step's reason in `bundle.json` ends with the same counts.

A project's history on the page is what `report --project DIR` shows for its directory (see
[Path 2](#path-2-the-numeric-trend)): a chart of its sessions, a chart of its avoidable failed
calls per session, and one row for each saved week of 7 days, oldest first. It is read from the
saved weeks, so it stays when the transcripts are gone, and a week that is not known is a gap
with a word for why, never a 0. The newest row is the week this run saved. The numbers above a
history, higher and lower, and the order of the projects come from the saved weeks too, so they
agree with it when transcripts are missing. Only for a week that was not saved, or that holds no
session of the project, are they counted from the sessions on disk. `coach --projects` always counts
from disk, so its word can differ from the page.

Under the history are the kinds of avoidable failed calls and of friction, with the cells of `report
--project DIR --kinds` (see [What goes wrong in one project](#what-goes-wrong-in-one-project)). The
first four kinds of calls and the first two of friction that have a rate in some week each have a
chart over every saved week. A kind that went away is at 0 from then on.

Where there is no history to show,
the section has a table of the last three windows as `coach --projects` counts them: in a
bundle of another length than 7 days, when the saved weeks cannot be listed, and for a project
that no saved week has a session of.

Project fixes and their verdicts are always read from and written to
`~/claude-weekly-insights`, where `coach apply` records them; `--out` moves only the page.
With no project fix applied `project-check` is `skipped`, and with no session in the window
`projects` is; with neither there is no page.

A failed step does not hide the others: a failed insights run still aggregates, and
a failed extract still aggregates the facets already on disk and says so. A project
that cannot be read fails `project-check` or `projects`, but the others are still judged
and ranked, with the error in that project's section. If one of the two steps fails
altogether the page shows the other's half and says why; if both do there is no page. The command
exits nonzero if any step failed, and its last line of output is always the index
path. `--skip-insights --skip-extract` runs offline. `--progress` is off by
default because the memo sends your global `CLAUDE.md` to the model (see below); it
runs only once two or more weekly reports exist. `--coach-draft` is off by default
too, because it sends the window's uncovered friction counts to the model; without
it the bundle's `coach-draft` step reads `skipped`. `--open` opens the index.

## Scheduling the week

```
weekly-insights schedule install                                   # dry run
weekly-insights schedule install --weekday mon --time 07:30 --write
weekly-insights schedule status                                    # --json for the last run's record
weekly-insights schedule uninstall --write
```

`schedule install` sets up a user-level timer that runs
`<this binary> week --days 7 --out <dir>` once a week (`--weekday`, `mon` to `sun`,
default `mon`; `--time HH:MM`, 24 hour local time, default `07:30`; `--out`, default
`~/claude-weekly-insights`). The binary is the absolute path of the one you ran
`schedule install` with, symlinks resolved, and the job gets the `PATH` of the shell
you installed from so it finds `claude`. Output goes to `<out>/logs/week.log`
(directory 0700).

| Platform | Unit files | Loaded with |
|---|---|---|
| macOS | `~/Library/LaunchAgents/io.github.brianleach.weekly-insights.plist` (launchd agent, `StartCalendarInterval`) | `launchctl bootstrap gui/<uid> <plist>` |
| Linux | `~/.config/systemd/user/weekly-insights.service` and `.timer` (`OnCalendar=`, `Persistent=true`) | `systemctl --user daemon-reload`, then `systemctl --user enable --now weekly-insights.timer` |

A machine asleep at the time runs the job when it wakes: launchd does that for a
calendar interval, and `Persistent=true` does it on Linux, including after a
reboot.

Without `--write`, `install` and `uninstall` change nothing and run nothing: they
print the exact file contents, paths and commands. With `--write`, the unit files
are written with mode 0600 and the commands run directly, with no shell, each
result printed. Reinstalling unloads the old schedule first. Install refuses to
overwrite a file at those paths that it did not write, and `uninstall --write`
unloads the schedule and removes only the files carrying its label.
`schedule status` says whether each unit file exists, whether it runs the binary
you are running now (after an upgrade that moved the binary, install again), and
on Linux prints systemd's next-run line; launchd reports no next run for a
calendar interval, so on macOS it says whether the agent is loaded.

It then reports the last 7 day run, from the bundles in the directory the installed
schedule writes to: when it finished, how many steps were ok, skipped and failed, each
failed step with its reason, and the paths of the report and the log. A run you made by
hand in that directory counts too. It exits 1, with the reason on stderr, when

- a step of that run failed, or its finish time is in the future;
- a weekly run was missed: more than 8 days since the last one finished, or since the
  schedule was installed if none has. A schedule installed within the last 8 days has
  missed nothing yet;
- a later run left no report: the log was written to more than an hour after the last run
  finished, or no run has finished. That run stopped early, kept a saved week (see
  [above](#one-command-for-the-week)) or is still going, and the last 5 lines of the log are
  printed;
- the schedule runs a binary other than this one.

Otherwise it exits 0, also when nothing is installed or the first run is still to come. A
bundle it cannot read is named and skipped. `--json` prints only the last run: `installed`,
`out`, `state` (`ok`, `failed`, `stopped_early`, `missed` or `none`), `finished_at`, `steps`,
`index` and `log`, with the same exit codes.

The scheduled run has no interactive login, so it needs the stored token from
`weekly-insights auth` (check with `weekly-insights auth --check`). Install refuses
when no token is found, unless `--force`; a token only in `CLAUDE_CODE_OAUTH_TOKEN`
does not reach the job either, and install says so. The run is plain `week`: it
never applies a coach fix, and since `--progress` and `--coach-draft` are off by
default it never sends your global `CLAUDE.md` or the coach's gaps to the model.

## Trends across weeks

The builtin has no memory between runs, so it cannot tell you whether last week's
correction stuck. Two separate paths cover that, and it is worth being clear about
which is which.

`progress` reads the raw weekly reports plus your global `CLAUDE.md` and writes a
narrative memo. It needs nothing but two or more `insights` reports on disk.

The numeric trend is a second, optional path: `select`, `prepare`, an extraction step
you run, `validate`, `aggregate`, `report`. It re-extracts each session with a pinned
vocabulary and saves a snapshot per week. When snapshots exist, `progress` includes
the resulting trend table in its prompt; when they do not, the memo is prose only.

### Path 1: the progress memo

```
weekly-insights progress                  # memo across the last 4 weekly reports
weekly-insights progress --weeks 6 --open
weekly-insights progress --dry-run        # print the exact prompt and data, no model call
```

Flags for `progress`:

- `--weeks N` how many of the most recent weekly reports to compare (default 4, minimum 2)
- `--reports DIR` where the `insights-<N>d-<date>.html` files live (default `~/claude-weekly-insights`);
  the memo is written there as `progress-<N>d-<end>.html`
- `--open` open the memo when done
- `--dry-run` print the prompt and data instead of calling the model
- `--root DIR` usage-data directory to read snapshots from; `--claude PATH` Claude Code binary

`progress` calls the model; see the network section below for exactly what it sends.

### Path 2: the numeric trend

This path exists because of a defect in how the builtin labels sessions. It ships a
canonical vocabulary internally but never puts it in its extraction prompt, so the
model invents a label per session: on one real corpus "fix a bug" appeared as
`bug_fixing`, `bug_fix`, `bug_fix_implementation`, `ui_bug_fix` and
`test_and_ci_fixes`. You cannot chart that. `prompt` pins the vocabulary, `validate`
enforces it, and `aggregate` normalizes anything already cached in a free-form one.

The first time through:

1. `weekly-insights select --days 7` shows what is in the window and how many
   sessions still need canonical facets (`--worklist` prints them as JSON lines,
   `--limit N` caps that).
2. `weekly-insights prepare --days 7 --out DIR` renders those transcripts to text
   (`--out` is required; `--all` renders every substantive session, `--limit N` caps).
   The files are 0600 in a 0700 directory; treat them as sensitive and delete them
   when you are done.
3. Run the extraction. The simplest way is `weekly-insights extract --days 7`, which
   sends each session that still needs canonical facets to your own `claude -p`, one
   session per call, runs `validate --fix` on every reply in a private scratch
   directory, and moves only clean files into place. It is bounded: `--limit N`
   (default 20; `--all` lifts it), `--concurrency N` (default 2, at most 4),
   `--timeout` per session (default 3m), `--budget` for the whole run (default 30m),
   and it stops after three failed calls in a row. `--dry-run` lists the worklist
   without calling the model, and `--force` replaces facets that already exist.
   Alternatively use the skill in `skill/` from Claude Code, which fans the
   transcripts out to subagents, or run `weekly-insights prompt` yourself and feed
   each transcript to a model by hand. Every result must be written as
   `~/.claude/usage-data/weekly-facets/<session_id>.json`, which is where `aggregate`
   looks.
4. `weekly-insights validate --fix` enforces the vocabulary on those files
   (`--dir DIR` checks another directory). It exits non-zero if anything is left
   unresolved.
5. `weekly-insights aggregate --days 7` saves the snapshot (`--explain` shows how
   free-form labels collapsed, `--no-save` and `--quiet` for dry runs). It counts what is on
   disk now, and Claude Code deletes old transcripts. So the saved week notes for each session, by
   its ID, whether it had metadata, a transcript and facets. That is `sources` in the file and in the
   JSON that `aggregate` prints without `--quiet`. No page, bundle or other command shows it.
   A later run does not save over it when any of that is gone: a session, or the metadata, the
   facets or the transcript of a session it counted. For a week from a version that did not save the
   numbers of each project, a transcript is missed only when failed calls were saved. Then it writes
   nothing, says how many are gone and exits 1. What was missing from the start
   is not missed later, and a week that grew is saved again. `--replace` saves anyway: it first
   copies the old file beside it, as `<week>.json.before-replace`, and prints the path.
   A week saved by an older version has no such notes. It is refused when a loss can be seen, and for
   a missing transcript also when that was missing from the start. One `--replace` clears this, since
   the new file has the notes. Otherwise it is copied in the same way before it is replaced, and
   `aggregate` says so.
   Not a loss, and not refused: a session that is still on disk and does not count any more, since
   the config leaves it out now, its metadata now says it is too short, or a run without `--end`
   later the same day starts its window later. A transcript that is still there but shorter, or
   facets that were made again, are not noticed.
   The saved week also holds numbers for each project, as `by_project`: for each directory its
   sessions ran in, how many there were, how many had a transcript that could be read, and their
   failed and avoidable calls. Beside those it counts the failed calls that have a fixed name, where
   the facets came from and the friction labels, which `report --project DIR --kinds` shows. These are
   numbers and fixed names only, with no command, error or prompt. They stay when the transcripts are deleted.
6. `weekly-insights report` renders it.

Flags for `report`:

- `--current LABEL` snapshot to report on (default newest); `--previous LABEL` snapshot
  to compare against (default the one before)
- `--trend` every snapshot as one table
- `--html` render a standalone page; with `--out DIR`, write one page per snapshot plus
  `trend.html` (one inline SVG line chart per metric, no scripts) into that directory
- `--project DIR` one project over every week you saved (see "One project over every saved week"
  below); with `--html` a page with two charts. Not with `--current`, `--previous`, `--trend` or `--out`
- `--kinds` with `--project DIR`, what goes wrong in that project: each kind of avoidable failed call
  and of friction (see "What goes wrong in one project" below). Not with `--html`
- `--kind NAME` in which projects one of those kinds happens most (see "Where one kind happens most"
  below). Not with any other flag but `--root`
- `--root DIR` usage-data directory

The report ends with a table of every project: its sessions, how many of their transcripts were read,
its failed calls, how many of those were avoidable, and the avoidable ones per session, beside that
rate in the week before. The weekly page has the same table. It is read from the saved week, so it is
the same after the transcripts are gone. Projects are named and ordered as in `coach --projects`, and
sessions in no project are the last row. The rate counts only the sessions whose transcript was read.
A gap is never shown as 0:

| It says | when |
|---|---|
| `not known` | no transcript was there to read |
| `-` | fewer than 3 were, too few for a rate |
| `no sessions` | the project had none the week before |
| `not saved` | the week before was saved by a version without these numbers |
| `not compared` | there is no week before, or it has another number of days |

A week saved by such a version keeps its list of sessions per project, and the report says that the
numbers were not saved. To add them while the transcripts are still there, save it again:
`weekly-insights aggregate --quiet --days 7 --end LABEL`. That is refused when something the week was
counted from is seen to be gone.

#### One project over every saved week

`weekly-insights report --project DIR` prints one row for each week you saved, oldest first: the
sessions under DIR, how many of their transcripts were read, the failed calls, how many were avoidable,
and the avoidable ones per session. `--html` prints a standalone page with a chart of the sessions and
one of that rate, then the same table. It has no script and loads nothing.

It reads the saved weeks and nothing else: no transcript, no session metadata and nothing in DIR. So
it prints the same after Claude Code deleted the transcripts, and after DIR itself is gone. DIR may be
relative. Every recorded path at or under DIR counts, and DIR is taken as given: paths are not grouped
by repository here, and a directory you renamed keeps its old weeks under its old path.

Only weeks of 7 days are shown. Saved windows of another length are left out, and one line says how
many. Weeks are not added up: if you save a week every day, the weeks overlap and share sessions, so
each is a row and no total is given.

A week that is not known is never a 0, in the table or on a chart:

| It says | when |
|---|---|
| `0` sessions and `no sessions` | the week was saved, and the project had no session in it |
| `not saved` | the week was saved by a version without these numbers; the sessions are still counted |
| `not known` | no transcript was there to read when the week was saved |
| `-` | fewer than 3 were, too few for a rate |
| `no week saved` | nobody saved a week here; the row gives the first and last day of the stretch |

A `no week saved` row stands where two saved weeks are 14 days apart or more, and the charts break
there. A stretch is one row however long it is. A file of a saved week that cannot be read is such a
stretch. A few days between two weeks that no week covers get no row.

The command exits 1 when no saved week has a session under DIR.

#### What goes wrong in one project

`weekly-insights report --project DIR --kinds` names each kind of avoidable failed call and each kind of
friction in the project, from the same saved weeks. So it still says which ones they were after Claude
Code deleted the transcripts. There is one table for the calls and one for the friction:

| Kind | What Claude did | Latest | Week before | Highest | Weeks with it |
|---|---|---:|---:|---:|---:|
| edit_before_read | edited a file before reading it | 1.50 (6 in 4) | 0.60 (3 in 5) | 1.50 (2026-01-31) | 3 of 4 |

`1.50 (6 in 4)` is 6 calls in 4 sessions, 1.50 per session. Failed calls are counted in the sessions
whose transcript was read, and friction in those with facets. `Highest` is the saved week with the
highest rate, the newest of equal ones. `Weeks with it` is out of the weeks that could be read for that
table. The kinds with the highest rate in the latest week are first, and a kind seen in no week is not
listed.

The avoidable calls of a week add up to the `Avoidable` of `report --project DIR`. A denied command has
no name in a saved week, so `denied_command` is what the other names leave over. Nothing is added up
over weeks.

A week that is not known says so with the words above, and `0.00 (0 in 4)` means that it was read and
had none. Besides those:

| It says | when |
|---|---|
| `- (2 in 2)` | fewer than 3 sessions, too few for a rate, and such a week is never the highest |
| `no facets` | friction only: no session of the project had facets that week |
| `no week saved` | as the week before: nobody saved the weeks right before the latest one |
| `-` | there is only one saved week, or none with a rate |
| `(not known to this version)` | another version of this tool saved that name |

The last line is the command that proposes fixes, `weekly-insights coach --project DIR`. That one works
from the sessions still on disk.

`projects.html` of the `week` bundle has both tables for every project it shows, with charts of the
first kinds over every saved week.

#### Where one kind happens most

`weekly-insights report --kind NAME` turns that around: one kind, and every project that had it in a
saved week of 7 days. So you know in which project a rule against it belongs, also after Claude Code
deleted the transcripts:

```
weekly-insights report --kind edit_before_read
```

| Project | Latest | Week before | Highest | Weeks with it |
|---|---:|---:|---:|---:|
| /home/you/demo-app | 1.50 (6 in 4) | 0.60 (3 in 5) | 1.50 (2026-01-31) | 3 of 4 |
| /home/you/notes | no sessions | 0.25 (1 in 4) | 0.25 (2026-01-24) | 1 of 2 |

The cells and their words are those of `--kinds` above. The project with the highest rate in the latest
week is first, then the one with the highest rate in any week, and one without a rate in the latest week
comes after all that have one. Sessions in no project are the last row. A line under the table counts the
projects that are not in it: how many had none, and apart from those how many had no week that could be
read. Nothing is added up over projects or weeks. The last line is the command that shows every kind in
the first project.

NAME is a name as `--kinds` prints it, in full:

- avoidable failed calls: `command_not_found`, `denied_command`, `edit_before_read`, `no_such_file`,
  `parse_error`, `permission_denied`, `run_in_background`, `sleep_chain`, `worktree_verify`,
  `zsh_equals`, `zsh_word_splitting`
- friction: `buggy_code`, `claude_got_blocked`, `context_loss`, `excessive_changes`, `external_issue`,
  `ignored_stated_preference`, `incomplete_work`, `misunderstood_request`, `other`, `slow_or_verbose`,
  `tool_failed`, `unclear_explanation`, `unverified_claim`, `unwanted_autonomous_action`,
  `user_rejected_action`, `user_stopped_early`, `user_unclear`, `wrong_approach`,
  `wrong_file_or_location`

Any other name is an error that lists these, except one that another version of this tool saved. A name
that no week has is no error.

Projects are grouped as in the table of `report`, by the `.git` that is on disk now, and over all the
weeks at once. So when a repository is deleted and only directories inside it were ever recorded, each of
those is a row. A directory recorded both as a symlink and as what it points to is two rows.

### Failed tool calls

`failures` classifies every failed tool call in the window. It pairs each errored
`tool_result` back to the `tool_use` that produced it, so the tool name and, for
Bash, the command are known at classification time.

```
weekly-insights failures --days 7
weekly-insights failures --days 28 --end 2026-09-11 --json
```

Flags for `failures`: `--days N`, `--end YYYY-MM-DD`, `--json`, `--config FILE`,
`--root DIR`, `--include-scratch`.

The classes are a fixed, ordered set and the first match wins:
`classifier_denied` (the permission classifier refused it), `hook_blocked` (a local
PreToolUse hook did), `harness_rule` (a harness guardrail such as a sleep chain or
an edit before a read), `api_flake` (5xx, rate limits, overload), `mcp_error` (by
server), `shell_error` (by leading command, with known shell signatures named), and
`other`. The report prints counts and per-session rates per class, the command
shapes behind the classifier denials, the top 15 normalized signatures with one
example command each, and the self-inflicted versus external split. `aggregate`
stores the same totals in the snapshot, so `report --trend` can chart them.

### Coach: proposed changes to your setup

`coach` turns those measurements into ranked, concrete changes to your global
`CLAUDE.md` and the `permissions.allow` list in your global `settings.json`. Every
rule is deterministic, with no model call, so the same week gives the same list,
in the same order, with the same IDs. The one exception is opt-in: `coach --draft`
asks your own Claude Code to draft fixes for what no rule covers (see
[Model-drafted fixes](#model-drafted-fixes)); without `--draft`, `coach` makes no
model call.

```
weekly-insights coach --days 7
weekly-insights coach --days 7 --json --claude-dir /path/to/claude-config
```

Flags for `coach`: the window flags of `failures`, plus `--json`,
`--claude-dir DIR` (default `$CLAUDE_CONFIG_DIR`, else `~/.claude`), `--all` (list
the suppressed proposals with their reasons) and `--no-learn` (rank without the
history of applied fixes, as before learning, for comparison; it works with
`--project` too).

`--projects` ranks every project worked on in the window, the most avoidable failures per
session first, each with its first proposal and the command that shows and saves the rest:

```
$ weekly-insights coach --projects --days 7 --end 2026-01-10
coach  2026-01-03 .. 2026-01-10  (7d)  2 project(s), most avoidable failures per session first

1. /work/demo-app  4 session(s), 6 failed call(s), 3 avoidable, 1 to propose; 0.75 avoidable per session, higher (1.20, 0.40 the weeks before)
   R3 Read before editing (new)
   weekly-insights coach --project '/work/demo-app' --days 7 --end '2026-01-10'

too few sessions read to rank (fewer than 3):

2. /work/notes  1 session(s), 0 failed call(s), 0 avoidable, 0 to propose; - avoidable per session, not compared: 1 session this week (0.00, - from 2 sessions the weeks before)
   nothing new to propose
   weekly-insights coach --project '/work/notes' --days 7 --end '2026-01-10'
```

`higher`, `lower` and `same` compare this window's rate with the one straight before it, as
printed; the rates before it follow, the oldest first. A rate is avoidable failures divided by
the sessions whose transcript could be read, because a session whose transcript is gone would
otherwise count as one without failures. A window with fewer than 3 such sessions has no rate
and shows `-`. When that is this window or the one before it, the project is not compared and
the reason is given, for example `2 sessions last week` or `transcripts missing for 5 of 7
sessions last week`. The ranking uses the same rate. This is a comparison and no verdict: one week's change does not show that a fix worked,
which is what `coach check --project` judges. In `--json` each project has a `trend` with its
three `windows` and `change`, which is null when there is a `change_reason`.

Sessions are grouped by the directory they ran in. The outermost directory at or above it
that holds a `.git` entry is the project, so a subdirectory counts toward its repository.
A directory outside any repository counts toward the shortest recorded directory that
contains it, unless that one holds repositories. The filesystem root, your home and
everything above it, and the Claude config directory are never projects; their sessions
are counted on a last line. A project whose directory no longer exists keeps its numbers
and gets no proposal. `--projects` writes nothing, takes `--json`, `--no-learn` and
`--claude-dir`, and refuses `--project`, `--draft`, `--dry-run` and `--all`.

`--project DIR` scopes the coach to one project. DIR is made absolute and cleaned;
the filesystem root and the Claude config directory itself are refused. Only the
window's sessions whose project path is DIR or under it (by whole path segments,
so `/work/app-other` is not under `/work/app`) are read, along with their failures,
and the header prints how many sessions were in the project and how many in other
projects. The current window and the 2 windows before it are built in memory from
those sessions alone, so R1's previous window and R2's rising rates and
10-session stand-down read the project's own numbers; saved snapshots are never
read or written for a project run. Every `CLAUDE.md` proposal targets
`project_claude_md`, `DIR/CLAUDE.md`, under an ID that also hashes DIR, so the same
fix for two projects carries two IDs and global IDs do not change. R4 allow rules
stay in the global `settings.json`: a project run drops them with one note.
`--draft` with `--project` is refused, since model drafts target the global
`CLAUDE.md` only. A fix already in `DIR/CLAUDE.md` or in the global `CLAUDE.md` is
`already_present`. Project fixes are ranked by the project's own history (see What the
coach has learned below), never by the global one or another project's.
The proposals are saved to
`~/claude-weekly-insights/coach/projects/<key>/proposals-<days>d-<end>.json`, where
key is the first 12 hex characters of the sha256 of DIR (directories 0700, file
0600); a global `coach apply` never picks that file. A project run itself only
reads `DIR/CLAUDE.md` and writes nothing to DIR.

`coach apply --project DIR <id>` and `coach revert --project DIR <id>` then work
like the global ones (see Applying and reverting a proposal below): a dry run
unless `--write`, a backup, a record and a revert that takes back that one fix. They load the
newest proposals file for DIR (or the one `--proposals` names, which must be for
DIR), and write only `DIR/CLAUDE.md` and the reports directory. DIR is resolved
first, and the write is refused before any diff when DIR is missing, not a
directory, or resolves to the Claude config directory; when `DIR/CLAUDE.md` is a
symlink that leaves the resolved DIR; or when it is the global `CLAUDE.md` under
another name (a symlink or a hard link). A project proposal is refused without
`--project`, and a global one with it. `coach reword --project DIR <id>` changes the words of
a project fix with the same checks of DIR, and `coach accept --project DIR <id>` takes over an edit
you made to one.

`coach check --project DIR` then judges the fixes applied to `DIR/CLAUDE.md` against
DIR's own later windows (see Did it stick? below).

```
weekly-insights coach --days 7 --project /work/demo-app
weekly-insights coach apply --project /work/demo-app 9d41e07c2b3a           # dry run
weekly-insights coach apply --project /work/demo-app 9d41e07c2b3a --write   # applies it
weekly-insights coach check --project /work/demo-app                        # did it stick there?
weekly-insights coach history --project /work/demo-app                      # what stuck there, per fix and per kind
```

| Rule | Fires when | Proposes |
|---|---|---|
| R1 | the same correction (case, spacing and punctuation folded) in 2 sessions this window, or in this window and the previous one | a `CLAUDE.md` line quoting it |
| R2 | an unverified-claim, unsanctioned-action or ignored-preference rate is at least 0.1 per session and has not gone down for 2 windows in a row | a fixed instruction for that friction |
| R3 | the same harness guardrail 3 times | its fixed instruction (read before edit, no sleep chains) |
| R4 | the same classifier-denied command 3 times | an allow rule only for a plain command on a fixed read-only list, otherwise a `CLAUDE.md` note |
| R5 | the same self-inflicted shell signature 3 times | its fixed fix |
| M1 | only with `--draft`: a gap (below) no rule proposal covers | a `CLAUDE.md` instruction drafted by your own Claude Code, labelled model-drafted |

The base score is the recurrence count times the rule's weight (R1 3, R2 and R3
2, R4, R5 and M1 1). The history of applied fixes (what `coach history` prints) then
moves it, by the proposal's kind (its rule and target; for M1, the gap it answers,
`M1:<gap key>`, since drafted text changes from week to week) and its own ID:

```
score     = base * factor_pct / 100     (integers, rounding down)
factor_pct = 100 + 50 * stuck - 50 * (regressed + removed + reverted)
             clamped to [25, 200]
```

The counts are the kind's decided outcomes, one per apply; `holding` counts as decided and moves
nothing. A reworded fix still counts once, by the verdict of its current words, or by the last one
before them while they have none, so a rewording alone never moves the rank. The constants are named in
`internal/coach/learn.go`: `MinDecided` 2, `StuckBonusPct` 50, `RejectPenaltyPct`
50, `MinFactorPct` 25, `MaxFactorPct` 200, `DemoteAtPct` 50, `RejectLimit` 2 and
`SuppressKindDecided` 4. Each proposal gets a state:

- `thin_history`: the kind has fewer than 2 decided fixes, so the factor stays 100.
  One outcome is too small a sample to move anything.
- `boosted` above 100, `neutral` at 100, `demoted` at or below 50.
- `suppressed`: the proposal's own ID was rejected 2 or more times (reverted
  episodes plus `removed` outcomes), or its kind has at least 4 decided fixes,
  none stuck, and at least three quarters of them regressed, removed or reverted.

The order is: new and `reapply_suggested` proposals that are not demoted, then
demoted ones, then `already_present`, each group by score, then by ID. A stuck fix
is still not proposed again. Suppressed proposals leave the list for a
`suppressed` list (`coach` prints their count, `--all` prints each with its
reason). Suppression beats `reapply_suggested`: a first removal still suggests a
reapply, with the history's reason attached, and a second rejection stands the
fix down. Suppression only filters the list: `coach apply <id>` still applies a
suppressed ID when you name it. Every number that moves the rank is printed on a
`learned:` line under the proposal (text and HTML) and in its `learning` object
(JSON). Nothing is decayed or stored: the same history gives the same order, and
with no history, or `--no-learn`, the order is the base score's.

A proposal whose text is already in the file, or was reworded there, is kept, marked
`already_present` and ranked last. One whose words you edited by hand is printed as `edited`, with
the command that accepts them (`edited`, `words` and `next` in the JSON). Each proposal's evidence
says how many sessions it rests on. R2 stands down, with the reason printed, when any compared
window has fewer than 10 substantive sessions or the facet source changed between
them. R4 never proposes an allow rule for a command containing `rm`, `mv`, `chmod`,
`chown`, `curl`, `wget`, `ssh`, `sudo`, a redirect, a pipe into a shell, `git push`,
`git reset` or `--force`, and never for `find`, since a prefix rule would also allow
`find -delete`.

Every proposal, rule-made or drafted, passes one validator
(`internal/coach/validate.go`): a known rule and target, an ID that matches its
rule, target and change, and a one-line title of at most 80 characters. A
`CLAUDE.md` change is 1 to 3 lines, each starting `- `, with no heading, no code
fence, no `<!--` or `-->` (which could forge the managed marker) and no control
characters. An allow rule is exactly `Bash(<command>:*)` for a command on the
read-only list above. A drafted change also targets `CLAUDE.md` only, keeps each
line to 300 characters, holds no `http://` or `https://`, and names the gap it
answers. `coach` drops, with a note, any proposal that fails, and `coach apply`
refuses one before computing any diff, dry run included, so a hand-edited
proposals file cannot write what no rule would propose.

`coach` reads `CLAUDE.md` and `settings.json` and never writes to the Claude config
directory. It writes its proposals to
`~/claude-weekly-insights/coach/proposals-<days>d-<end>.json` (0700 directory,
0600 file).

#### Model-drafted fixes

```
weekly-insights coach --draft --dry-run   # the gaps and the exact input; nothing sent
weekly-insights coach --draft             # draft, validate, rank with the rules
weekly-insights prompt coach-draft        # the drafting prompt
```

The rules cover a fixed set of signals. `coach --draft` first finds the gaps, the
signals over a threshold that no rule proposal answers, highest count first, ties
by key, at most 3:

- a friction label counted at least 3 times and at least 0.1 per session with
  facets, other than R2's three and `external_issue`, `user_unclear`, `other` and
  `tool_failed`;
- `hook_blocked` failures by hook (base name), `mcp_error` failures by server and
  `other` failures by signature, each at least 3 times.

No gaps are drafted for a window with fewer than 10 substantive sessions. Then one
`claude -p` call, built like `extract`'s (`--output-format text`, the embedded
prompt as the instructions, the gaps on stdin, at most 16 KiB of it, a 3 minute
limit by default, `--draft-timeout` to change it, `--claude` for the binary), asks
for one `CLAUDE.md` instruction per gap as JSON. The model supplies only a title
and the text; the rule (`M1`), the target (always `CLAUDE.md`), the source, the
risk (`medium: model-drafted, review the wording`), the evidence and the gap are
set locally. A draft for an unknown gap, a second draft for one gap, and a draft
that fails the validator are dropped with the reason as a note. The raw reply is
kept in `~/claude-weekly-insights/coach/drafts-<days>d-<end>.txt` (0600). A failed
or not-logged-in call is a note too: the rule proposals still print and save.

Drafted proposals are labelled everywhere: `[model-drafted]` beside the rule in
text, a model-drafted badge on the coach page, `"source":"model"` in JSON, and a
`model-drafted` tag in the managed `CLAUDE.md` comment once applied. They rank,
apply, back up, record and revert through the same path as every other proposal,
and nothing is applied without `coach apply <id> --write`.

#### What is behind a proposal

```
weekly-insights coach show 3f9c2a7b1d04
weekly-insights coach show --project /work/demo-app 9d41e07c2b3a
```

`coach show <id>` opens any proposal, so you can judge it before you apply it. IDs come from
the newest proposals file unless `--proposals FILE` names one, suppressed ones included. After
`coach --root DIR`, give `coach show` the same `--root DIR`.

For R3, R4, R5 and a fix drafted (M1) for a kind of failure it prints every failed call the
proposal counted, the oldest first: when and in which session, the full command (or the file,
URL or pattern another tool was given), the error, and what came next, which is what Claude
said and the tool it called, or what you wrote if you got there first.

```
[3f9c2a7b1d04] R5 Check paths first  (new)
   target:   claude_md
   evidence: rests on 1 of 12 sessions; 2026-01-10: 3
   change:   - Check that a path exists before reading or running it, and prefer absolute paths.

1. 2026-01-08 10:01 UTC  session aaaaaaaa-1111-4111-8111-111111111111  in /work/demo-app
   Claude ran Bash:
      cat config/dev.yaml
   it failed with:
      cat: config/dev.yaml: No such file or directory
   next, Claude said:
      Let me see what is there.
   next, Claude ran Bash:
      ls config
```

For R1 it prints your whole turn that holds the quote, after what Claude said and the tools it
called since you last wrote:

```
1. 2026-01-08  session aaaaaaaa-1111-4111-8111-111111111111  in /work/demo-app
   before it, Claude said:
      Building.
   before it, Claude ran Bash:
      go build ./...
   you wrote, 2026-01-08 10:01 UTC:
      Please use make, not 'go build'!
```

Quotes are compared with case, spacing and punctuation folded, as R1 compares them, and only
with your own words: not with tool results, injected text, compaction summaries or subagents.
The extraction model wrote the quote down, so it may not match, and a message you typed while
Claude was working is stored apart from the turns and is not read. The quote is then printed as
saved, marked `not found in the turns read`. A quote that is in more than one turn is shown in
each.

For R2 and a fix drafted for a kind of friction it lists the sessions of the window where that
friction was counted, with the date, the full ID, the directory, what the extraction noted and
any corrections of that session, opened as for R1. Friction is counted per session, so these
are sessions, not moments: neither the note nor the corrections are tied to that friction. The
IDs are saved with the proposal, also on the `sessions:` line of `coach`; for a file saved
before that, `coach show` says to run `coach` again.

An error or a message over 2000 characters is cut in the middle, and says so; a command and
the turn that holds a quote never are. The last lines compare what was found with what the
proposal counted and name the sessions whose transcript is gone. It reads the transcripts
and facets of the sessions the proposal names and the metadata cache, writes nothing and sends
nothing, but it prints them as they are, so a secret in a command is printed too.

#### Applying and reverting a proposal

```
weekly-insights coach apply 3f9c2a7b1d04            # dry run: prints the diff, writes nothing
weekly-insights coach apply 3f9c2a7b1d04 --write    # applies it
weekly-insights coach revert 3f9c2a7b1d04           # dry run of the undo
weekly-insights coach revert 3f9c2a7b1d04 --write   # undoes it
weekly-insights coach reword 3f9c2a7b1d04 --text "- Check the path first."           # dry run of new words
weekly-insights coach reword 3f9c2a7b1d04 --text "- Check the path first." --write   # writes them
weekly-insights coach accept 3f9c2a7b1d04           # dry run: the words you edited by hand
weekly-insights coach accept 3f9c2a7b1d04 --write   # goes on measuring the fix with them
weekly-insights coach apply --project /work/demo-app 9d41e07c2b3a --write    # a project fix
weekly-insights coach revert --project /work/demo-app 9d41e07c2b3a --write   # undoes it
```

`coach apply <id>...` without `--write` changes nothing anywhere: it prints, per
proposal, the target path and a unified diff of exactly what would change. IDs come
from the newest proposals file unless `--proposals FILE` names one, suppressed ones
included, and an unknown ID
is an error that lists the valid ones. `--claude-dir DIR` picks the config directory
as `coach` does. Nothing is ever applied automatically.

With `--write`, only the IDs named are applied, and only to two files in that
directory:

- `CLAUDE.md`: each change is added under one heading, `## From weekly-insights
  coach`, preceded by a comment such as `<!-- weekly-insights:<id> 2026-11-30 -->`.
  Your existing text is never edited or reordered. The file is created (0600) if it
  is missing, and an ID already there is a no-op.
- `settings.json`: the rule is added to `permissions.allow`, creating `permissions`
  and `allow` if needed. Key order, unknown keys and indentation are kept, a rule
  already listed is not added twice, and a file that is not valid JSON is refused
  and left untouched.

A target that is a symlink pointing outside the config directory is refused. Before
each write the current file is copied to
`~/claude-weekly-insights/coach/backups/<UTC timestamp>/<id>/` (0700 directories,
0600 files), the new file is written with the original file's mode, and one JSON
line is appended to `~/claude-weekly-insights/coach/applied.jsonl`: the ID, rule,
target, time, the snapshot label the proposal came from, its evidence numbers, the
backup path, and the SHA-256 of the file after the write.

`coach apply`, `coach revert` and `coach reword` read the file again right before they replace it.
When you or another program changed its text or its mode since they first read it, they leave it
alone and say to run the command again. An edit saved in the moment between that look and the
replacing can still be lost when your editor saves a new file over the old one. That moment is short,
and longer for a longer file. When your editor saves into the file itself, the file is put back with
your edit, unless the save was still under way or the file system has no hard links.

When the copy of the file cannot be written, the file is not touched. When the line for
`applied.jsonl` cannot be written, the file is put back as it was and `applied.jsonl` keeps the lines
it had; if the file was changed again by then it is left alone, and the error names the copy from
before.

Only one of these commands writes at a time: apply, revert, reword, accept and untrack with `--write`
hold a lock on `~/claude-weekly-insights/coach/lock` from their first look to the record. `coach
track` counts a week first, then takes the lock, looks your line up again and records it. A second
command waits up to 5 seconds, then says that another coach command is running and changes nothing.
`coach check` waits in the same way, and holds the lock only while it reads the records and the files
the fixes are in. The empty lock file stays; the lock itself is gone when the command ends, also when
it is killed. With a home folder on a drive that has no file locks, such as some network drives,
`--write` is refused for all of these commands.

A command that was killed can leave `.CLAUDE.md.old<number>` or `.CLAUDE.md.tmp<number>-<number>`
beside `CLAUDE.md`, and the same for `settings.json`. The next apply, revert, reword or accept of a
fix in that file with `--write` removes them once that command is gone. An `.old` file that is not the
same as the file now or as a copy in `backups` may hold an edit of yours, so it stays.

`coach revert <id> --write` takes back that one fix, in any order, and appends a
`reverted` line to `applied.jsonl`. While the file still has the recorded hash it
restores that backup (or removes the file, if apply created it). Once anything else in
the file changed, another fix or a line of your own, it takes out this fix only and
says so:

- from `CLAUDE.md`, the fix's comment, the lines under it and the blank line above, and
  the `## From weekly-insights coach` heading when nothing else is under it. The file is
  never removed this way, even when nothing is left in it.
- from `settings.json`, the one entry in `permissions.allow`. An empty `allow` stays.

Either way the file is first copied to the same kind of `backups` directory, as
`CLAUDE.md.before-revert` or `settings.json.before-revert`, and the path is printed. Revert
refuses, shows why and writes nothing when the fix itself is not as applied: a line of it
was reworded, a line was added directly under it, its comment is missing or there twice,
the rule is not listed exactly once, or `settings.json` is not valid JSON. It also refuses
a file that is now a symlink, and a record too old to hold the text of the fix.
A fix whose words you edited can be accepted first (below); take any other out by hand.

`coach reword <id>` puts other words in place of a `CLAUDE.md` fix and goes on measuring it. The
words come from `--text` or `--file PATH` (`-` for standard input): 1 to 3 lines of UTF-8 text that
each start with `- `. Without `--write` it prints the diff and writes nothing. With it, only the lines of
that fix change. The ID stays, and the comment keeps the day of the apply and gains the day of the
rewording: `<!-- weekly-insights:<id> 2026-11-30 reworded 2026-12-18 -->`. The file from before is
kept in `backups` as `CLAUDE.md.before-reword`, and a `reworded` line goes to `applied.jsonl` with
the new text, the first text and the first baseline. `coach revert <id>` then takes the new words
out; it does not bring the old ones back.

It refuses what revert refuses, and also a text that is empty, holds a heading or a coach comment,
says the same as now, or is already elsewhere in the file, and a file that changed while it ran. An
allow rule cannot be reworded: revert it and apply another.

`coach accept <id>` takes the words you gave a `CLAUDE.md` fix in your own editor as the fix. It
prints the words on record and the lines it takes to be the fix now: from the fix's comment to the
next blank line, coach comment or heading (`#` or underlined). A note of your own right under the
fix, with no blank line between, is part of that. With `--write` it appends a `reworded` line with
`by_hand` to `applied.jsonl` and never changes `CLAUDE.md`, so the comment there keeps its old day.
When you made the edit is not known, so only weeks that start after accepting count for the new
words. Then `coach revert` and `coach reword` work on them.

It refuses, and writes nothing, when the file changed while it ran, when the comment is missing,
there twice or changed, when no words are under it or nothing changed, for an allow rule, and for
words that hold a code fence, a `<details>` block, an HTML comment marker, a control character
(Windows line ends too) or a byte that is not UTF-8.

A version from before `coach reword` does not judge or revert a reworded fix. It calls the fix
already reverted, may propose its first words again, and leaves the file alone. A version with
`coach reword` but without `coach accept` judges accepted words correctly, but refuses to revert or
reword them.

A project fix's lines in `applied.jsonl` also carry `project`, the DIR its
proposal names, and their `target` is the resolved path of `DIR/CLAUDE.md`. `coach
check` and `coach history` without `--project`, the global learned ranking and drafts
read only the global lines, so a project fix never changes their output. In the week
bundle only `project-check`, `projects` and their `projects.html` read the project lines;
`coach.html`, the trend page and the `coach-check` step do not. `coach revert`
without `--project` refuses a project fix and names the command that reverts it.

#### Does a line you wrote yourself work?

```
weekly-insights coach track --list                    # the problems a line can be tracked for
weekly-insights coach track --line "- Check that a command exists." --for command_not_found --since 2026-12-06          # dry run
weekly-insights coach track --line "- Check that a command exists." --for command_not_found --since 2026-12-06 --write  # tracks it
weekly-insights coach untrack 5b0e1d7a94c2 --write    # stops
```

`coach track` measures a line of your own `CLAUDE.md`, or with `--project DIR` one of
`DIR/CLAUDE.md`, like a fix of the coach. It never changes the file. `--for` names something the
rules R1 to R5 already count; `--list` prints them, and anything else is refused with that list. For
a denied command it is `'denied:git push'`, for a correction `'correction:YOUR WORDS'`. The gaps
that model drafts are made for are not on the list.

The line must be there as one whole line, once. Case, spaces and punctuation do not matter, and a
line in an HTML comment does not count. A line in the block of a coach fix is refused, since
`coach check` judges that already, and so is a note right under one with no blank line between. With
`--write` the line is looked up again before it is recorded, since counting the baseline takes time.

`--since` is the day you added the line, in UTC. The baseline is the last saved 7 day week that
ended before that day, and the whole weeks from that day on are judged. Without `--since` it is the
last saved week that has ended, and measuring starts now. Failed calls (R3, R4 and R5) are counted
again from the transcripts of that week's sessions. A correction (R1) and a rate (R2) of a global
line are read from the saved week, as `aggregate` left it. For a project all of it is counted from
the project's own sessions.

`coach track` refuses, and writes nothing, when there is no such week, when it has fewer than 10
substantive sessions, or when files of it are missing. One missing transcript is enough. For a rate
at least 10 facets and half of the week must be there. For a correction every session needs its
facets, since it is counted in sessions: half the facets give about half the count. The facets of
the built-in `/insights` hold no corrections, so they do not count here. The refusal says how many
are missing and, when they can all be filled, prints the command for it: `extract --all` for that
week, which calls the model, and for a global line `aggregate` after it, which saves the week again.

Saving a week again counts it from what is on disk now. So there is no command, and the refusal says
why that week cannot be used, when:

- sessions saved for it are gone, transcript and metadata, or no longer count, for example since the
  config leaves them out;
- the transcript of a session without facets is gone or empty;
- the transcript of any session counted in it is gone since it was saved. A week from a version that
  did not save the numbers of each project is held back by this only when failed calls were saved for
  it. If it is older still and has no `sources`, a transcript missing from the start is enough too;
- the metadata from `/insights` of a session is gone, since a transcript alone does not give tool
  calls, tokens or changed lines. For a week of an older version any session without metadata is
  enough, when such counts were saved;
- the facets of a session are gone;
- it was saved during a day, as `week` and `aggregate` do without `--end`, and saving it again as
  whole days would drop sessions of its first day, or its last day is not over. When only that last
  day is in the way, try again tomorrow.

Only the second of these can apply to a line of a project, since the saved week is not used for its
count. But when the saved week shows that sessions are gone, `coach track --project` refuses that
week for any problem, since some of them may be of the project.

Some changes are not noticed, and then the command can lower what is saved: a transcript that is
still there but shorter, and facets that were replaced since, for example by `extract --force`.
Lost facets are made again and can differ. Facets of `/insights` are replaced as well. Copy the week's file in
`~/.claude/usage-data/weekly/` first if you want to keep it.

With more than 20 sessions a week, run `weekly-insights week --all` every week, before and after you
add a line for a correction. Without `--all` a run only extracts 20 sessions, and the timer of
`schedule install` does not use it. `--all` makes one model call for each session without facets yet.
If a saved week cannot be used, the refusal says so and you save one under another date with
`weekly-insights week --all --end DAY`. `DAY` is a later full day before `--since` that no week is
saved for yet. For a later week, one that `coach check` judges, `DAY` is a full day after it.

A later week with facets missing gives a correction a verdict only when it would be the same
whatever those sessions hold. Otherwise it is `unmeasurable`, and `coach check` prints the same
command for that week, or why there is none. It prints neither when facets would not help, for
example when that week or the baseline week has fewer than 10 sessions, or when the baseline week is
not saved any more. In a later week of a project, a session whose transcript and metadata are gone
counts as not read when a saved week shows it, as for a project fix below. A saved week keeps no
corrections, so that week says `not kept` and gives no count.

`coach check` and `coach history` list these lines apart, as `yours` (`yours` in the JSON too),
with the verdicts below. They count nowhere else: the ranking, the drafts, `coach history
--projects` and the pages of `week` do not read them, and `week` does not judge them, so run
`coach check` for that. Until then `coach history` says `unchecked` and prints that command, and
after that it shows the day of the last check. A line has no comment to find it by, so when you edit
it, it is `not found` (`not_found` in the JSON), like one you took out. `coach check` then prints the
commands to track it as it is now and to stop looking for the old words.

`coach untrack <id>` stops the measuring and leaves the file alone. `coach revert`, `coach reword`
and `coach accept` refuse such a line: it is your own text. `coach show --after` is for fixes only.
The lines are in `~/claude-weekly-insights/coach/tracked.jsonl` and their verdicts in
`tracked-checks.jsonl` beside it (both 0600). A version from before `coach track` never opens them.

#### Did it stick?

```
weekly-insights coach check
weekly-insights coach check --json --claude-dir /path/to/claude-config
weekly-insights coach check --project /work/demo-app
```

`coach check` judges every applied fix that was not reverted against the snapshots
saved after it, using the same measurement the rule that proposed it used: R1 the
sessions repeating the correction, R2 the rate, R3 and R5 the signature count, R4 the
classifier-denied count for that command (an applied allow rule should drive it to
zero), M1 the gap the draft was made for (see the table below). It compares the baseline recorded at apply time with the latest complete
window, one that started after the fix was applied, and prints one verdict per fix:

| Outcome | Meaning |
|---|---|
| `stuck` | still in the file, and the metric improved beyond the noise floor |
| `holding` | still in the file, and the metric moved within the noise floor |
| `regressed` | still in the file, and the metric got worse beyond the noise floor |
| `removed` | the managed comment or its block is gone from `CLAUDE.md`, or the allow entry from `settings.json` |
| `edited` | the managed comment is there once, but the words under it are not the ones on record; not judged until `coach accept <id>`, and never counted against the fix |
| `not_yet` | no complete window since it was applied |
| `unmeasurable` | it cannot be judged, for one of the reasons below; the reason is printed |

A fix is `unmeasurable` when:

- transcripts or facets of the latest window are missing, and what is left does not settle it;
- it is for a correction (R1), and facets of the week it was proposed from are missing;
- it is measured as a rate (R2 and drafted fixes for friction), and the facet source changed between
  the compared windows. Failed calls (R3, R4, R5 and drafted fixes for a failure) are counted from
  transcripts, so that does not matter for them;
- one of the windows has fewer than 10 substantive sessions;
- a model-drafted fix carries no metric.

A model-drafted fix (M1) has no fixed text to match, so it is measured by the gap
recorded with it when it was applied:

| M1 gap | Measured as |
|---|---|
| friction (`friction:<label>`) | that label's events per session with facets in the window, rounded to 2 places, the denominator the snapshot uses for its friction rates; compared as a rate, like R2 |
| failure (`failure:<class>:<key>`) | the window's failures of that class and key (`hook_blocked` by hook base name, `mcp_error` by server, `other` by signature), like R3 to R5 |

The noise floor (`NoiseEvents` and `NoiseFraction` in `internal/coach/check.go`): a
change of 2 events or fewer, or of less than 25 percent of the baseline, is noise,
because a shift of one or two events is not a trend. For R2 the rate shift is counted
in events at the latest window's session count.

A reworded fix is judged by its new words alone: against the baseline from before any fix, on the
windows that start after the rewording, counting what it was first applied for. The `APPLIED`
column says `reworded <date>`, and a line under the table, here and in `coach history`, keeps the
verdict the earlier words ended with. The proposals show the words in the file and `reworded <date>`
(`words` and `reworded_at` in the JSON; `change` stays the text the rule proposes). In `checks.jsonl` the ID of a verdict on new words ends in
`:reworded`, so that an older version does not take it for the first ones.

An edit that only changes case, spaces or punctuation is judged on as the same words. After any other,
`coach check` says `edited` and prints the `coach accept` command. Accepted words are judged like
a rewording, from the moment you accept them.

When files of a week are missing, the reason and the `incomplete` field of `--json` say how many
sessions were read of how many there were. The reason gives that for the latest week only, and not
for a fix that is `unmeasurable` for another cause: a week with fewer than 10 sessions, a changed
facet source, or no baseline to compare with. `incomplete` still lists every week with missing files.

A fix that would have regressed whatever the missing sessions held is `regressed`. Beyond that, one
missing transcript is enough for `unmeasurable`. Facets are often incomplete, since `week` extracts
20 sessions a run by default, so with at least 10 sessions and half of the week read the verdict
stands if the missing ones would not change it: unread sessions are taken to be no worse than before
the fix. For a project fix, a session whose metadata is gone too counts as missing when a saved week
shows it, and is never taken for a session without facets (see the project check below).

A correction, a fix of the coach or a line of your own, needs more. It is counted in sessions, so
half the facets give about half the count. The week before must have all its facets, and a later week
with some missing gives a verdict only when it would be the same whatever those sessions hold.
Otherwise `coach check` prints the command that fills the week, or why there is none. When the week
before was filled after the fix was applied, it is counted again.

Each run appends one dated line per fix to
`~/claude-weekly-insights/coach/checks.jsonl` (0600) and never rewrites earlier
lines, so the history of verdicts is kept. `coach check` only reads the Claude config
directory and never reapplies or reverts anything. The next `coach` run reads the
latest verdicts, passing over an `unmeasurable` or `edited` one when the same words were `stuck`,
`holding` or `regressed` before: a stuck fix is not proposed again, and a regressed or
removed fix that a rule still proposes comes back with status `reapply_suggested` and
the verdict as its evidence. When such a fix is still in the file, where applying it again does
nothing, the printed status is `reword or revert`, with both commands (`next` in the JSON); an
allow rule can only be reverted.

`coach check --project DIR` judges only the fixes applied with `coach apply --project
DIR`, by the same rules. Its windows are built in memory from DIR's sessions: the baseline window ends on the
date of the proposals file the fix came from, and the later ones end whole window lengths after it, counted
only when they start after the apply and are complete. Whether the fix is still in
place is read from the target file recorded when it was applied; the global
`CLAUDE.md` is not read. Verdicts go to
`~/claude-weekly-insights/coach/projects/<key>/checks.jsonl` (0600), never to the
global `checks.jsonl`, and the next `coach --project DIR` marks a regressed or removed
fix `reapply_suggested` and leaves out a stuck one. A plain `coach check` judges no
project fix. In a project run a verdict counts only while the fix it judged is still
applied: once you apply the fix again or revert it, the older verdict no longer marks
or hides it, though the history still counts it. `week` makes this check for every
project with a fix still applied; a project whose directory does not exist, on an
unmounted disk for example, is not judged there and gets no verdict line.

A week of a project is counted from disk while all of it is there, and then no saved number is read.
Where a saved week shows that sessions of a judged week were deleted, the deleted files do not make a
clean week. When sessions are seen to be gone, or transcripts that a fix for failed calls is counted
from, the check reads the numbers the saved week holds for the project, added up over DIR and the
directories under it. Where no saved week holds them, the `AFTER` column has a word in the place of a
number, and never the count of the files that are left:

| A judged week of the project | `AFTER` | Outcome |
|---|---|---|
| all on disk | the count | as above |
| sessions or transcripts gone, numbers saved (R2, R3, R5) | the saved count | as judged; the reason ends `, from the saved week` |
| no week saved under that date and length holds the numbers (the list below) | `not saved` | `unmeasurable`, or `regressed` when what is left settles it |
| the saved week began before the fix or line | `mixed` | the same |
| transcripts were unread when the week was saved, some or all | `not known` | the same |
| a denied command (R4) with sessions gone | `not kept` | the same |
| a correction (R1) with sessions gone | `not kept` | `unmeasurable`, or the verdict that stands whatever they held |

Where a verdict stands on a part, the reason has the numbers (`6 to 12, 6 of 10 transcripts read`) and
`AFTER` keeps the word. In `--json` each entry of `incomplete` has that word as `gap`, and the verdict
lists the weeks read from the saved week as `saved`. Both are left out when empty. A count in `after`
is of what was read: the saved count for a week in `saved`, for `not known` the count from the
transcripts that were read when the week was saved, and for any other word the count of the files
left.

The saved weeks are what shows that sessions are gone: a week of any length that covers days of the
judged week and saved more sessions for the project than are left of them. A session that is gone
has no day any more. It is read in the week saved for a judged week that names it, the earliest
where two do, and a saved week that ended before a judged week began places it before that week.
Where no such week names it, only a saved 30 days or a week saved a day off, it counts as gone from
each judged week that the naming week covers days of. Two weeks that name the same session count it
once, and the number of sessions gone that a reason gives is the least that the saved weeks allow.

Only the week saved under the same date and length gives numbers, and only when it holds them. It is
`not saved` when:

- no such week is saved, or it is from before a saved week kept each project's numbers or named its
  sessions (`sources`);
- it did not count a session that another saved week shows gone, and no week saved for another
  judged week names that session. So a week first saved after sessions were deleted is not read
  where a saved 30 days, or a week saved a day off, still names them. This can leave two judged
  weeks `not saved` for one loss: a saved 30 days that saw sessions go does not say which of its
  weeks they were in. Nor does it say which project a session was of, so one of another project
  counts here when that week shows sessions of this project gone too;
- the files left hold more than it counted for them. For failed calls: the transcript of a session
  it counted was written to after the week was saved, or the calls on disk are more than its numbers
  give. For a rate: a session it counted has facets by now that it had none of then, or facets from
  another source.

A week saved by the timer ends at the hour it ran, some hours before the whole days the check
counts. It stands in all the same, for the sessions it counted, and what it counted from the hours
before the first whole day is in its numbers. A session of the judged week that it did not count, as
one that began after that hour, is counted from disk and added. Once such a session is gone, it is
in the numbers of the week the timer saved next, and is read there and not here. A session that the
config leaves out by now is still there, and not gone. A session that is gone is never excused as
one without facets: its entry in `incomplete` says `sessions`.

For the week a fix was proposed from, the count is on the record, so only its sessions and its facet
source are read from the saved week. When they are needed and not saved, the reason names the loss:
`window 2026-01-10: 2 of its 12 sessions are gone, and no saved week holds the project's numbers for it`.

Some things stay unseen. A week nobody saved before its files went has no witness, so what is gone
from it still leaves no trace, and the week can read `stuck`. That holds for a week first saved after
the loss too, when no week saved before the loss covers its days. Facets written again from the same
source after the save are not seen for a rate. A week saved by an older version without `sources`
does not name its sessions, so one of them that is too short to count by now reads as gone. Nothing
follows a renamed directory: numbers saved under the old path are read only for a fix recorded under
it.

When a fix regressed, `coach check` prints the command that shows what still happened, with the
flags the check was given:

```
weekly-insights coach show --after 3f9c2a7b1d04
weekly-insights coach show --after 9d41e07c2b3a --project /work/demo-app
```

It works for any fix that is still applied, whatever its verdict, and prints the same moments as
`coach show`, in groups:

- One group per window `coach check` judges the fix on, the oldest first, with what was found next
  to what `coach check` counts. If the two differ, or an earlier verdict counted something else
  before files were deleted, it says so. For a week of a project that the check reads from the saved
  week, that count is the saved one. Where the check has a word in place of a count, this prints
  `coach check has no count` and the word.
- The days since the last of those windows, marked `not judged yet`, so there is something to read
  a few days after the apply.
- Days in no such window, marked `not judged`: from the apply to the next window's start, or a week
  without a snapshot. They are left out when they have no sessions.

A session belongs to the days it began in, as in `coach check`. One that began before the apply and
ran on is in none of those: what it did after the apply comes first, in a group of its own. Friction
has no time within a session, so for R2 and friction drafts there is no such group.

Each group says how many of its transcripts could be read or, for R2 and friction drafts, how many
sessions have facets; R1 needs both. When some are gone the line with the count says so too,
as in `0 moments (5 of 10 sessions read)`. A group with nothing to read says `cannot be shown`,
never that nothing happened. The head has the fix as applied, whether it is still in its file and the
latest verdict since the apply. For a reworded fix all of it is since the rewording. `coach show --after` gives no verdict and writes nothing. It takes
`--config`, `--root` and `--claude-dir` as `coach check` does; `--proposals` is an error.

Snapshots record per-session rates (so a busy week is not penalised), the three
friction types that generic extractors miss (`unverified_claim`,
`unwanted_autonomous_action`, `ignored_stated_preference`), every correction the
user typed, verbatim, and the numbers of each project.

#### What the coach has learned

```
weekly-insights coach history
weekly-insights coach history --json
weekly-insights coach history --project /work/demo-app
weekly-insights coach history --projects
```

`coach history` reads the three files the coach keeps under
`~/claude-weekly-insights/coach/` (`applied.jsonl`, `checks.jsonl` and the
`proposals-*.json` files) and prints the track record of every fix you applied: one
row per kind of fix (the rule and the file it writes, so `R1:claude_md` holds every
recurring correction and `R4:settings_allow` every allow rule), then one row per fix.

Each apply is one episode, closed by the next revert or apply of the same fix. An
episode counts once, with one outcome:

- `reverted` when you reverted it. A reverted fix never gets a `coach check` verdict,
  because check only judges fixes still applied, so reverts are read from
  `applied.jsonl`.
- Otherwise the latest verdict `coach check` gave it while it was applied, passing
  over an `unmeasurable` one when it was `stuck`, `holding` or `regressed` before. Check
  writes a line for every applied fix every week, so a fix that held for five weeks
  has five `holding` lines; they count as one episode, not five.
- `unchecked` when no check ran while it was applied.

`DECIDED` counts the outcomes that say something about a fix (stuck, holding,
regressed, removed, reverted); `OTHER` counts `not_yet`, `unmeasurable` and
`unchecked`. `WEEKS IGNORED` is the number of weeks a fix was proposed while it was
not applied. It is shown, never scored: a proposal must not fade because you were
busy. `coach history` writes nothing anywhere.

`coach history --project DIR` prints the same tables for the fixes applied to
`DIR/CLAUDE.md`. It reads DIR's lines of `applied.jsonl` and DIR's own
`checks.jsonl` and `proposals-*.json` under `coach/projects/<key>/`, and its kinds
end in `project_claude_md`, for example `R3:project_claude_md`. This is the history
that ranks, demotes and suppresses in `coach --project DIR`. Each project learns
only from its own fixes: global fixes and other projects' never count there, and a
project's never count in the global ranking.

`coach history --projects` lists every project a fix was ever applied to, each fix with its
latest outcome and how often it was applied; projects where the latest apply of a fix
regressed, was removed or was reverted come first. Below them each kind of fix is summed over
the projects that tried it, with a line saying how many held or stuck once a kind has at least
3 decided fixes in at least 2 projects. It is for reading only and changes no ranking. A
project whose directory is gone is marked, and one whose files cannot be read is listed with
its error and the command exits 1. `--json` prints the same as data.

Model-drafted fixes learn at their gap, `M1:<gap key>`, because their text changes
from week to week. Below the kinds, one more line sums every model-drafted fix
across gaps, for example `model drafts overall: 1 stuck, 3 rejected of 4 decided`
(rejected counts regressed, removed and reverted); the same line appears in the
`learned:` line of every drafted proposal, and `--json` carries it as `drafted`.

That history also shapes the next `coach --draft`. A gap whose kind has at least 4
decided drafts, none stuck and three quarters or more rejected is not drafted again,
with a note naming it. Other gaps carry their earlier drafts (below). When model
drafts as a whole have at least 4 decided and none stuck, `coach --draft` prints
`model-drafted fixes have not stuck yet (0 of N); drafting anyway because --draft
was given` first and still makes the call.

#### One fix, week by week

```
weekly-insights coach history <id>
weekly-insights coach history <id> --json
weekly-insights coach history <id> --project /work/demo-app
weekly-insights coach history <id> --html > fix.html
```

`coach history <id>` prints everything that happened to one fix, oldest first: a
head line with its ID, rule, title, kind and where it stands now, then one line
for each event.

```
5c0000000001  R3  Read before editing  R3:claude_md  applied, stuck
proposed 2099-01-04
applied 2099-01-12 (from 2099-01-11)
checked 2099-01-19  holding  5 to 3  5 to 3, within the noise floor
checked 2099-01-26  holding  5 to 4  5 to 4, within the noise floor
checked 2099-02-02  holding  5 to 3  5 to 3, within the noise floor
reworded 2099-02-03
checked 2099-02-09  not_yet  5 to -  no complete 7d window since it was reworded
reverted 2099-02-10
proposed 2099-02-15
applied 2099-02-23 (from 2099-02-22)
checked 2099-03-02  stuck  5 to 0  5 to 0
```

- `proposed <week>`: a week whose proposals listed the fix while it was not applied,
  the weeks `WEEKS IGNORED` counts. The week an apply came from is on its `applied`
  line instead.
- `applied <date> (from <week>)`, `reworded <date>` (`by hand` when you edited the
  words yourself and accepted them) and `reverted <date>`, from `applied.jsonl`.
- `checked <date>`, one line for every line `coach check` saved while the fix was
  applied, so three weeks of `holding` are three lines here and still one episode
  in the tables above. After the outcome come the count before the fix, the count of
  the latest window that check judged, and its reason. Where that window had no count
  the line has the word `coach check` printed (`not saved`, `mixed`, `not known`,
  `not kept`, or `-` when nothing of it was read), never a 0, and a count read from a
  saved week says `from the saved week`. A line written by an older version prints
  what it holds: one without counts has only its outcome and reason.

It reads `applied.jsonl`, `checks.jsonl` and the `proposals-*.json` files under
`~/claude-weekly-insights/coach/`, or with `--project DIR` that project's lines and
files, and nothing else: no transcript, no saved week, no `CLAUDE.md`. So it prints
the same for a fix you reverted and after the transcripts are gone. It writes
nothing. `--json` prints that fix's entry of `coach history --json` with an `events`
list added, each with `at` and `kind`, and for a check the saved `verdict`.

`--html` prints the same story as one standalone page: the text above as it is, under
one chart of the fix's life. The chart has a slot for each line of the story, oldest
first, a line through the numbers of the checks (the count or rate of the latest window
each check judged), and a dashed mark where the fix was applied, reworded or reverted,
an apply with the week it came from. A check whose window has a word in place of its
number is a gap in the line, never a 0. The page is printed and nothing is written, so
redirect it to a file and open the file: it holds no script and loads nothing, and the
same story always gives the same bytes. It reads the same files as the text and nothing
else. `--html` needs an ID, and it cannot be used with `--json` or `--projects`.

You do not have to run it to see a story. `week` writes that page into its bundle for
every global fix, as `story-<id>.html`, with a link back to `coach.html`: see "One
command for the week".

An ID that no record has is an error that lists the IDs starting with what you
typed, and says to add `--project DIR` when a project's fix has it, or to leave
`--project` out when a global one does. More than one ID, or an ID with
`--projects`, is an error too. Without an ID, `coach history` prints what it
printed before.

#### The coach that learns, end to end

The pieces above make one loop, and it reads best in the order a user meets it:

1. `coach history` shows what every kind of fix did before: here, two earlier
   harness fixes (one stuck, one holding for three weeks, counted once), three
   denied-command notes that were reverted, regressed or removed, a correction you
   reverted twice, and one earlier model draft you reverted.
2. `coach --draft --all` ranks this week's proposals by that record and prints why
   beside each one: the new harness fix is boosted, kinds with one decided fix stay
   as they are (`thin_history`), the denied-command note is demoted below every
   proposal that is not, a fix you already have is last, and the correction you
   reverted twice is listed under `suppressed:`. The one gap no rule covers gets a
   draft from your own Claude Code, labelled `[model-drafted]`; a draft that tries to
   carry an HTML comment, and a draft for a gap that was never asked about, are
   dropped with a note each.
3. `coach --draft --dry-run` prints the exact bytes the draft sends: the gap fields,
   the redacted friction descriptions, and your earlier rejected draft under its
   "do not repeat" label, and nothing else (see
   [Network and what leaves your machine](#network-and-what-leaves-your-machine)).
4. `coach apply <id>` prints the diff and writes nothing; `--write` adds the block
   with a `model-drafted` tag in its comment, keeps a 0600 backup, and records the
   apply with the gap it answers.
5. A week later, when that friction fell beyond the noise floor, `coach check` says
   the drafted fix `stuck`, `coach history` counts one stuck under
   `M1:friction:wrong_approach`, and the next draft for that gap carries it under
   "this worked before".
6. `week --coach-draft` does the same inside the bundle: `coach.html` shows the
   model-drafted badge and each `learned:` line, and `bundle.json` records the
   `coach-draft` step. Without the flag the step reads `skipped` and no model runs.
7. `coach apply <id>` still works for a suppressed ID: suppression filters the list,
   it never blocks a fix you name.

To see the whole loop without a model or your own data, run the demo test, which
plays these seven steps over a synthetic six-week history and a recorded reply,
with a fake `claude` standing in for the model and the bytes it receives pinned by
a golden file:

```
go test ./cmd/weekly-insights -run TestLearnsDemo -v
```

## What it reads and writes

| Path | Owner | Used for |
|---|---|---|
| `~/.claude/projects/*/*.jsonl` | Claude Code | transcripts, copied into the stage |
| `~/.claude/usage-data/session-meta/` | Claude Code | per-session counters; harvested back, never overwritten |
| `~/.claude/usage-data/facets/` | Claude Code | cached judgments; harvested back, never overwritten |
| `~/.claude.json` | Claude Code | account file, copied into the stage |
| `~/.claude/CLAUDE.md` | you; written only by `coach apply`, `coach revert` and `coach reword` with `--write` | your global instructions; read by `progress` and **sent to the model**, and read locally by `coach` |
| `~/.claude/settings.json` | you; written only by `coach apply` and `coach revert` with `--write` | read by `coach` for `permissions.allow` |
| `~/.claude/usage-data/weekly-facets/` | this tool | canonical-vocabulary facets |
| `~/.claude/usage-data/weekly/` | this tool | snapshots, and the copies `--replace` makes of them |
| `~/claude-weekly-insights/` | this tool | weekly reports, the `progress` memo, `week` bundles and `coach/` proposals |
| `~/claude-weekly-insights/logs/` | this tool | the scheduled run's `week.log` |
| `~/Library/LaunchAgents/io.github.brianleach.weekly-insights.plist`, `~/.config/systemd/user/weekly-insights.{service,timer}` | this tool; written only by `schedule install --write` | the weekly schedule |
| `~/claude-weekly-insights/coach/` | this tool | proposals (project ones under `projects/<key>/`), `backups/`, the `applied.jsonl` record of every apply, rewording and revert, global and project, the empty `lock` that keeps two `coach` commands from writing at once, the `checks.jsonl` verdict history (a project's own under `projects/<key>/`), and the raw `drafts-*.txt` replies of `coach --draft` |
| `DIR/CLAUDE.md` | you; written only by `coach apply`, `coach revert` and `coach reword` with `--project DIR --write` | a project's instructions; read by `coach --project DIR` |

Sensitive outputs are written with restrictive permissions: staged transcripts,
prepared transcripts, reports, snapshots and the progress memo are files of mode
0600 inside directories created 0700. Each one is written to a fresh owner-only
file and renamed into place, so replacing a file that was left behind with looser
permissions never exposes the new contents, and a name that someone else turned
into a symlink is replaced rather than written through.

### Network and what leaves your machine

Four commands call the model, all by running your installed Claude Code
(`claude -p`) on your own subscription: the default report, `extract`,
`progress` and `coach --draft`. Two more run those same ones: `week` (the insights
report and `extract` unless skipped, `progress` only with `--progress`, the coach
draft only with `--coach-draft`), and the job that `schedule install --write` sets
up, which is `week --days 7` once a week and so sends what the report and
`extract` send, never the `progress` memo or a coach draft. Every other command is
local only: `select`, `failures`, `coach` without `--draft`, `coach show`, `coach apply`, `coach
revert`, `coach reword`, `coach check`, `coach history`, `prepare`, `aggregate`, `report`,
`validate`, `prompt`, `auth` (which talks only to the macOS keychain) and
`schedule` itself (which runs only `launchctl` or `systemctl`).

**The default report** (`weekly-insights --days N`, also spelled `run`) runs the
builtin `/insights` against the staged config directory.
The child sends whatever the builtin sends for a normal `/insights` run: the
session transcripts in the window (your prompts, assistant replies, file paths and
project names) plus their cached metadata.

**`progress`** sends, on stdin, in one prompt:

- the extracted text of the last N weekly reports: at-a-glance summaries, project
  areas, wins, friction categories and their verbatim examples, suggested
  `CLAUDE.md` additions, suggested features, and horizon items
- **your current global `~/.claude/CLAUDE.md`, in full, truncated only at 24000
  characters.** If that file holds anything you do not want sent to the model, do
  not run `progress`.
- the numeric trend table, when snapshots exist

**`extract`** sends, on stdin, one session per call: the rendered transcript of
each session in the window that lacks canonical facets (your prompts and the
assistant's replies, truncated per turn, plus the session id, start time and
project path), with the embedded extraction prompt (`weekly-insights prompt`) as
the instructions. At most `--limit` sessions per run; `--dry-run` shows which
ones without sending anything.

**`coach --draft`** (and `week --coach-draft`) sends, on stdin, in one call, for
each gap (at most 3, at most 16 KiB in all) exactly these fields: its key, the
friction label or the failure class and key, the event count, the sessions, the
window's substantive sessions and the window label; for a friction gap at most 3
of the window's friction descriptions, each truncated to 300 characters with URLs,
absolute paths and hashes replaced by `<url>`, `<path>` and `<hash>` (a relative
path such as `hooks/guard.sh` is sent as written); for a failure gap its normalized
signature (URLs, absolute paths, hashes and numbers replaced the same way, at most
100 characters); and the
earlier model-drafted fixes for the same gap, read from `applied.jsonl`: at most 3
whose latest apply was reverted, removed or regressed, labelled "the user rejected
these; do not repeat them", and at most 1 that stuck, labelled "this worked before",
each a line this tool wrote into `CLAUDE.md` from an earlier draft, joined to one
line, truncated to 300 characters and redacted the same way. No other `CLAUDE.md`
text is sent. It never sends the rest of `CLAUDE.md`, `settings.json`, transcripts, correction quotes, session ids,
project names or paths; duplicates against `CLAUDE.md` are found locally. The
drafting prompt is `weekly-insights prompt coach-draft`, and `--dry-run` prints
the exact bytes without sending them. `coach` without `--draft`, `week` without
`--coach-draft` and the scheduled run send nothing new.

Nothing else in the tool makes a network request, and the tool itself uploads
nothing anywhere.

## Configuration

`--config` points at a JSON file:

```json
{
  "exclude_project_globs": [
    "/private/tmp/*",
    "/tmp/*",
    "*/scratchpad/*",
    "*/.claude/worktrees/*"
  ]
}
```

Sessions whose project path matches are dropped from the window. Agent scratchpads
and eval-harness runs are not work you did, and they can outnumber real sessions
badly: in one real week they were 163 of 200. The builtin counts them.

## Reading the trend output

- **Rates, not counts.** Headline metrics are per session.
- **Mind the facet source.** Snapshots built from normalized builtin facets are not
  cleanly comparable to ones built from canonical extraction; `sessions.facet_source`
  records which, and the trend page warns at the boundary.
- **Small samples.** At roughly 30 sessions a week, a shift of one or two events is
  not a trend.
- **Hours are weak.** Duration is wall clock between first and last message. Session
  and message counts are the reliable volume signals. The builtin has the same
  distortion.
- **Facets are judgments.** Only the counters from `session-meta` are exact.
- **Self-inflicted versus external** is a classification by fixed rules over the
  error text, not a judgment: a rule change moves the line, so compare weeks built
  by the same version.

## License

MIT. See [LICENSE](LICENSE).
