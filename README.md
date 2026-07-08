# stax

A fast TUI for [Graphite](https://graphite.dev) stacks — the VS Code Graphite
sidebar, in your terminal, without the lag.

## Why

graphite-tui is built on Ink (React in the terminal) and shells out to `gt`
(a Node CLI, ~400ms per call) for everything. stax is Go + bubbletea and reads
Graphite's metadata straight from `.git/.graphite_cache_persist` — rendering
never spawns a process. `gt` only runs for mutations (sync, restack).

## Usage

```sh
go build && ./stax     # run inside a gt-initialized repo
./stax --dump          # print stack state without the TUI
```

| Key | Action |
|-----|--------|
| `j` / `k` | move |
| `enter` | checkout branch (`git switch`) |
| `s` | `gt sync` |
| `r` | `gt restack` |
| `R` | reload |
| `q` | quit |

Row markers: `◉` current branch · `⟳` needs restack · `⇡` needs submit · `✓` submitted & clean.

## Roadmap (ripping the rest of the sidebar)

- [ ] PR number / title / CI status via the Graphite API (needs auth token from `~/.graphite_user_config`)
- [ ] Submit (`gt submit`) with confirm
- [ ] Branch rails in the gutter (fork/merge lines like the sidebar)
- [ ] Uncommitted changes as a collapsible file tree
- [ ] Auto-refresh via fsnotify on `.git`
- [ ] Commit / amend / absorb from inside the TUI
