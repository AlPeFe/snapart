---
name: snapart
description: Use when a task must archive a web page or site as a portable, verifiable artifact that can be listed, served, extracted and replicated later. Turns any URL into a single content-addressed .snap file (ZIP + manifest), served without extracting.
version: 1.0.0
license: MIT
---

# snapart — web pages as portable artifacts

## Files in this skill

| path | what |
|---|---|
| `SKILL.md` | these instructions |
| `scripts/snapart` | runner for the CLI. Works inside the cloned repo or, if the skill was copied alone, delegates to `snapart` on `PATH` |

Run it as `scripts/snapart <command>`, or install once with `install.sh` and use
`snapart <command>`. The CLI itself is a single stdlib Python 3 file — no packages,
no virtualenv, no network access to run.

```bash
scripts/snapart doctor      # is this host able to capture?
scripts/snapart selftest    # 8/8 without network
```

A snapshot is **one file** (`.snap`): a ZIP holding `manifest.json` plus the page
payload. The file name is the SHA-256 of its **content**, so identical captures
deduplicate automatically and replicas never conflict. Writing is atomic
(`tmp` → `fsync` → `os.replace`), so a partial artifact can never be mistaken for a
complete one. Serving reads the requested member straight out of the archive — nothing
is extracted to disk.

## When to use

- "Save this page/site so I can look at it later without the network."
- "Give me a reproducible snapshot of this page as a file I can move around."
- "Archive this and tell me what changed later / recover it by id."
- Anywhere a build/agent needs a stable artifact instead of a live URL.

Do **not** use it when you need a full browser replay of a JavaScript app (that is
WARC/Browsertrix territory) or when the target is behind a login you do not have.

## Install (any harness)

```bash
# 1. the CLI is a single stdlib Python file — no dependencies
install -m 0755 snapart ~/.local/bin/snapart     # or anywhere on PATH

# 2. the skill: copy this directory where your harness reads skills
cp -r skill ~/.claude/skills/snapart             # Claude Code
cp -r skill ~/.codex/skills/snapart              # Codex
cp -r skill ~/.hermes/skills/snapart             # Hermes
cp -r skill .opencode/skill/snapart              # opencode (per project)
```

No harness required: the CLI is usable by hand, from Make, from CI, or from any agent
that can run a shell command.

## Verify the environment first

```bash
snapart doctor      # python, store, chrome, single-file, node, wget, rclone
snapart selftest    # end-to-end with NO network: pack, verify, serve, 404, metadata
```

`selftest` must print `8/8 correctos`. If `modo page` is unavailable, set
`SNAPART_CHROME` / `SNAPART_SINGLE_FILE` or write `config.json` (see below).

## Core workflow

```bash
snapart create https://example.com/article          # one page  -> 1 self-contained HTML
snapart create https://docs.example.com --kind site --level 2   # recursive crawl
snapart ls                                          # catalog
snapart show <ref>                                  # full manifest
snapart view <ref> [--open]                          # 5 ms / 10 MB if snapview (Go) is on PATH,
                                                    # else Python (~90 ms / 23 MB); --python forces
snapart serve <ref> [--port 8790] [--bind 0.0.0.0]   # full server for the LAN
snapart open <ref>                                   # extract and launch browser, then exit
snapart get <ref> ./out                             # extract
snapart verify <ref>|all                            # recompute hashes and id
snapart push <path|remote:path>                     # mirror the store
snapart pull <path|remote:path>                     # fetch artifacts
snapart gc [--keep N] [--dry-run]                   # drop unreferenced objects
```

`<ref>` is a full id, an id prefix (`2f9879`), a `.snap` path, or the original URL
(resolved through `refs/<url-slug>/latest.id`).

## Configuration

Precedence: **environment > config.json > auto-detection**.

| setting | env | config key |
|---|---|---|
| store directory | `SNAPSTORE` | `store` |
| Chromium binary | `SNAPART_CHROME`, `CHROME_PATH` | `chrome` |
| single-file binary | `SNAPART_SINGLE_FILE` | `single_file` |
| config file | `SNAPART_CONFIG` | — |

`config.json` lives at `$XDG_CONFIG_HOME/snapart/config.json`, `~/Library/Application
Support/snapart/config.json` (macOS) or `%LOCALAPPDATA%\snapart\config.json` (Windows).
Default store: `$XDG_DATA_HOME/snapart/store`.

```json
{"store": "/srv/artifacts", "chrome": "/usr/bin/chromium"}
```

## Format and cost

A `.snap` is a ZIP (deflate) with `manifest.json` inside — readable with `unzip -l`.
Serving reads only the requested member: RSS does not grow with artifact size
(529 KB page and 5.1 MB site both ≈23 MB; ~14 MB of that is the interpreter).
`view` is the fast path; `serve` adds logging and multi-connection robustness;
`open` extracts to a temp dir and exits, so nothing stays resident.

## Artifact layout

```
<store>/
├── objects/ab/ab12…snap        # immutable, name = content id
├── refs/<url-slug>/latest.id    # which id is "latest" for that URL
├── refs/<url-slug>/<stamp>.id   # history of ids for that URL
├── index.json                   # catalog; regenerable with `reindex`
└── tmp/                         # in-flight writes
```

The artifact itself carries its manifest, so it is self-describing: `snapart show
file.snap`, `snapart verify file.snap` and `snapart serve file.snap` all work on a
`.snap` copied from another machine, with no store and no index.

## Rules that keep this usable

1. **Never put `created`, `source`, `tags` or packaging metrics in the content hash.**
   Only `schema, kind, url, entry, files_count, total_bytes` + `(path, sha256)` per
   file. Otherwise every re-capture of an unchanged page creates a new object and
   dedupe dies.
2. **Keep `tmp/` inside the store.** `os.replace` is only atomic on the same
   filesystem.
3. **A missing path must 404.** Only the root `/` may fall back to `manifest.entry`;
   returning the entry for unknown paths silently breaks every missing asset.
4. **`reindex` must set `packed_bytes` from `stat().st_size`** — the in-zip manifest
   deliberately does not carry it, so a fresh `pull` would otherwise show 0 B.
5. **Bump `ID_ALGO`** (`content-v1`) if the hashing changes; `verify` then reports
   "formato antiguo" instead of a false corruption.
6. **Exclude `.lock` and `tmp/**`** when mirroring.

## Limits

- One artifact per server process; multi-artifact catalog serving is not implemented.
- Deflate compression (ZIP). A cold archive could add zstd outside the artifact.
- `--kind site` does not execute JavaScript: SPAs come out empty. Use a WARC-based
  crawler for those.
- No encryption or signature: an artifact that leaves the host is readable as-is.

## Troubleshooting

| symptom | cause | fix |
|---|---|---|
| `no encuentro single-file-cli` | npm package missing | `npm i -g single-file-cli`, or set `SNAPART_SINGLE_FILE` |
| `no encuentro un Chromium` | no browser on PATH | set `SNAPART_CHROME` or install chromium |
| capture creates no HTML | single-file cannot exec `node` (common under systemd/cron) | put node on PATH or use a wrapper script as `SNAPART_SINGLE_FILE` |
| `id ambiguo` | prefix matches several artifacts | use more characters or the full id |
| ls shows `0 B` after `pull` | index rebuilt without sizes | run `snapart reindex` |
