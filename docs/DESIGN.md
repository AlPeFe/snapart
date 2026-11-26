# Diseño

Documento corto de las decisiones que sostienen el artefacto. Si vas a tocar el código,
esto es lo que no conviene romper.

## 1. El artefacto es un ZIP, no un tar

| opción | acceso aleatorio | compresión | inspeccionable |
|---|---|---|---|
| `tar.gz` / `.tar.zst` | ✗ (secuencial) | mejor (~15% más) | con `tar -t` |
| **ZIP** | **✓ (directorio central)** | deflate | con `unzip -l` |
| directorio suelto | ✓ | ninguna | trivial |

El requisito era *levantar rápido*. Con tar habría que descomprimir 17 MB antes de servir
la primera página; con ZIP se lee únicamente el miembro pedido. El 15% de ratio que se
pierde se compensa con la latencia y con que el formato lo entiende cualquier sistema sin
dependencias.

El manifest (`manifest.json`) viaja **dentro** del archivo: un `.snap` suelto se puede
listar, verificar y servir en otra máquina sin store y sin índice.

## 2. El id es el hash del contenido

```
id = sha256( json({schema, kind, url, entry, files_count, total_bytes})
             + para cada fichero ordenado: "ruta\0sha256\n" )
```

Lo que entra y lo que no:

| entra | no entra | por qué |
|---|---|---|
| schema, kind, url, entry | `created`, `source`, `tags`, `label` | el id describe **qué** es, no **cuándo** se capturó |
| files_count, total_bytes | `packed_bytes`, `pack_sha256` | métricas del empaquetado, no del contenido |
| (ruta, sha256) de cada fichero | | es el contenido propiamente dicho |

Consecuencias:

- **dedupe**: volver a empaquetar lo mismo no crea un objeto nuevo.
- **réplica sin merges**: el nombre del fichero es su hash; copiar es idempotente y dos
  réplicas nunca divergen en el contenido de un id.
- **verificación barata**: `verify` recalcula el id y los hashes; si algo cambió, se ve.

Contrapartida asumida: si el origen cambia (por ejemplo, un HTML con un timestamp
interno), el id cambia aunque "visualmente" sea la misma página. Es correcto: el
contenido es distinto.

`ID_ALGO` (`content-v1`) está en el manifest para poder cambiar el algoritmo en el futuro
sin que `verify` confunda "formato antiguo" con "corrupto".

## 3. Escritura atómica

```
tmp/<id>.<rand>.part   →   write   →   flush   →   fsync   →   os.replace()   →   objects/ab/<id>.snap
```

- `tmp/` vive **dentro** del store: `os.replace` solo es atómico en el mismo filesystem.
- `os.replace` sustituye el nombre de forma atómica: un lector ve el artefacto completo o
  no lo ve. Un `kill -9` a mitad deja un `.part` huérfano, nunca un objeto con nombre
  válido y contenido parcial.
- El índice se reescribe con el mismo patrón (tmp + replace) bajo `flock`.
- El índice es **derivado**: `reindex` lo reconstruye escaneando `objects/`. Perderlo no
  pierde artefactos.

Como el id es el nombre, un objeto existente no se sobrescribe nunca: si el id ya está,
el contenido es el mismo por definición.

## 4. Referencias

```
refs/<url-slug>/latest.id      # el id más reciente de esa URL
refs/<url-slug>/<timestamp>.id # histórico
```

Son una comodidad, no la fuente de verdad. `resolve()` acepta además id, prefijo de id y
ruta directa a un `.snap`, y en ese último caso **no toca el store**.

## 5. Servidor

Un `ThreadingHTTPServer` con el ZIP abierto en memoria (directorio central) y un lock. El
`ZipFile` se reabre solo si cambia el `mtime` del fichero, así que servir es:

```
resolver ruta → leer miembro del zip → devolver bytes con su Content-Type
```

Reglas de resolución:

1. ruta exacta;
2. `<ruta>/index.html`;
3. `<ruta>` sin extensión → `<ruta>.html` (lo que produce `wget --adjust-extension`);
4. solo la **raíz** cae a `manifest.entry` (un artefacto importado puede no tener
   `index.html`);
5. cualquier otra cosa → **404**.

El punto 4 acotado a la raíz es deliberado: si cualquier ruta inexistente devolviera la
entry, un `<img>` roto devolvería HTML con 200 y el fallo sería invisible.

## 6. Alternativas descartadas

- **SQLite como índice**: más rápido con miles de artefactos, pero añade un fichero
  binario que hay que respaldar en orden. `index.json` + `reindex` es suficiente y
  trivial de reconstruir.
- **Content-addressable con dedupe a nivel de fichero** (estilo git: blobs sueltos +
  árboles): dedupe mucho mejor entre versiones de un sitio, pero multiplica la
  complejidad. Una captura de sitio ya se comprime a ~30%; se puede añadir después.
- **Registro tipo OCI**: interesante si algún día hace falta `pull` autenticado y capas.
  Hoy un `rclone copy` cubre el caso.
- **firmar artefactos** (sigstore/minisign): pendiente; hoy la integridad se comprueba
  con `verify`, no hay autenticidad.

## 7. Formato y memoria (medido)

Un `.snap` es un ZIP con deflate (método 8) y un `manifest.json` dentro: legible por
`unzip -l`, 7-Zip o el explorador de Windows.

El visor nunca carga el artefacto completo. `zipfile` lee el directorio central (unos KB)
y descomprime **solo el miembro pedido**, así que el RSS no depende del tamaño del
artefacto:

| artefacto | RSS del servidor |
|---|---|
| página de 529 KB | 22,9 MB |
| sitio de 5,1 MB (53 ficheros) | 23,0 MB |

Reparto: ~14 MB el intérprete, ~6 MB stdlib, resto del proceso. El reparto se midió
moviendo los imports caros (`urllib.request`, `subprocess`, `shutil`, `hashlib`,
`tempfile`, `webbrowser`, `platform`, `secrets`, `mimetypes`) a imports locales: eso
bajó `view` de 26,6 MB / 102 ms a 22,9 MB / 85 ms. Por debajo de ~15 MB haría falta un
binario nativo.

## 8. Dos implementaciones, un formato

El formato es el contrato, no el código. `snapview` (Go, `go/main.go`) implementa el mismo
visor sobre los mismos `.snap`, con las mismas reglas de ruta y el mismo `/__snapart`.
No comparten código; comparten especificación. La prueba es que la verificación cruzada
da los mismos bytes y los mismos códigos en ambos.

| | Go | Python |
|---|---|---|
| arranque | 5,1 ms | 93 ms |
| RSS (sitio 5,1 MB) | 9,7 MB | 25,2 MB |
| latencia (617 KB) | 0,93 ms | 1,00 ms |
| instalado | 6,9 MB estático | 48 KB + intérprete |

`snapart view` delega en `snapview` si está en el `PATH`; `--python` fuerza el de Python.
Mantener los dos cuesta ~250 líneas de Go y evita que el proyecto dependa de un
intérprete o de un binario: el que funcione en cada sitio.

## 9. Lo que NO hace

- No ejecuta JavaScript en modo `site` (wget no lo hace): las SPA salen vacías.
- No sustituye a un archivo WARC cuando hace falta *replay* con URLs reescritas.
- No cifra: si el artefacto sale del host, se lee entero.
