# snapart

Convierte una página o un sitio web en **un único fichero** (`.snap`) que se puede
guardar, mover, verificar y servir después sin conexión y sin extraerlo a disco.

Sin dependencias: un solo script Python (stdlib). Funciona en Linux, macOS y Windows,
desde la terminal, desde CI o desde cualquier agente/harness que sepa ejecutar comandos.

```bash
snapart create https://example.com/article --depth 1   # 1 página + recursos
snapart create https://example.com/ --depth 2          # página + navegación/menús (hasta 15 págs)
snapart create https://docs.example.com --depth 3      # sitio completo (tope 150 MB por defecto)
snapart ls
snapart serve 2f9879                                   # http://127.0.0.1:8790
```

## Instalación

```bash
./install.sh                        # CLI en ~/.local/bin + skill en los harness detectados
./install.sh --bin /usr/local/bin --skills-dir ~/.claude/skills
```

Requisitos por modo:

| modo | necesita |
|---|---|
| `--kind page` (1 fichero) | `single-file-cli` (npm) + un Chromium/Chrome |
| `--kind site` (crawl) | `wget` |
| destinos remotos (`push`/`pull`) | `rclone` (opcional) |

```bash
npm i -g single-file-cli
snapart doctor          # dice qué hay y qué modo está disponible
snapart selftest        # prueba completa sin red: 8/8
```

## Las tres ideas

**1. El artefacto es un ZIP con `manifest.json` dentro.**
No un tar.gz: el directorio central del ZIP permite leer un fichero concreto sin
descomprimir ni extraer el paquete. Servir es abrir el índice y devolver bytes.

**2. El id es el hash del CONTENIDO.**
`sha256(schema, kind, url, entry, files_count, total_bytes + (ruta, sha256) de cada fichero)`.
Fuera `created`, `source` y métricas de empaquetado: dos capturas idénticas dan el mismo
id, así que hay dedupe y la fecha no invalida un artefacto. El id es la dirección:
`objects/ab/ab12….snap`.

**3. Escritura atómica.**
Se empaqueta en `tmp/` (dentro del store), `fsync`, y `os.replace()` al destino final.
`os.replace` es atómico en el mismo sistema de ficheros: o no existe el artefacto, o está
completo. El `index.json` se reescribe igual, bajo `flock`.

## Comandos

| comando | qué hace |
|---|---|
| `create <url> [--depth 1\|2\|3] [--max-pages N] [--max-mb M]` | captura por nivel (1=página, 2=menús, 3=completo) |
| `create <url> [--kind page\|site] [--level N] [--tag t] [--label s]` | captura avanzada / manual |
| `create <url> --from-dir <dir>` | empaqueta algo ya descargado (import) |
| `ls [--url U] [--json] [--limit N]` | catálogo |
| `show <ref>` | manifest completo |
| `view <ref> [--port 0] [--open]` | servidor mínimo para mirar ya (arranque ~85 ms, 23 MB) |
| `catalog [--port 8790] [--open]` | catálogo visual multi-artefacto (selector de orbes Frutiger Aero) |
| `serve <ref> [--port 8790] [--bind 0.0.0.0]` | servidor completo para exponer en red |
| `open <ref> [--serve]` | extrae a un temporal y abre el navegador; el proceso muere |
| `get <ref> <dir>` | extrae |
| `verify <ref>\|all` | recomputa hashes e id |
| `push <ruta\|remoto:ruta>` | espeja el store (rclone si es remoto) |
| `pull <ruta\|remoto:ruta>` | trae artefactos |
| `reindex` | reconstruye `index.json` escaneando objetos |
| `gc [--keep N] [--dry-run]` | borra objetos sin referencia |
| `sizes` | cuánto ocupa |
| `doctor` | qué herramientas hay y qué modos funcionan |
| `selftest` | prueba de extremo a extremo sin red |

`<ref>` acepta id completo, prefijo (`2f9879`), ruta a un `.snap`, o la URL original.

## Configuración

Prioridad: **entorno > config.json > autodetección**.

| ajuste | variable | clave en config |
|---|---|---|
| directorio del store | `SNAPSTORE` | `store` |
| binario de Chromium | `SNAPART_CHROME`, `CHROME_PATH` | `chrome` |
| binario de single-file | `SNAPART_SINGLE_FILE` | `single_file` |
| fichero de config | `SNAPART_CONFIG` | — |

`config.json` en `$XDG_CONFIG_HOME/snapart/config.json` (Linux),
`~/Library/Application Support/snapart/config.json` (macOS),
`%LOCALAPPDATA%\snapart\config.json` (Windows).

```json
{"store": "/srv/artifacts", "chrome": "/usr/bin/chromium"}
```

## Modelo del store

```
<store>/
├── objects/ab/ab12…snap         # el artefacto (inmutable, nombre = id)
├── refs/<url-slug>/latest.id    # qué id es "lo último" de esa URL
├── refs/<url-slug>/<fecha>.id   # histórico de ids
├── index.json                   # catálogo (regenerable)
├── tmp/                         # escrituras en curso (mismo filesystem)
└── .lock
```

`manifest.json` viaja dentro del artefacto, así que un `.snap` suelto es autodescriptivo:
`show`, `verify` y `serve` funcionan sobre él sin store ni índice. Y como los objetos son
inmutables y su nombre es su hash, replicarlos es un `copy` idempotente: no hay merges,
ni versiones a medias, ni un objeto que pise a otro. Si se pierde `index.json`,
`snapart reindex` lo reconstruye desde los objetos.

## Servir y ver

```bash
snapart open <ref>                               # extrae y abre el navegador (sin proceso residente)
snapart view <ref> --open                        # servidor mínimo, arranque ~85 ms
snapart serve <ref> --bind 0.0.0.0 --port 8790   # servidor completo, para red
```

Es un proceso normal: se puede poner detrás de un proxy inverso, en un contenedor
(`FROM python:3-slim` + el script + el store) o en una unidad de systemd.

### Formato y coste medidos

El `.snap` es un **ZIP con deflate** (método 8) y un `manifest.json` dentro: lo abre
cualquier `unzip`/7-Zip. El artefacto **no se carga en memoria**: se lee solo el miembro
pedido, así que un sitio de 5,1 MB ocupa lo mismo que una página de 529 KB.

| modo | arranque | RSS | por petición |
|---|---|---|---|
| `view` con **snapview** (Go) | **5,1 ms** | **9,7 MB** | 0,93 ms |
| `view` (Python) | 93 ms | 25,2 MB | 1,00 ms |
| `serve` (Python, LAN) | 104 ms | 25,8 MB | 3,9 ms |
| `open` (extrae y sale) | 0,22 s | 26 MB pico, después 0 | — |

De los ~25 MB del modo Python, ~14 MB son el intérprete y ~6 MB la stdlib; el artefacto
aporta 0. El servidor en Go (`go/`, binario `snapview`) sirve el mismo formato con HTTP/1.1
keep-alive, `ETag`/`304` y `gzip` directo sin descomprimir el Deflate del ZIP: si `snapview`
está en el `PATH` (o en `SNAPART_SNAPVIEW`), tanto `snapart view` como `snapart serve`
delegan en él automáticamente (`--python` fuerza el servidor en Python). Binario estático
de ~7 MB, sin dependencias.

## Límites

- Compresión deflate (ZIP). Un archivo frío puede añadir zstd por fuera.
- `--kind site` no ejecuta JavaScript: las SPA salen vacías (usar un crawler WARC).
- Sin cifrado ni firma: lo que sale del host se puede leer tal cual.

## Documentación

| documento | contenido |
|---|---|
| [docs/USAGE.md](docs/USAGE.md) | recetas: capturar, servir, mover, contenedor, uso desde agentes |
| [docs/DESIGN.md](docs/DESIGN.md) | por qué ZIP, por qué el id es el contenido, atomicidad, alternativas descartadas |
| [skill/SKILL.md](skill/SKILL.md) | la skill portable que leen los harnesses |

## Instalación desde el repositorio

```bash
git clone git@github.com:<usuario>/snapart.git
cd snapart && ./install.sh
snapart doctor && snapart selftest
```

## Estructura del repo

```
snapart/
├── snapart                  # el CLI completo (un fichero, stdlib, ejecutable)
├── skill/
│   ├── SKILL.md             # skill portable unificada: captura + servido rápido
│   └── scripts/
│       ├── snapart          # runner del CLI (repo o PATH) + detecta snapview
│       └── snapserve        # runner directo de servido rápido (Go snapview o Python)
├── go/                      # visor nativo (snapview): ~5 ms y ~10 MB
│   ├── main.go
│   └── README.md
├── docs/
│   ├── DESIGN.md            # decisiones y límites
│   └── USAGE.md             # recetas de uso
├── install.sh               # instalador sin dependencias
├── LICENSE                  # MIT
└── README.md
```

La skill es autocontenida en lo que puede serlo: si el harness copia sólo `skill/`, su
`scripts/snapart` delega en el `snapart` del PATH; si el repo está clonado, usa el CLI
del propio repo. Nunca hay dos copias del código que puedan divergir.
