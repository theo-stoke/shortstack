# stax

A fast TUI for [Graphite](https://graphite.dev) stacks — the VS Code Graphite
sidebar, in your terminal, without the lag.

## Why

graphite-tui is built on Ink (React in the terminal) and shells out to `gt`
(a Node CLI, ~400ms per call) for everything. stax is Go + bubbletea and reads
Graphite's metadata straight from `.git/.graphite_cache_persist` — rendering
never spawns a process. `gt` only runs for mutations (sync, restack).

## Install & usage

```sh
go install .           # from this repo → ~/go/bin/stax (make sure it's on PATH)

stax                   # run inside any gt-initialized repo
stax --dump            # print stack state without the TUI
```

| Key | Action |
|-----|--------|
| `j` / `k` / wheel | move |
| `enter` / click selected row | checkout branch (`git switch`) |
| `tab` | focus the files panel (`j`/`k` to pick a file, `tab`/`esc` back) |
| `v` | diff in your pager — the whole branch, or the picked file in the files panel |
| `e` | open the picked file in `$EDITOR` (falls back to `code`) |
| `o` / right-click | open the branch's PR in Graphite (resolves the number via `gh`) |
| `y` | copy branch name to clipboard |
| `d` | delete branch + metadata (`gt delete`, asks `y` to confirm; local-only, children restack onto parent) |
| `s` | `gt sync -f` (prunes merged/closed branches) |
| `S` | `gt submit --stack` (creates/updates PRs for the whole stack, commit messages as titles) |
| `r` | `gt restack` |
| `R` | reload |
| `q` | quit |

Rows show the tip commit subject on a tree rail, like the sidebar. Markers:
`●`/`▸` current branch · `⟳` needs restack · `⇡` needs submit · `✓` submitted & clean.
The view auto-refreshes every 2s, so changes made by `gt`/git elsewhere show up live.

## Roadmap (ripping the rest of the sidebar)

- [ ] PR number / CI status via the Graphite API (needs auth token from `~/.graphite_user_config`)
- [ ] Uncommitted changes as a collapsible file tree, inline row above trunk
- [ ] Commit / amend / absorb from inside the TUI

The selected branch's changed files (vs its recorded stack base) always show
in a panel above the status bar; results are cached per revision so cursor
movement stays instant.
