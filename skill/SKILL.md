---
name: snapart
description: Use when a task must archive a web page or site as a portable, verifiable .snap artifact OR serve/preview an existing .snap over fast HTTP without extracting (Go snapview server with automatic Python fallback). Works across any agent harness.
version: 1.0.0
license: LicenseRef-MITNC-1.0
---

# snapart — capture web snapshots & serve them fast

One portable skill combining **web archival (`snapart`)** and **instant static HTTP serving (`snapserve` / Go `snapview`)** over the same `.snap` format.

## Files in this skill

| path | what |
|---|---|
| `SKILL.md` | these instructions |
| `scripts/snapart` | full CLI runner (probe, capture, inspect, extract, verify, serve, sync, gc) |
| `scripts/snapprobe` | pre-capture reconnaissance (`status`, SSR vs SPA, WAF/login detection, `<nav>` & `sitemap.xml`, recommended mode) |
| `scripts/snapextract` | offline extraction on existing `.snap` artifacts (`md`, `text`, `links`, `audit`, `diff`) without touching the network |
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

## Workflow 1 — Probe, capture & audit (recommended agent loop)

Always **probe first** before downloading a site blindly:

```bash
# 1. Pre-capture reconnaissance (SSR vs SPA, WAF/403, nav links, sitemap, recommendation)
scripts/snapprobe https://example.com/article --json

# 2. Capture according to recommendation
scripts/snapart create https://example.com/article --depth 1 [--compact]        # auto: single-file -> wget (+ auto Chromium JS on SPA); --compact optimizes heavy JPEG/PNG
scripts/snapart create https://example.com/spa --engine chromium                # JS-rendered DOM via Chromium headless (no Node needed)
scripts/snapart create https://example.com/docs --depth 2 [--max-pages 15]      # page + main menus (falls back to sitemap.xml; blocks trackers by default)
scripts/snapart create https://docs.example.com --depth 3 [--max-mb 150]        # recursive crawl with CDN subdomain assets + MB cap
scripts/snapart create https://intranet.local/page --allow-private --cookies cookies.txt --header "Authorization: Bearer $TOKEN"
scripts/snapart create https://example.com/local --from-dir ./out --kind site   # import folder (or DOM dumped by your browser tool)

# 3. Verify integrity & quality
scripts/snapart verify <ref>
scripts/snapextract audit <ref> --json
```

### Offline extraction / scraping on `.snap` (zero extra network calls)

Capture once into an immutable `.snap`, then extract as many times as needed locally:

```bash
scripts/snapextract md <ref> [--max-chars 12000]          # clean Markdown for LLM reading
scripts/snapextract text <ref> [--file path/page.html]    # clean plain text
scripts/snapextract links <ref> [--internal|--external] [--json]
scripts/snapextract diff <ref1> <ref2> [--text] [--json]  # compare two snapshots of the same URL
```

### Hybrid browser pattern (authenticated / complex SPAs)
If your agent harness already has a browser tool open with a user session, dump the rendered HTML/assets to a local directory and pack it with `scripts/snapart create <url> --from-dir ./dump --kind page`.

### Security rules built in
- **SSRF guard**: non-`http(s)` schemes and private/loopback/link-local/metadata IPs (`127.0.0.1`, `localhost`, `169.254.169.254`, RFC1918) are blocked by default on `probe` and `create` (including post-redirect targets). Pass `--allow-private` only for intentional local/LAN captures.
- **No secret persistence**: `--header` values and `--cookies` files are never written into `manifest.json`.
- **Symlink & Zip Slip protection**: `--from-dir` ignores symlinks escaping the source directory; `get`/`verify` block Zip Slip paths; `manifest.json` reads are capped at 32 MiB.

Depth presets (`--depth`):
- **`1`**: current page only + assets. Uses `single-file-cli` if available, else Chromium headless (`--engine chromium`), else `wget`.
- **`2`**: current page + up to `--max-pages` (default 15) internal pages, prioritizing `<nav>`/`<header>` links (and `sitemap.xml` when nav links are scarce).
- **`3`**: full recursive site crawl (`wget -r --level=3`) bounded by `--max-mb` (default 150 MB; `0` = unlimited), allowing same base-domain CDN assets.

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

## Where snapshots are stored (OS-agnostic)

By default, `.snap` artifacts are stored in the standard user-data directory for each OS (never scattered inside the user's current project repo unless explicitly requested):

| OS | Default store | Default `config.json` |
|---|---|---|
| **Linux** | `$XDG_DATA_HOME/snapart/store` (`~/.local/share/snapart/store`) | `~/.config/snapart/config.json` |
| **macOS** | `~/Library/Application Support/snapart/store` | `~/Library/Application Support/snapart/config.json` |
| **Windows** | `%LOCALAPPDATA%\snapart\store` | `%LOCALAPPDATA%\snapart\config.json` |

Precedence: **`--store <dir>` flag > `SNAPSTORE` env > `config.json` > OS default**.

```bash
# Inspect resolved store & config paths on any OS
scripts/snapart config

# Change default store permanently on any OS (writes config.json automatically)
scripts/snapart config --store ~/Documents/snapstore

# Use a per-project or custom store for one command (works identically on Linux/macOS/Windows)
scripts/snapart --store ./.snapstore create https://example.com --depth 1
```

- On POSIX (Linux/macOS), store directories are created `0700` and `.snap`/`index.json` files `0600` (owner-only).
- On native Windows without a POSIX shell (`sh`), run `python snapart ...` directly instead of `scripts/snapart`.

| setting | env | config key |
|---|---|---|
| store directory | `SNAPSTORE` | `store` |
| Chromium binary | `SNAPART_CHROME`, `CHROME_PATH` | `chrome` |
| single-file binary | `SNAPART_SINGLE_FILE` | `single_file` |
| Go server binary | `SNAPART_SNAPVIEW` | `snapview` |
| config file | `SNAPART_CONFIG` | — |

## Rules that keep the format intact

1. **Never put `created`, `source`, `tags`, or packaging metrics in `content_id`.** Only `schema, kind, url, entry, files_count, total_bytes` + `(path, sha256)` per file.
2. **Keep `tmp/` inside the store** so `os.replace()` stays atomic on the same filesystem.
3. **Unknown paths must 404** — only `/` falls back to `manifest.entry`.
4. **Keep Python and Go routing/URL-key parity** (`url_key`/`urlKey` include host + path segments).
5. **Exclude `.lock` and `tmp/**`** when mirroring.
