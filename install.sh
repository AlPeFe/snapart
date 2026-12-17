#!/bin/sh
# snapart installer — sin dependencias, sin rutas mágicas.
#
#   ./install.sh                          # CLI a ~/.local/bin + skill a los harness detectados
#   ./install.sh --bin /usr/local/bin     # dónde poner el ejecutable
#   ./install.sh --skills-dir ~/.claude/skills
#   ./install.sh --no-skill               # sólo el CLI
set -eu

SRC=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
BIN_DIR="${BIN_DIR:-$HOME/.local/bin}"
SKILL_DIRS="${SKILL_DIRS:-}"
NL='
'
DO_SKILL=1

while [ $# -gt 0 ]; do
  case "$1" in
    --bin)        BIN_DIR="$2"; shift 2 ;;
    --skills-dir) SKILL_DIRS="${SKILL_DIRS:+$SKILL_DIRS$NL}$2"; shift 2 ;;
    --no-skill)   DO_SKILL=0; shift ;;
    -h|--help)    sed -n '2,9p' "$0"; exit 0 ;;
    *) echo "opción desconocida: $1" >&2; exit 2 ;;
  esac
done

command -v python3 >/dev/null 2>&1 || { echo "falta python3 (3.10+)" >&2; exit 1; }
PYV=$(python3 -c 'import sys; print("%d.%d" % sys.version_info[:2])')
echo "python $PYV"

mkdir -p "$BIN_DIR"
install -m 0755 "$SRC/snapart" "$BIN_DIR/snapart"
echo "✓ CLI        $BIN_DIR/snapart"

DATA_DIR="${XDG_DATA_HOME:-$HOME/.local/share}/snapart"
if [ -f "$SRC/go/catalog.html" ]; then
  mkdir -p "$DATA_DIR"
  cp "$SRC/go/catalog.html" "$DATA_DIR/catalog.html"
  echo "✓ catálogo   $DATA_DIR/catalog.html"
fi
if [ -d "$SRC/go/fonts" ]; then
  mkdir -p "$DATA_DIR/fonts"
  cp "$SRC/go/fonts/"*.woff2 "$DATA_DIR/fonts/"
  echo "✓ fuentes    $DATA_DIR/fonts"
fi

if [ "$DO_SKILL" = 1 ]; then
  if [ -z "$SKILL_DIRS" ]; then
    for cand in "$HOME/.claude/skills" "$HOME/.codex/skills" "$HOME/.hermes/skills" \
                "$HOME/.agents/skills" "$HOME/.config/opencode/skill" "$HOME/.config/agents/skills"; do
      [ -d "$cand" ] && SKILL_DIRS="${SKILL_DIRS:+$SKILL_DIRS$NL}$cand"
    done
  fi
  if [ -z "$SKILL_DIRS" ]; then
    echo "· no detecté ningún directorio de skills: copia a mano"
    echo "    cp -r \"$SRC/skill\" <tu-harness>/skills/snapart"
  else
    OLD_IFS=$IFS
    IFS=$NL
    for d in $SKILL_DIRS; do
      [ -n "$d" ] || continue
      mkdir -p "$d/snapart/scripts"
      cp "$SRC/skill/SKILL.md" "$d/snapart/SKILL.md"
      for sc in snapart snapserve snapprobe snapextract; do
        if [ -f "$SRC/skill/scripts/$sc" ]; then
          cp "$SRC/skill/scripts/$sc" "$d/snapart/scripts/$sc"
          chmod 0755 "$d/snapart/scripts/$sc"
        fi
      done
      echo "✓ skill      $d/snapart/SKILL.md (+ scripts/snapart, snapserve, snapprobe, snapextract)"
    done
    IFS=$OLD_IFS
  fi
fi

# visor nativo opcional (Go): misma semántica, arranque de milisegundos
if [ -d "$SRC/go" ]; then
  if command -v go >/dev/null 2>&1; then
    if (cd "$SRC/go" && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o "$BIN_DIR/snapview" .); then
      echo "✓ snapview   $BIN_DIR/snapview ($(du -h "$BIN_DIR/snapview" | cut -f1), Go estático)"
    else
      echo "· no pude compilar snapview; 'snapart view' usará Python"
    fi
  else
    echo "· sin Go: 'snapart view' usará el servidor en Python (~90 ms)"
  fi
fi

if ! command -v snapart >/dev/null 2>&1; then
  case ":$PATH:" in
    *":$BIN_DIR:"*) ;;
    *) echo "· añade $BIN_DIR al PATH para invocarlo como 'snapart'" ;;
  esac
fi

echo
echo "siguiente paso:  snapart doctor && snapart selftest"
