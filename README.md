# shortstack

[Graphite](https://graphite.dev) stack management in your terminal.

## Why

graphite-tui is built on Ink (React in the terminal) and shells out to `gt`
(a Node CLI, ~400ms per call) for everything. shortstack is Go + bubbletea and reads
Graphite's metadata straight from `.git/.graphite_cache_persist` — rendering
never spawns a process. `gt` only runs for mutations (sync, restack).

## Setup

Prereqs: [Go](https://go.dev/dl/) 1.22+ and the [Graphite CLI](https://graphite.dev/docs/install-the-cli)
(`gt`, with `gt init` run in your repo). Optional: [`gh`](https://cli.github.com)
authenticated (for the PR/CI column and the `o` open-PR key) and
[`delta`](https://github.com/dandavison/delta) (`brew install git-delta`) for a
syntax-highlighted diff view — without it `v` falls back to plain less.
macOS assumed (`open`, `pbcopy`).

```sh
go install github.com/theo-stoke/shortstack@latest   # once published

# or from a clone:
git clone https://github.com/theo-stoke/shortstack && cd shortstack
go install .                          # → ~/go/bin/shortstack

# if ~/go/bin isn't on your PATH:
echo 'export PATH="$HOME/go/bin:$PATH"' >> ~/.zshrc

cd your-gt-repo && shortstack         # run inside any gt-initialized repo
shortstack --dump                     # print stack state without the TUI
```

Two direct dependencies (bubbletea, lipgloss); one ~5 MB static binary; no
config files, no daemon.

| Key | Action |
|-----|--------|
| `?` | help overlay with every key |
| `j` / `k` / wheel | move |
| `enter` / click selected row | checkout branch (`git switch`) |
| `tab` | focus the files panel (`j`/`k` pick, `space` folds a directory, `tab`/`esc` back) |
| `v` | diff in delta/your pager — the whole branch, or the picked file |
| `e` | open the picked file in `$EDITOR` (falls back to `code`) |
| `o` / right-click | open the branch's PR in Graphite |
| `y` | copy branch name to clipboard |
| `n` | new branch stacked on current (`gt create -a`) |
| `c` / `a` / `A` | commit / amend / absorb (`gt modify -c -a`, `gt modify -a`, `gt absorb -a`) |
| `u` | undo the last gt operation (`gt undo`) |
| `d` | delete branch + metadata (`gt delete`, asks `y` to confirm) |
| `s` | `gt sync -f` (prunes merged/closed branches) |
| `S` | `gt submit --stack` |
| `r` | `gt restack` |
| `C` / `X` | continue / abort a conflict-halted gt command (banner appears mid-rebase) |
| `R` | reload |
| `q` | quit |

Rows show the PR title once one exists (commit subject before that), plus a CI
dot (green pass / red fail / yellow running) and the PR number — yellow number
means draft.

Rows show the tip commit subject on a tree rail, like the sidebar. Markers:
`●`/`▸` current branch · `⟳` needs restack · `⇡` needs submit · `✓` submitted & clean.
The view auto-refreshes every 2s, so changes made by `gt`/git elsewhere show up live.

## Done ripping the sidebar

- [x] PR number + CI status on every row (via `gh pr list`, one cached call, refreshed every 60s)
- [x] Uncommitted changes as an inline row above trunk, with a collapsible file tree (`space` folds a directory)
- [x] Commit (`c`) / amend (`a`) / absorb (`A`) from inside the TUI — `gt modify -c -a`, `gt modify -a`, `gt absorb -a`, run interactively

The selected row's changed files (vs its recorded stack base, or the working
tree for the uncommitted row) always show in a panel above the status bar;
results are cached per revision so cursor movement stays instant.
