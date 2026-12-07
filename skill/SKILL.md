---
name: snapart
description: Use when a task must archive a web page or site as a portable, verifiable .snap artifact OR serve/preview an existing .snap over fast HTTP without extracting (Go snapview server with automatic Python fallback). Works across any agent harness.
version: 1.0.0
license: MIT
---

# snapart — capture web snapshots & serve them fast

One portable skill combining **web archival (`snapart`)** and **instant static HTTP serving (`snapserve` / Go `snapview`)** over the same `.snap` format.

## Files in this skill

| path | what |
|---|---|
| `SKILL.md` | these instructions |
| `scripts/snapart` | full CLI runner (capture, inspect, verify, serve, sync, gc). Uses the repo CLI or `snapart` on `PATH` and exposes `snapview` if present |
| `scripts/snapserve` | fast-path HTTP server runner: execs the static Go `snapview --serve` directly (~5 ms, ~10 MB RSS, zero-decompression `gzip`, `ETag`/`304`), or falls back to `scripts/snapart serve` in Python |

Run via `scripts/snapart <command>` / `scripts/snapserve <ref>` from inside the skill directory, or install once with `./install.sh` and call `snapart` / `snapview` directly.

## When to use

- **Capture**: *"Save this page/site so I can look at it later offline"*, *"Give me a reproducible, verifiable snapshot file"*, *"Archive this URL as a build/agent artifact"*.
- **Serve / preview**: *"Serve that snapshot so I can open it in my browser"*, *"Inspect a `.snap` file over HTTP without extracting it"*.
- **Manage / sync**: *"List my snapshots"*, *"Verify integrity"*, *"Mirror the store to NAS/S3"*, *"Prune old versions"*.

Do **not** use `--kind site` when you need a full browser replay of a JavaScript SPA (use `--kind page` for a single rendered page, or a WARC/Browsertrix crawler for multi-page SPAs) or when the target requires a login you do not have.

## Install (any harness)

```bash
# Automatic (CLI + Go snapview if go is installed + skill in detected harnesses):
./install.sh

# Manual for any harness:
install -m 0755 snapart ~/.local/bin/snapart
cp -r skill ~/.claude/skills/snapart      # Claude Code
cp -r skill ~/.codex/skills/snapart       # Codex
cp -r skill ~/.hermes/skills/snapart      # Hermes
cp -r skill ~/.agents/skills/snapart      # Antigravity / shared agents
cp -r skill .opencode/skill/snapart       # opencode (per project)
```

Optional native Go server (~5 ms startup, ~10 MB RSS, zero external deps):

```bash
(cd go && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o ~/.local/bin/snapview .)
```

If you copy `snapview` into `skill/scripts/snapview`, `scripts/snapserve` becomes completely self-contained for serving even without Python.

## Verify the environment first

```bash
scripts/snapart doctor      # python, store, chrome, single-file, node, wget, snapview, rclone
scripts/snapart selftest    # 8/8 offline in an isolated temp store (never pollutes user store)
```

- `modo page` (1 self-contained HTML, runs JS) needs `single-file-cli` + Chromium.
- `modo site` (recursive crawl, static HTML/CSS/assets) needs `wget`.
- `servidor (serve/view)` uses **Go (`snapview`)** automatically when found, else **Python (stdlib)**.

## Workflow 1 — Capture & verify (snap)

```bash
scripts/snapart create https://example.com/article --depth 1              # level 1: current page + assets (single-file if available, else wget)
scripts/snapart create https://example.com/article --depth 2 [--max-pages 15]  # level 2: page + main menus/nav links (offline clickable)
scripts/snapart create https://docs.example.com --depth 3 [--max-mb 150]  # level 3: full recursive crawl with MB quota cap
scripts/snapart create https://example.com/local --from-dir ./out --kind site
scripts/snapart ls                                                        # catalog
scripts/snapart show <ref>                                                # full manifest.json
scripts/snapart verify <ref>|all                                          # hashes, totals, paths, no extra ZIP files
```

Depth presets (`--depth`):
- **`1`**: current page only + its CSS/JS/fonts/images (including CDNs). Fast (~2–5 s).
- **`2`**: current page + up to `--max-pages` (default 15) internal pages, prioritizing `<nav>`/`<header>`/menu links and rewriting links for clean offline navigation.
- **`3`**: full recursive site crawl (`wget -r --level=3`) bounded by `--max-mb` (default 150 MB; `0` = unlimited).

`<ref>` accepts a full ID, an ID prefix (`59bca868`), a `.snap` file path (works without a store), or the original URL (resolved via `refs/<url-slug>/latest.id`).

## Workflow 2 — Fast HTTP serving (serve / view / open)

```bash
# Simple multi-artifact catalog (table with date, size, files, tags, serving all .snap files):
scripts/snapserve --catalog [--port 8790] [--open]
scripts/snapart catalog [--port 8790] [--bind 127.0.0.1] [--open] [--python]

# Fast server for a single artifact (Go snapview --serve when installed, else Python; default port 8790):
scripts/snapserve <ref>                          # http://127.0.0.1:8790
scripts/snapserve <ref> --port 0 --bind 127.0.0.1
scripts/snapserve <ref> --bind 0.0.0.0 --port 8790 --quiet
scripts/snapart serve <ref> [--port 8790] [--bind 127.0.0.1] [--open] [--python]

# Minimal quick viewer (random free port by default):
scripts/snapart view <ref> [--open] [--python]

# Extract to temp dir and launch browser (no resident server process):
scripts/snapart open <ref>
```

### Agent serving pattern (any harness)
1. Start `scripts/snapserve <ref> --port 8790` (or `--port 0` to avoid port collisions) in the background.
2. Read the first stdout line to get the bound `http://127.0.0.1:<port>/` URL.
3. Verify readiness with `GET /__snapart` (or `/__snapart/manifest.json`) if needed.
4. Share the URL with the user, and stop the process with `SIGTERM` / `SIGINT` when the user is done (`snapview` shuts down gracefully).

### HTTP semantics (identical in Go and Python)
- Route resolution: exact path → `<path>/index.html` → `<path>.html` (only when the last segment has no `.`) → root `/` falls back to `manifest.entry` → anything else returns **404** (HTML index in `serve`, plain list in `view`).
- Metadata endpoint: `/__snapart`, `/__snapart/manifest.json`, and `/manifest.json` return `manifest.json` (`GET` and `HEAD`).
- Go `snapview` additionally supports `ETag`/`304 Not Modified` (using each file's manifest SHA-256) and zero-decompression `Content-Encoding: gzip` straight from the ZIP's raw Deflate stream.

## Workflow 3 — Extract, mirror & maintain

```bash
scripts/snapart get <ref> ./out                  # safe extract (blocks Zip Slip)
scripts/snapart push <path|remote:path>          # atomic local mirror or rclone remote
scripts/snapart pull <path|remote:path>          # fetch objects + refs and reindex
scripts/snapart reindex                          # rebuild index.json from objects/
scripts/snapart gc [--keep N] [--dry-run]        # drop unreferenced objects, empty dirs & refs
scripts/snapart rm <ref>                         # delete artifact, index entry & refs
scripts/snapart sizes                            # raw vs packed disk usage
```

## Configuration

Precedence: **environment > `config.json` > auto-detection**.

| setting | env | config key |
|---|---|---|
| store directory | `SNAPSTORE` | `store` |
| Chromium binary | `SNAPART_CHROME`, `CHROME_PATH` | `chrome` |
| single-file binary | `SNAPART_SINGLE_FILE` | `single_file` |
| Go server binary | `SNAPART_SNAPVIEW` | `snapview` |
| config file | `SNAPART_CONFIG` | — |

`config.json` lives at `$XDG_CONFIG_HOME/snapart/config.json`, `~/Library/Application Support/snapart/config.json` (macOS), or `%LOCALAPPDATA%\snapart\config.json` (Windows). Default store: `$XDG_DATA_HOME/snapart/store`.

## Rules that keep the format intact

1. **Never put `created`, `source`, `tags`, or packaging metrics in `content_id`.** Only `schema, kind, url, entry, files_count, total_bytes` + `(path, sha256)` per file.
2. **Keep `tmp/` inside the store** so `os.replace()` stays atomic on the same filesystem.
3. **Unknown paths must 404** — only `/` falls back to `manifest.entry`.
4. **Keep Python and Go routing/URL-key parity** (`url_key`/`urlKey` include host + path segments).
5. **Exclude `.lock` and `tmp/**`** when mirroring.
