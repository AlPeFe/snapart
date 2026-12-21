<p align="center">
  <img src="assets/logo.svg" alt="snapart — ARC Systems & Archives" width="460">
</p>

<p align="center">
  <strong>Archivador web en un único fichero <code>.snap</code> (ZIP + <code>manifest.json</code> + SHA-256) para consultar sin conexión ni descomprimir.</strong>
</p>

<p align="center">
  <a href="https://github.com/AlPeFe/snapart/actions/workflows/ci.yml">
    <img src="https://github.com/AlPeFe/snapart/actions/workflows/ci.yml/badge.svg" alt="CI">
  </a>
  <img src="https://img.shields.io/badge/python-3.10%2B-161715?labelColor=8cc8ff" alt="Python 3.10+">
  <a href="LICENSE">
    <img src="https://img.shields.io/badge/licencia-MITNC--1.0-161715?labelColor=2aa36b" alt="Licencia MITNC-1.0">
  </a>
</p>

---

<p align="center">
  <a href="assets/promo.mp4">
    <img src="assets/promo.gif" alt="snapart — demo promocional" width="800">
  </a>
  <br>
  <sub>Vídeo HD con voz (1280×720 MP4): <a href="assets/promo.mp4">Español</a> · <a href="assets/promo-en.mp4">English</a></sub>
</p>

**snapart** archiva páginas y sitios web como artefactos inmutables de un solo archivo (`.snap`). Por dentro es un **ZIP estándar** con un `manifest.json` y hashes SHA-256: puedes abrirlo en tu navegador al instante sin extraer nada a disco, moverlo por USB/NAS/S3 o inspeccionarlo con cualquier programa de ZIP.

- **Un solo fichero por captura**: fácil de guardar, compartir o respaldar.
- **Tres niveles de captura** (`--depth 1`, `2`, `3`): desde una sola página hasta navegación por menús o sitio completo.
- **Lectura instantánea sin descomprimir**: servidor local/LAN y catálogo web multi-artefacto (`snapart catalog`).
- **Sin dependencias externas**: un script Python (stdlib) + servidor opcional en Go (`snapview`) que arranca en ~5 ms.
- **Listo para agentes de IA**: incluye una skill portable (`skill/`) para Claude Code, Codex, Hermes, opencode y Antigravity.

---

## Inicio rápido

```bash
git clone https://github.com/AlPeFe/snapart.git
cd snapart
./install.sh
```

Comprueba qué modos tienes disponibles en tu máquina:

```bash
snapart doctor      # muestra herramientas detectadas (wget, chrome, single-file, snapview…)
snapart selftest    # prueba completa sin red (8/8) en un store temporal
```

Haz tus primeras capturas y ábrelas en el navegador:

```bash
snapart create https://example.com --depth 1             # 1 página + recursos (sin trackers)
snapart create https://example.com --depth 1 --compact   # optimiza JPEG/PNG pesados (hasta ~40% menos)
snapart create https://docs.example.com --depth 2        # página + menús principales (navegable offline)
snapart catalog --open                                   # abre el listado web de todos tus snaps
```

---

## Niveles de captura (`--depth`)

Elige cuánta parte de una web quieres guardar con `--depth`:

| Nivel | Comando | Qué guarda | Cuándo usarlo |
|---|---|---|---|
| **1 · Página actual** | `snapart create <url> --depth 1` | Solo la URL pedida + CSS, JS, fuentes e imágenes (incluyendo CDNs). Usa `single-file-cli` si está instalado (ejecuta JS), o `wget` automáticamente. | Artículos, fichas, listados puntuales (2–5 s). |
| **2 · Menús / navegación** | `snapart create <url> --depth 2` | La página inicial + sus enlaces de menú/navegación principales (`--max-pages 15` por defecto), reescritos para clicar entre ellos offline. | Webs grandes o catálogos donde quieres navegar por las secciones principales sin bajar el sitio entero. |
| **3 · Sitio completo** | `snapart create <url> --depth 3` | Rastreo recursivo hasta 3 saltos con tope de seguridad (`--max-mb 150` por defecto; `0` = sin límite). | Documentación técnica, blogs o sitios estáticos completos. |

También puedes **importar una carpeta que ya tengas en disco** sin tocar la red:

```bash
snapart create https://mi-sitio.example --from-dir ./carpeta --kind site --label "backup-docs"
```

---

## Sondeo, extracción offline y seguridad

Antes de capturar o al analizar snapshots existentes (especialmente desde agentes de IA):

```bash
snapart probe https://example.com --json             # detecta SSR vs SPA, WAF/403, <nav> y sitemap.xml
snapart create https://example.com --engine chromium # captura DOM con JS usando Chromium headless (sin Node)
snapart audit <ref>                                  # comprueba texto visible, SPA vacía, bloqueo o refs rotas
snapart md <ref> --max-chars 12000                   # extrae Markdown limpio offline (sin red)
snapart text <ref>                                   # extrae texto plano limpio offline
snapart links <ref> --internal --json                # extrae enlaces del snapshot
snapart diff <ref1> <ref2> --text                    # compara ficheros y texto entre dos snapshots
```

Seguridad integrada:
- **Protección SSRF**: `probe` y `create` solo aceptan `http://` / `https://` y bloquean destinos privados, loopback y metadatos cloud (`localhost`, `127.0.0.1`, `169.254.169.254`, RFC1918), incluidas redirecciones. Usa `--allow-private` solo para capturas locales/LAN intencionadas.
- **Sin persistencia de secretos**: `--header` y `--cookies` se validan (anti-CRLF) y nunca se escriben en `manifest.json`.
- **Contención de archivos y HTTP**: bloqueo de Zip Slip y symlinks fuera de `--from-dir`, límite de 32 MiB en `manifest.json`, y cabeceras `X-Content-Type-Options: nosniff`, `Referrer-Policy: no-referrer` y CSP estricta en el catálogo.

---

## Ver, servir y explorar tus snapshots

```bash
# Catálogo web de todo tu store (tabla por fecha, tamaño, ficheros, filtro y descarga .snap)
snapart catalog --open

# Servir un snapshot concreto por HTTP sin extraerlo (usa Go snapview si está compilado)
snapart serve <ref> --port 8790 --open

# Visor rápido en un puerto libre
snapart view <ref> --open

# Extraer a temporal y abrir en el navegador sin dejar ningún proceso corriendo
snapart open <ref>
```

> `<ref>` acepta el **ID completo**, un **prefijo** (`59bca868`), la **URL original** o la **ruta directa a un fichero `.snap`** suelto (incluso en otra máquina sin store).

---

## Verificar, copiar y mantener el store

```bash
snapart ls                              # listar todos tus snapshots
snapart show <ref>                      # ver manifest.json completo
snapart verify all                      # recomputar SHA-256, totales y estructura ZIP
snapart get <ref> ./salida              # extraer los ficheros (con protección Zip Slip)

snapart push /media/usb/snapstore       # espejar a disco externo / NAS (escritura atómica)
snapart push s3:mi-bucket/snapart       # o a cualquier remoto con rclone
snapart pull /media/usb/snapstore       # traer artefactos + refs y reconstruir índice

snapart sizes                           # espacio ocupado vs contenido sin comprimir
snapart gc --keep 5 --dry-run           # ver qué borraría conservando 5 versiones por URL
snapart rm <ref>                        # borrar un snapshot concreto y sus referencias
```

---

## Requisitos

Para leer, verificar, extraer y servir `.snap` **no necesitas instalar nada** aparte de Python 3.10+. Para capturar webs:

| Qué quieres hacer | Herramienta necesaria |
|---|---|
| Capturas `--depth 1/2/3` (estático / `wget`) | `wget` |
| Captura de 1 página con JavaScript (`--kind page`) | `single-file-cli` (`npm i -g single-file-cli`) + Chromium/Chrome |
| Servidor ultrarrápido en Go (`snapview`, opcional) | `go` 1.21+ (`./install.sh` lo compila automáticamente si está) |
| Sincronización con la nube (`push`/`pull` remoto) | `rclone` (opcional) |

---

## Uso desde agentes de IA (Skill portable)

`./install.sh` instala automáticamente la skill unificada ([skill/SKILL.md](skill/SKILL.md)) en los harnesses detectados (`~/.claude/skills`, `~/.codex/skills`, `~/.hermes/skills`, `~/.agents/skills`, `~/.config/opencode/skill`).

La skill incluye cuatro runners autocontenidos:
- `skill/scripts/snapart`: ejecuta el CLI completo y detecta `snapview` automáticamente.
- `skill/scripts/snapprobe`: sondeo rápido previo a la captura (SSR/SPA, WAF, `<nav>`, `sitemap.xml`).
- `skill/scripts/snapextract`: extracción offline sobre `.snap` (`md`, `text`, `links`, `audit`, `diff`).
- `skill/scripts/snapserve`: arranca el servidor HTTP directamente en Go (`snapview`) con fallback automático a Python (soporta tanto un artefacto concreto como `--catalog`).

---

## Dónde se guardan los snapshots y configuración

Por defecto, los `.snap` se guardan en el directorio estándar de datos de usuario de cada sistema operativo (con permisos `0700`/`0600` solo para tu usuario en Linux/macOS):

| SO | Store por defecto | `config.json` por defecto |
|---|---|---|
| **Linux** | `~/.local/share/snapart/store` (`$XDG_DATA_HOME/snapart/store`) | `~/.config/snapart/config.json` |
| **macOS** | `~/Library/Application Support/snapart/store` | `~/Library/Application Support/snapart/config.json` |
| **Windows** | `%LOCALAPPDATA%\snapart\store` | `%LOCALAPPDATA%\snapart\config.json` |

Prioridad: **`--store <ruta>` > variables de entorno > `config.json` > defecto del SO**.

```bash
snapart config                                  # muestra dónde guarda los snaps y config.json
snapart config --store ~/Documents/snapstore    # cambia el store por defecto (agnóstico al SO)
snapart --store ./mi-store ls                   # usa un store puntual sin tocar variables de entorno
```

| Ajuste | Variable de entorno | Clave en `config.json` |
|---|---|---|
| Directorio del store | `SNAPSTORE` | `store` |
| Binario de Chromium/Chrome | `SNAPART_CHROME`, `CHROME_PATH` | `chrome` |
| Binario de `single-file-cli` | `SNAPART_SINGLE_FILE` | `single_file` |
| Binario nativo Go (`snapview`) | `SNAPART_SNAPVIEW` | `snapview` |
| Ruta de `config.json` | `SNAPART_CONFIG` | — |

---

## Cómo funciona por dentro

1. **Formato `.snap` = ZIP (Deflate) + `manifest.json`**: al usar el directorio central del ZIP, servir cualquier fichero lee solo ese miembro sin descomprimir el paquete entero.
2. **ID por contenido (`content-v1`)**: el nombre `objects/ab/ab12….snap` es el SHA-256 de los ficheros y campos de contenido (sin fecha ni etiquetas), así que dos capturas iguales **deduplican** automáticamente y replicar entre máquinas es idempotente.
3. **Escritura atómica**: empaqueta en `tmp/` dentro del store, hace `fsync` y sustituye con `os.replace()`. Si se pierde `index.json`, `snapart reindex` lo reconstruye desde `objects/`.

### Rendimiento medido (sitio de 5,1 MB, 53 ficheros)

| Modo | Arranque | Memoria (RSS) | Notas |
|---|---:|---:|---|
| **`snapview` (Go)** — `serve` / `view` / `catalog` | **~5 ms** | **~10 MB** | HTTP/1.1 keep-alive, `ETag`/`304`, `gzip` sin descomprimir (`OpenRaw`) |
| **Python** — `view` | ~90 ms | ~23 MB | Fallback automático (`--python` para forzarlo) |
| **Python** — `serve` / `catalog` | ~100 ms | ~25 MB | Solo stdlib, funciona en Linux, macOS y Windows |
| **`open`** (sin servidor) | ~0,2 s | 0 tras abrir | Extrae a temporal y abre el navegador |

---

## Límites conocidos

- Las capturas con `wget` (`--depth 2/3` o `--depth 1` sin `single-file-cli`) no ejecutan JavaScript: para SPAs complejas usa `--kind page` (1 página con Chromium) o un archivador WARC.
- Los `.snap` no están cifrados ni firmados criptográficamente (`verify` garantiza integridad, no autenticidad).
- Compresión Deflate (ZIP estándar) para máxima compatibilidad universal.

## Documentación y estructura

| Documento / ruta | Contenido |
|---|---|
| [docs/USAGE.md](docs/USAGE.md) | Recetas prácticas (captura, contenedor Docker, proxy inverso, mantenimiento) |
| [docs/DESIGN.md](docs/DESIGN.md) | Decisiones de diseño, formato y alternativas descartadas |
| [go/README.md](go/README.md) | Compilación y detalles del servidor nativo `snapview` |
| [skill/SKILL.md](skill/SKILL.md) | Skill portable para harnesses de agentes |

```text
snapart/
├── snapart                  # CLI completo (Python 3 stdlib, un solo fichero)
├── go/
│   ├── main.go              # servidor nativo snapview (Go stdlib, sin dependencias)
│   ├── catalog.html         # interfaz web del catálogo (embebida en Go con go:embed)
│   └── fonts/               # tipografía autoalojada (Ark Pixel 12px + OpenMono .woff2)
├── skill/
│   ├── SKILL.md             # skill unificada: captura + servido rápido
│   └── scripts/             # runners portables (snapart y snapserve)
├── assets/
│   ├── logo.svg             # cabecera y emblema (línea ARC)
│   ├── promo.mp4            # vídeo promocional HD con voz ES (1280×720, H.264)
│   ├── promo-en.mp4         # vídeo promocional HD con voz EN (1280×720, H.264)
│   └── promo.gif            # vista previa animada para GitHub README
├── tests/                   # pruebas unitarias y de integración (stdlib)
├── docs/                    # DESIGN.md y USAGE.md
└── install.sh               # instalador sin dependencias
```

## Licencia

[MITNC-1.0](LICENSE)
