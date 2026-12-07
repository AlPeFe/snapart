# snapview (Go)

El mismo visor, en un binario estático: **mismo formato `.snap`, misma semántica de
rutas**, pero arranca en milisegundos y ocupa la mitad de memoria.

```
snapview <id|prefijo|fichero.snap|url> [--port 0] [--bind 127.0.0.1] [--serve] [--open] [--quiet]
```

- Lee `manifest.json` del propio ZIP y sirve el miembro pedido sin extraerlo.
- **Cero descompresión con `gzip`**: cuando el cliente envía `Accept-Encoding: gzip` y el
  miembro está en Deflate, envuelve el stream crudo (`OpenRaw`) en cabecera+tráiler gzip
  (18 B) sin descomprimir en CPU.
- **`ETag` / `304 Not Modified`**: usa el `sha256` del `manifest.json` de cada fichero.
- **`--serve`**: activa el modo servidor completo (listado HTML escapado en 404/raíz y log
  de peticiones); usado automáticamente por `snapart serve` y `skill/scripts/snapserve`.
- Cierre ordenado ante `SIGINT`/`SIGTERM`.
- Respeta `SNAPSTORE`, `SNAPART_CONFIG` y `config.json` (`{"store": "…"}`), igual que el CLI
  en Python.
- Resuelve referencias: id completo, prefijo, ruta a un `.snap` o la URL original (con ruta).
- Mismas reglas de ruta: exacta → `+"/index.html"` → `+.html` → la raíz cae a `entry` →
  **404** (HTML en `--serve`, texto plano por defecto).
- `/__snapart`, `/__snapart/manifest.json` y `/manifest.json` devuelven el manifest en JSON.
- `--open` lanza el navegador del sistema (xdg-open / open / rundll32).

## Compilar

```bash
cd go
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o snapview .
install -m 0755 snapview ~/.local/bin/snapview
```

Sin dependencias externas (solo biblioteca estándar), así que compila sin red.
`CGO_ENABLED=0` produce un binario estático que corre en cualquier Linux x86-64 con la
misma arquitectura; para otra, compila allí.

## Por qué existe

Las dos implementaciones son intercambiables por diseño: el formato es el contrato.
Tanto `snapart view` como `snapart serve` (y `skill/scripts/snapserve`) delegan en `snapview`
si lo encuentran en el `PATH` o `SNAPART_SNAPVIEW`, y si no usan Python (`--python` fuerza Python).

| | Go | Python |
|---|---|---|
| arranque | **5,1 ms** | 93 ms |
| RSS sirviendo un sitio de 5,1 MB | **9,7 MB** | 25,2 MB |
| latencia por petición (HTML de 617 KB) | 0,93 ms | 1,00 ms |
| tamaño instalado | 6,9 MB (binario estático) | 48 KB + intérprete |

## Límites

- Un artefacto por proceso, igual que el de Python.
- `net/http` sin TLS: pensado para 127.0.0.1 o para ir detrás de un proxy.
- El binario incluye el runtime de Go: 6,9 MB no se reducen más sin renunciar a
  `net/http` o comprimirlo con UPX.
