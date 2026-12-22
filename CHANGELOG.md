# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Important
- This fork's schema migrations 5 and 6 are **not** the migrations 5 and 6 of upstream `ohnotnow/agent-issue-tracker` (v1.16.0 and later). Do not use one database with both.

### Changed
- `flush`, `init`, `create`, `list`, `ready`, `log`, `log purge`, `update` and `self-update` now reject unexpected positional arguments (usage error, exit 64). They used to be ignored, so `ait flush <id> --dry-run` performed a real flush.

### Fixed
- `delete --cascade`, `flush`, `close`/`cancel --note`, `close --cascade`, `note add` and `create` each write in one transaction, so a failure no longer leaves a half-applied change.
- Two agents claiming the same issue at once can no longer both succeed (`claim`, `update --claim`).
- Two concurrent `dep add` calls can no longer create a dependency cycle.
- `update --title ""` or a blank title is rejected instead of bypassing `title is required`.
- Creating a child after deleting an earlier sibling no longer collides with an existing ID.
- SQLite `foreign_keys` and `busy_timeout` now apply to every pooled connection.
- `list --tree` and `list --human` no longer drop issues whose parent falls outside the matched set — the default closed/cancelled filter, `--status`/`--type`/`--parent`, or a `--human` page. Such an issue is promoted to a display root, so each matched id renders exactly once, its matching descendants stay nested under it, and no non-matching ancestor is invented to reach it.
- `list --tree`/`--human` title truncation now cuts on grapheme-cluster boundaries instead of raw bytes, so Vietnamese NFC/NFD titles, variation selectors, skin-tone modifiers and ZWJ emoji are no longer split into invalid UTF-8. Stored titles are untouched; bytes that are already invalid are repaired with U+FFFD at render time only. The human table's suffix column width is clamped to stay positive in deep hierarchies.
- The grapheme scan behind title truncation now only lets a ZWJ join emoji. A title built from plain text interleaved with U+200D used to cluster into one indivisible run and so slipped past the 45-column limit whole — it is truncated like any other text, while `👨‍👩‍👧`, `🏳️‍🌈` and `🧑🏽‍🤝‍🧑🏾` still render as single clusters and flag pairs (`🇻🇳`) are never split. The pass keeps no per-cluster allocation and stops at the cut instead of indexing the whole string.
- `ProjectRoot()` now verifies a linked-worktree `.git` pointer before trusting it: the pointer must name exactly `<main>/.git/worktrees/<name>`, that directory must exist, and its own `gitdir` file must point back at the `.git` file which named it, with `<main>/.git` a real directory. Stale pointers left by `git worktree remove`, forged back-pointers, bare-repo worktrees (`<repo>.git/worktrees/<name>`), submodules inside a linked worktree (`<main>/.git/worktrees/<wt>/modules/<submod>`) and pointers collapsing to the filesystem root now fall back to the directory the command ran in, instead of aiming at another repository's database or `.gitignore`. A shared main-checkout DB supersedes any per-worktree `.ait/ait.db` an older version created.
- An issue ID now keeps meaning the same issue for as long as it exists. Opening the database used to renumber children densely, so after deleting `X.2` a recorded `X.3` silently pointed at the next sibling. Existing IDs are now never renumbered, numbering can have gaps, and the number of a deleted child is not given to a later one (schema migration 5 adds `issues.last_child_suffix` to remember it; numbers freed before the upgrade are unknown to it). `init --prefix` still re-keys every ID, and each issue keeps its own suffix.
- Siblings whose creation times disagree with the order of their IDs (a clock stepping back, two agents creating at once) no longer make every command fail with `UNIQUE constraint failed: issues.public_id`. Databases already in that state open again with their IDs unchanged.
- `create --human` and `update --human` no longer delete description lines starting with `#`, such as Markdown headings, nor ignore a title that starts with one. This replaces the earlier rule that such lines are comments. Only the editor's own help text is removed, a field you do not touch is left exactly as stored, and text directly under the title line is kept as description instead of being dropped.
- Deleting the whole description in `update --human` now clears it. It used to be ignored: silently when the title changed too, otherwise with `no fields were provided to update`. An explicit `update --description ""` clears it too; leaving the flag out keeps the description.
- `create --human` no longer reads a description that starts with `@` as a file name; `@file` still works with `--description`.
- A schema upgrade interrupted between a step and the recording of its version resumes on the next run instead of failing on a duplicate column. Several processes opening an old database at once now upgrade it once.
- `init --prefix` changes the prefix and the IDs in one transaction, so an interruption or a concurrent `create` can no longer leave issues under the old prefix.
- Commands that only read no longer take the database write lock on startup.
- Older binaries can no longer change issue IDs in an upgraded database (schema migration 6). **If you share a database between several copies of `ait`, upgrade all of them.** v1.15.0 and earlier keep working only while a command would not change or reuse an ID; otherwise they stop, changing nothing, with `this database needs a newer ait: this version would change or reuse existing issue IDs, so the command was stopped`. Run `ait self-update` or install the current release, then retry.
- A database with a newer schema than the binary understands is now refused with the error code `schema_too_new` and left untouched, instead of being used as if it were current.

## [1.15.0] - 2026-08-29

### Added
- `--limit` and `--offset` flags on `list` and `search` commands for pagination support, returning `total_count` and `has_more` metadata in JSON responses.
- `--sort <order>` flag on `list` and `search` for creation-time ordering: `oldest` (default) or `newest`.
- Project documentation in `docs/` including `WORKSPACE_PROTOCOL.md`, `issue-policy.md`, `FEATURE_INTAKE.md`, and design/review briefs.
- Multi-repo orchestration and recap skills under `docs/ait-skills/` (`ait-fleet`, `ait-recap`, `PEER_REVIEW.md`).

### Changed
- The main package moved from the repository root to `cmd/ait/` in support of the fixes below (with `go install`, the binary is named after the last element of the package path). Local builds are now `go build -o ait ./cmd/ait`; release builds and docs updated to match. No change to the CLI itself.

### Fixed
- Deterministic ordering for paginated `list` results when sorted.
- The self-update redirect for go-install users printed `go install github.com/ohnotnow/agent-issue-tracker@latest`, a command that could never work: `go.mod` declared the bare module name `agent-issue-tracker`, and Go refuses to install a module whose declared path doesn't match the path you asked for. The module is now declared under its full GitHub path and the hint points at `github.com/ohnotnow/agent-issue-tracker/cmd/ait@latest`, which installs a binary actually named `ait` rather than `agent-issue-tracker`. (Spotted by a passing agent reading the source; nobody had ever hit it in practice, because nobody could go-install the tool in the first place.) `go install` works from this release's tag onwards; older tags still carry the bare module name.
- `ait` now finds the main checkout's `.ait/ait.db` when run from inside a linked git worktree, instead of reporting the project uninitialised. `ProjectRoot()` walked up to the first path named `.git` and stopped; in a worktree that path is a file pointing at `<main>/.git/worktrees/<name>`, so the root resolved to the worktree and its missing `.ait/` looked like an uninitialised project. It now parses the `gitdir:` pointer (relative paths resolved against the `.git` file's directory) and, when it names a `worktrees/<name>` entry under a `.git` directory, returns the parent of that `.git` directory. A plain `.git` directory, a malformed pointer, and an explicit `--db` are unaffected.


## [1.14.0] - 2026-07-12

### Changed
- Commands no longer silently create the database — a breaking change. Every DB-backed command except `init` now refuses to run until `ait init` has been done, returning `{"error": {"code": "uninitialised", "message": "no ait database at <path> — run 'ait init' first"}}` with exit code 1. Previously a stray `ait list` in the wrong directory quietly bootstrapped `.ait/ait.db` (and, in a git repository, edited that repo's `.gitignore`) — and its empty-looking response couldn't be told apart from "this project uses ait and has nothing open", so an agent could happily start filing issues in a project that never used ait at all. The error code, exit code, and message shape all match `ant`, so an agent hopping between the two tools sees one contract. `--db :memory:` remains exempt.
- Errors now go to stderr — also breaking. The JSON `{"error": …}` envelope used to share stdout with data, so a pipeline like `ait list | jq '.issues[]'` or an `$(ait export …)` capture would ingest an error as if it were data. stdout now only ever carries data; failures are the envelope on stderr plus a non-zero exit code, matching `ant` and every other JSON-speaking CLI (gh, kubectl, aws). Scripts that parsed errors from stdout need `2>&1`.
- `init` now tops up the `.gitignore` entry on every run rather than only when first creating `.ait/`, so an entry that's been lost (or a project that gained a `.git` since init) is repaired by re-running `ait init`. An unwritable `.gitignore` warns on stderr instead of failing the whole init — the database is already set up by that point.

### Added
- `init` reports what the `.gitignore` step did: `gitignore_updated: true` when the entry was added this run, and a `note` field (`"no .git directory — not adding .ait/ to .gitignore"`) when there was no repository to add it to. A quick `ait init` in a brand-new project now tells you about the gap up front, instead of leaving it to be discovered at the first `git status` after `git init`. Both fields mirror `ant init`.

### Fixed
- An unknown command (`ait lst`, say) no longer creates the database as a side effect. main opened the database before the command name was checked, so even a typo bootstrapped `.ait/`; unknown commands are now rejected (usage error, exit 64) before the database is touched.

## [1.13.0] - 2026-06-07

### Added
- `delete <id> --force` (with `--cascade` for subtrees) — a narrow, guarded way to permanently remove a genuine mistake: a fat-fingered duplicate, a throwaway, an issue created against the wrong parent. Until now the only options were `cancel` (which leaves a visible stub forever) and `flush` (which won't touch an issue while its root tree is still open), so an honest slip lingered in every `--all` listing for the life of the project. `delete` is deliberately guarded — nothing happens without `--force`, and an issue that has children is refused unless you also pass `--cascade` — and, unlike `flush`, it records nothing: it's the "this should never have existed" escape hatch, not housekeeping of completed work. Notes and dependency links are cascade-removed automatically, and the response lists exactly what was deleted.
- `init` (and re-keying) now returns more than just the prefix: `db` (the resolved database path), `schema_version`, `created` (whether this call opened a fresh database), and `rekeyed` (how many existing issue IDs were rewritten). Re-keying rewrites every ID in the project — a consequential, once-in-a-while operation — and the previous single-word `{"prefix": "…"}` reply gave no way to tell a fresh database from a re-key, how many IDs it touched, or where the database lives. The new fields are purely additive, so anything reading `.prefix` keeps working.

## [1.12.0] - 2026-05-30

### Added
- `ait` now adds `.ait/` to your project's `.gitignore` the first time it creates its data directory inside a git repository, so the local issue database isn't committed. It only does this for the default `.ait/ait.db` location, leaves custom `--db` paths and non-git directories alone, and never overwrites a `.ait/` entry you've already added or removed yourself. Mirrors the behaviour of the companion `ant` tool.

## [1.11.0] - 2026-05-28

### Added
- `update --claim <agent-name>` (also `edit --claim`) — fold a claim into an update so you can claim an issue and mark it `in_progress` in a single call, instead of running `claim` then `update`. Agents (this one included) regularly assume `update` can claim, or trip over the two-step dance; this removes the round-trip. Uses the same rules as the `claim` command — it fails with a conflict if the issue is already held — and `--claim` on its own counts as a valid update.
- `cancel --note "<text>"` (with `--reason` as an alias) — attach a note while cancelling, matching the surface `close` already had. Stored as a `Cancelled: <text>` note. A small paper-cut for agents that learned `close --note` and reached for the same on `cancel`.

### Fixed
- `close --note` and `cancel --note` no longer emit two JSON documents (the note acknowledgement followed by the issue ref). They now return a single issue ref, so a caller parsing stdout gets one object rather than tripping over trailing JSON. Plain `note add` still prints its acknowledgement as before.

## [1.10.0] - 2026-05-20

### Added
- `add` as an alias for `create`. Coding agents (this one included) regularly try `ait add ...` on muscle memory, hit an error, read help, then retry with `create`. The alias removes that round-trip — both spellings now do the same thing, and shell completion treats them identically.

## [1.9.0] - 2026-05-15

### Added
- `update --human` (also `edit --human`) — mirrors `create --human` for editing. Opens `$EDITOR` pre-filled with the issue's current title and description so you can fix a typo (or rewrite the lot) without retyping it on the command line.
  - Only fields you actually change in the editor are written, so saving with no edits surfaces the existing "no fields were provided to update" error rather than silently no-op'ing.
  - Composes with other flags, e.g. `ait update PROJ-1 --human --priority P0`.
  - `--human` is mutually exclusive with `--title` / `--description` — the editor is the source of truth when it's open.

## [1.8.2] - 2026-05-04

### Added
- Internal `tag-release` maintainer skill (lives in `.claude/skills/`) — just looks through the state of the repo and suggests what needs doing before tagging a release.

## [1.8.1] - 2026-05-04

Test tag to exercise `self-update`. No functional changes.

## [1.8.0] - 2026-05-04

### Added
- `self-update` command — download, verify, and atomically swap the running binary against the latest GitHub release. Mirrors the surface of the sibling `ant` tool so the two stay muscle-memory compatible.
  - `ait self-update` — interactive flow showing release notes and a y/N prompt.
  - `ait self-update --yes` (or `-y`) — skip the prompt.
  - `ait self-update --check` — report only; exits 0 if up to date, 1 if a newer release is available, 2 if the lookup failed (mirrors `composer outdated`).
  - Verifies the downloaded binary against a published `SHA256SUMS` before swapping. Refuses to run on dev builds, redirects Homebrew and `go install` users to the right tool, warns (but proceeds) for `/usr/bin` and `/usr/local/bin` on Linux, and bails out before any download if the install directory is unwriteable.
- Release workflow now publishes a `SHA256SUMS` asset alongside the platform binaries so users can verify downloads independently of self-update.

### Changed
- `version` upgrade hint now mentions `ait self-update` alongside the releases page link.
- Internal: error plumbing gained an `ExitWithCode` / `SilentExit` pair so commands can return a specific shell exit code (with or without the JSON error envelope). `WriteError` was split out of `ExitWithError` to support the new path.

## [1.7.0] - 2026-05-03

### Added
- `ait-fleet` Claude skill — multi-repo orchestration for projects that span more than one git repository (e.g. separate frontend and backend repos). Walks the user through creating a manifest at `~/.config/ait-fleet/<name>.json`, validates each repo path and prefix, and documents the textual linking convention (`Linked epic: <alias>:<id>`, `Blocked by <alias>:<id>`) used to coordinate work across DBs via the existing `--db` flag. No binary changes — cross-DB linking is deliberately kept out of the tool itself and noted as such in `CLAUDE.md`.

## [1.6.0] - 2026-05-03

### Changed
**Breaking-ish:** if you have custom scripts or tooling that relied on the old 'full fat' output JSON format, you'll need to update your code. Mutating commands now return slim output by default, dropping the verbose full-record echo that wasted a lot of tokens. Pass `--long` on any of these commands to get the full record back.
  - `create`, `update`, `close` (single), `cancel`, `reopen`, `claim`, `unclaim` now return a slim issue ref (`{id, title, status, type, priority}`) by default. `--long` returns the full `Issue`.
  - `close --cascade` returns `{closed: [refs]}` by default. `close --cascade --long` returns `{closed: [Issues]}` with full records.
  - `dep add` and `dep remove` now return a slim ack (`{ok, blocked_id, blocker_id}`) by default. `--long` returns the full blocker list (the previous behaviour, equivalent to `dep list`).
  - `note add` returns a slim ack (`{ok, issue_id, note_id}`) by default. `--long` returns the full `Note` record.
- `list` now includes a `hidden_count` field in the JSON response when the default filter is active (no `--all`, no explicit `--status`). It tells you how many closed/cancelled issues are being filtered out so an empty-looking response is never a surprise. Omitted when `--all` or `--status` is passed.

### Added
- Help text for `list` and `ready` now calls out the default filter and the slim-vs-`--long` distinction respectively, addressing user feedback that both behaviours can catch new callers off-guard.

## [1.5.0] - 2026-04-20

### Added
- `--note <text>` flag on `close` — the clearer name for what was previously `--reason`. Attaches a closing note to the issue before closing it.
- `ait-recap` Claude skill — generates a friendly markdown summary of recent `ait` activity for the current project or across a directory of projects. Useful as an aide-mémoire before a status update.

### Changed
- `--reason <text>` on `close` is now documented as an alias for `--note`. Existing scripts, agents and skills continue to work unchanged.
- `plan-to-ait` Claude agent reworked around a TDD-oriented flow.

### Fixed
- zsh shell completion for `close` now offers `--note` and `--reason` (previously only `--cascade` was completed).

## [1.4.0] - 2026-04-12

### Added
- `--human` flag on `create` — opens `$EDITOR` (falling back to `vi`) with a git-commit-style template so the title and description can be authored interactively. Useful when writing out a longer description is easier than passing it on the command line.

## [1.3.0] - 2026-04-03

### Added
- **Flush history** — `flush` now records all flushed issues into the database before deleting them, preserving a searchable record of completed work.
- `--summary` flag on `flush` — attach an editorial note describing what was accomplished (e.g. `ait flush --summary "Fixed pg compatibility"`).
- `log` command — view flush history with slim/long output modes, `--last`, `--since`, and `--search` flags.
- `log purge` subcommand — compact old history by removing per-issue items while keeping summary rows (`--keep`, `--before`), or fully delete old entries with `--full`.
- Schema migration (v4) to add `flush_history` and `flush_history_items` tables.

### Changed
- `flush` help text updated to document `--summary` and history recording.

## [1.2.2] - 2026-03-20

### Added
- `edit` command alias for `update` — works identically, including shell completion and help text.

### Fixed
- `ready` now respects parent epic dependencies — tasks inside a blocked epic no longer appear as ready.

## [1.2.1] - 2026-03-19

### Added
- `--reason <text>` flag on `close` — automatically adds a note with the reason before closing the issue.
- `@file` syntax for `--description` on `create` and `update` — reads description content from a file (e.g. `--description @spec.md`).

### Changed
- Clearer validation message when attempting to add a task directly under an initiative — now suggests creating an epic first.

## [1.2.0] - 2026-03-13

### Added
- New `initiative` issue type — the strategic "why" above epics. Initiatives are always top-level and can contain epics as children.
- Three-tier hierarchy: initiative > epic > task, with parent-type validation enforced at creation time.
- Schema migration (v3) to add `initiative` to the issue type constraint.

### Changed
- Markdown export uses "Epics" heading instead of "Tasks" when exporting an initiative.
- Human and tree list views sort initiatives first, then epics, then tasks.
- Shell completion now includes `initiative` in type values.

## [1.1.2] - 2026-03-12

### Fixed
- Human (`--human`) and tree (`--tree`) list views now render deeply nested hierarchies correctly — previously only one level of children was shown.

## [1.1.1] - 2026-03-12

### Changed
- Refactored command routing into a registry pattern (`command.go`, `command_registry.go`), replacing the switch statement in `app.go`. This also makes per-command help and shell completion data-driven from a single source.
- Simplified shell completion generation to derive flag lists from the command registry.

### Fixed
- `update --help` now shows command-specific help instead of failing.

## [1.1.0] - 2026-03-11

### Added
- Shell tab completion for bash and zsh (`ait completion bash`, `ait completion zsh`). Completes subcommands, flags, flag values, and issue IDs.
- Per-command `--help` / `-h` support for every subcommand with usage text, flags, and examples.

### Fixed
- Search is now properly case-insensitive (added `COLLATE NOCASE` to query).

## [1.0.0] - 2026-03-05

First stable release. Core feature set:

- Hierarchical issue tracking (epics and tasks) with Sqids-based public IDs
- Dependencies with transitive cycle detection
- Notes for preserving context between sessions
- Issue claiming for multi-agent coordination
- `ready` command for surfacing unblocked work by priority
- Markdown export for delegating work to sub-agents
- Cascade close for entire subtrees
- `flush` for cleaning up completed work
- Human-readable (`--human`) and tree (`--tree`) list views
- Forward-only schema migration system
- Custom database path via `--db`

[Unreleased]: https://github.com/ohnotnow/agent-issue-tracker/compare/v1.15.0...HEAD
[1.15.0]: https://github.com/ohnotnow/agent-issue-tracker/compare/v1.14.0...v1.15.0
[1.14.0]: https://github.com/ohnotnow/agent-issue-tracker/compare/v1.13.0...v1.14.0
[1.13.0]: https://github.com/ohnotnow/agent-issue-tracker/compare/v1.12.0...v1.13.0
[1.12.0]: https://github.com/ohnotnow/agent-issue-tracker/compare/v1.11.0...v1.12.0
[1.11.0]: https://github.com/ohnotnow/agent-issue-tracker/compare/v1.10.0...v1.11.0
[1.10.0]: https://github.com/ohnotnow/agent-issue-tracker/compare/v1.9.0...v1.10.0
[1.9.0]: https://github.com/ohnotnow/agent-issue-tracker/compare/v1.8.2...v1.9.0
[1.8.2]: https://github.com/ohnotnow/agent-issue-tracker/compare/v1.8.1...v1.8.2
[1.8.1]: https://github.com/ohnotnow/agent-issue-tracker/compare/v1.8.0...v1.8.1
[1.8.0]: https://github.com/ohnotnow/agent-issue-tracker/compare/v1.7.0...v1.8.0
[1.7.0]: https://github.com/ohnotnow/agent-issue-tracker/compare/v1.6.0...v1.7.0
[1.6.0]: https://github.com/ohnotnow/agent-issue-tracker/compare/v1.5.0...v1.6.0
[1.5.0]: https://github.com/ohnotnow/agent-issue-tracker/compare/v1.4.0...v1.5.0
[1.4.0]: https://github.com/ohnotnow/agent-issue-tracker/compare/v1.3.0...v1.4.0
[1.3.0]: https://github.com/ohnotnow/agent-issue-tracker/compare/v1.2.2...v1.3.0
[1.2.2]: https://github.com/ohnotnow/agent-issue-tracker/compare/v1.2.1...v1.2.2
[1.2.1]: https://github.com/ohnotnow/agent-issue-tracker/compare/v1.2.0...v1.2.1
[1.2.0]: https://github.com/ohnotnow/agent-issue-tracker/compare/v1.1.2...v1.2.0
[1.1.2]: https://github.com/ohnotnow/agent-issue-tracker/compare/v1.1.1...v1.1.2
[1.1.1]: https://github.com/ohnotnow/agent-issue-tracker/compare/v1.1.0...v1.1.1
[1.1.0]: https://github.com/ohnotnow/agent-issue-tracker/compare/v1.0.0...v1.1.0
[1.0.0]: https://github.com/ohnotnow/agent-issue-tracker/releases/tag/v1.0.0
