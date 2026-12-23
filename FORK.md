# This Fork

`hungcuong9125/agent-issue-tracker` is upstream [`ohnotnow/agent-issue-tracker`](https://github.com/ohnotnow/agent-issue-tracker) v1.20.4 plus the few changes below. Everything else in this repository's documentation describes upstream and holds here too.

## What it adds

- **Pagination and sorting.** `list` and `search` take `--limit <n>`, `--offset <n>` and `--sort oldest|newest`. With `--limit`, the JSON response also has `total_count` and `has_more`; without it the response is upstream's. `--offset` needs `--limit`, and `list --tree` refuses both because a page would break the hierarchy.
- **One database per repository, worktrees included.** Inside a linked git worktree, `ait` uses the main checkout's `.ait/ait.db`. Upstream looks in the worktree itself and reports it uninitialised. A stale or unverifiable worktree pointer, a submodule, and a worktree of a bare repository are treated as upstream treats them. A database that sits in the worktree itself is not read; reach it with `--db <worktree>/.ait/ait.db`.
- **Accented titles.** `list --human` and `list --tree` cut long titles by characters. Upstream cuts by bytes, which shortens Vietnamese titles early and can print half a letter.
- **Clearing a description.** `ait update <id> --description=` (or `--description ""`) empties the description when no agent session is active. Upstream always refuses, because an agent once wiped an issue with an empty heredoc. Programs built on `ait`, such as a tracker UI, use this form when a person empties the text, and earlier builds of this fork accepted it. The refusal stays wherever an accident is likelier: when `CLAUDE_CODE_SESSION_ID` is set, and everywhere for an empty `@file`, empty standard input or a value of only spaces. Agents that do not set that variable are not protected. A program started from an agent session inherits the variable and is refused; it has to remove it.
- **Conversion of this fork's old databases**, described next.

The code is in `internal/ait/page.go`, `worktree.go` and `fork_schema.go`, with small calls from `app.go`, `config.go`, `store.go` and `format.go`.

## Databases

The database schema is exactly upstream's: the fork has no numbered migration of its own and must not add one, because upstream will use the next number for something else.

Earlier builds of this fork did number their own migrations 5 and 6. A database they left is converted the first time this build opens it. Issues, notes, dependencies, claims, flush history and IDs stay as they are, and the numbers of deleted children are still not reused. The conversion is one transaction: it completes, or the file is left as it was. Afterwards an unmodified upstream v1.20.4 can use the database as well.

- **Open an old fork database with this build before any upstream build.** Upstream v1.20.4 takes the fork's migrations for its own, records schema version 7 and then fails on commands such as `create --parent` (`no such table: issue_aliases`). Opening the database with this build repairs that too.
- **Replace every copy of `ait` that uses the same database.** The fork's last build before this one (schema 6) refuses a converted database (`schema_too_new`) and changes nothing. Upstream v1.16.0 and older, and fork builds from before schema 5 such as the released v1.15.0, do not check: they open it and renumber the children of any issue that has had a child deleted. The old fork schema had triggers against that. They are gone, because they also block upstream's `update --parent` and `init --prefix`.

## Installing and updating

Build it from this repository (Go 1.21 or later downloads the Go 1.27 it needs by itself):

```bash
go build -o ait ./cmd/ait
```

The download links in the README and `go install ...@latest` fetch upstream's build, which has none of the additions above.

What `ait self-update` does depends on how the binary was built:

- **Built as shown above:** it has no version number, so `self-update` does nothing and looks nowhere. Update by building again.
- **Released from this repository:** the release workflow builds in the version and the address of the repository it runs in, so the binary looks at this fork's releases, never upstream's. The fork's releases are named after the upstream version they are built on plus a fork revision, such as `v1.20.4-hc.1`, so that they can never share a number with a release of upstream's. `ait version` and `self-update` only compare plain `vX.Y.Z` numbers: for such a build they report it as the latest and do not update it. Update by downloading the next release from this repository's releases page.
- **Released by upstream:** it looks at upstream's releases and never switches to this fork.

## Taking an upstream release

Upstream's history is part of this repository's, so a release is an ordinary merge. The fork's own tag `v1.15.0` is not upstream's, so keep upstream's tags out of `refs/tags`:

```bash
git fetch --no-tags https://github.com/ohnotnow/agent-issue-tracker.git refs/tags/vX.Y.Z:refs/upstream/vX.Y.Z
git merge refs/upstream/vX.Y.Z
```

Merge the resulting pull request with a merge commit. Squashing it drops upstream's history, and the next merge conflicts with everything again.

Where upstream now does something listed above, drop the fork's version.
