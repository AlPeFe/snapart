# Uso

Recetas concretas, de menos a más. Todo es el mismo binario; no hay modos ocultos.

## 0. Comprobar que el host puede

```bash
snapart doctor
snapart selftest     # 8/8 y no requiere red
```

`doctor` distingue los dos modos: **page** necesita `single-file-cli` + un Chromium;
**site** solo necesita `wget`. Si falta algo, se arregla con variables de entorno o con
`config.json` (ver más abajo), no tocando código.

## 1. Archivar una página y volver a verla

```bash
snapart create https://example.com/articulo
# ✓ 2f987958ea8f  page  529.3 KB (sin comprimir 1.3 MB)  4 ficheros
#   https://example.com/articulo -> <store>/objects/2f/2f98….snap

snapart serve 2f9879            # http://127.0.0.1:8790
snapart open 2f9879             # igual, pero abre el navegador
```

El resultado es **un HTML autocontenido**: se puede abrir con doble clic, mandarlo por
correo o meterlo en una carpeta, sin servidor y sin red.

## 2. Archivar un sitio entero

```bash
snapart create https://docs.example.com --kind site --level 2
snapart serve <id>
```

`--level` son **saltos de enlace**, no segmentos de URL: `1` = la portada y lo que
enlaza; `2` = un salto más. Empieza por `1` y sube.

Aviso: `wget` no ejecuta JavaScript. Si la web es una SPA, el artefacto saldrá vacío —
para eso hace falta un crawler WARC (Browsertrix, ArchiveBox).

## 3. Archivar algo que ya tienes en disco

```bash
snapart create https://example.com/pagina --from-dir ./descarga --kind page
```

No hay red ni navegador: solo empaqueta, calcula el id y registra. Útil para importar
capturas hechas con otras herramientas.

## 4. Mover artefactos entre máquinas

```bash
# origen
snapart push /media/usb/snapstore          # o un remoto rclone: s3:bucket/artefactos
# destino
snapart pull /media/usb/snapstore
snapart verify all
```

O llevar **un solo artefacto**:

```bash
scp <store>/objects/2f/2f98….snap otra-maquina:
snapart show  2f98….snap     # funciona sin store
snapart serve 2f98….snap
snapart verify 2f98….snap
```

## 5. Servirlo para otros (LAN, contenedor, proxy)

```bash
snapart serve <id> --bind 0.0.0.0 --port 8790
```

Detrás de un proxy inverso (nginx, Caddy, cloudflared) no hay nada especial: es HTTP
normal. En contenedor:

```dockerfile
FROM python:3-slim
COPY snapart /usr/local/bin/snapart
COPY store/ /srv/snapstore
ENV SNAPSTORE=/srv/snapstore
EXPOSE 8790
ENTRYPOINT ["snapart", "serve", "2f9879", "--bind", "0.0.0.0", "--port", "8790"]
```

Si se levanta en cada arranque, el `ENTRYPOINT` con el id fijo es suficiente; el
contenedor no necesita red ni volumen de escritura.

## 6. Desde un agente o un pipeline

El caso de uso real: el agente no guarda URLs en un informe, guarda el **artefacto**.

```bash
ID=$(snapart create "$URL" --label "informe-2026-11" | head -1 | awk '{print $2}')
snapart verify "$ID"
snapart push s3:mi-bucket/snapart
echo "artefacto $ID"
```

Como el id es el hash del contenido, dos agentes que capturen la misma página sin cambios
producen el mismo id: el `push` es idempotente y no hay carrera. Y si el id existe, no se
reescribe.

Para un harness con skills (Claude Code, Codex, opencode, Hermes):

```bash
cp -r skill ~/.claude/skills/snapart    # o el directorio que use tu harness
```

La skill explica al modelo cuándo usarlo, los comandos y las trampas; no depende del
harness.

## 7. Mantenimiento

```bash
snapart sizes                       # cuánto ocupa contenido vs comprimido
snapart gc --keep 5 --dry-run        # qué se borraría conservando 5 versiones por URL
snapart gc --keep 5
snapart reindex                      # reconstruir el catálogo
```

`gc` solo borra objetos que no aparecen en el índice. Si el índice se corrompe, `reindex`
lo reconstruye desde `objects/` y `gc` vuelve a ser seguro.

## 8. Configuración por máquina

```bash
# variable de entorno (lo más rápido)
export SNAPART_CHROME=/usr/bin/chromium
export SNAPSTORE=/srv/artefactos

# o config.json, en la ruta estándar de cada SO
mkdir -p ~/.config/snapart && cat > ~/.config/snapart/config.json <<'JSON'
{"store": "/srv/artefactos", "chrome": "/usr/bin/chromium"}
JSON
```

Prioridad: **entorno > `config.json` > autodetección**.

En un servidor sin navegador, `modo page` no funcionará y `doctor` lo dirá; `modo site`
seguirá funcionando si hay `wget`.

## 9. Problemas típicos

| síntoma | causa | arreglo |
|---|---|---|
| `no encuentro single-file-cli` | falta el paquete npm | `npm i -g single-file-cli` o `SNAPART_SINGLE_FILE` |
| captura vacía en un servicio (systemd, cron) | `single-file` no encuentra `node` | wrapper que exporte `PATH`, o `npx` en `SNAPART_SINGLE_FILE` |
| `no encuentro un Chromium` | no hay navegador instalado | `SNAPART_CHROME` o instalar chromium |
| `ls` muestra `0 B` tras un `pull` | índice sin tamaños | `snapart reindex` |
| `id ambiguo` | el prefijo coincide con varios | usar más caracteres o el id completo |
| una página sale sin imágenes | la web las carga por JS | modo `page` (single-file sí ejecuta JS) en vez de `site` |
