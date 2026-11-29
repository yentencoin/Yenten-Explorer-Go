#!/usr/bin/env bash
# init-config.sh — create config.json from the example, with paths and a secret.
#
# Usage:
#   ./scripts/init-config.sh                       # interactive/defaults
#   ./scripts/init-config.sh --bind 0.0.0.0:8080   # set the bind address
#   ./scripts/init-config.sh --mode p2p --peers 1.2.3.4:9981,5.6.7.8:9981
#   ./scripts/init-config.sh --force               # overwrite an existing config
#
# Creates ${CONFIG} (default ./config.json) from deploy/config.example.json,
# fills in data_dir/blocks_dir and generates a strong captcha_secret.
# ---
# init-config.sh — создать config.json из примера с настройкой путей и секрета.
#
# Использование:
#   ./scripts/init-config.sh                       # интерактивно/с дефолтами
#   ./scripts/init-config.sh --bind 0.0.0.0:8080   # задать bind-адрес
#   ./scripts/init-config.sh --mode p2p --peers 1.2.3.4:9981,5.6.7.8:9981
#   ./scripts/init-config.sh --force               # перезаписать существующий конфиг
#
# Создаёт ${CONFIG} (по умолчанию ./config.json) на основе deploy/config.example.json,
# подставляет data_dir/blocks_dir и генерирует стойкий captcha_secret.

source "$(dirname "${BASH_SOURCE[0]}")/common.sh"

BIND="127.0.0.1:8080"
MODE="archive"
PEERS=""
FORCE=0

while [ $# -gt 0 ]; do
  case "$1" in
    --bind)  BIND="$2"; shift 2 ;;
    --mode)  MODE="$2"; shift 2 ;;
    --peers) PEERS="$2"; shift 2 ;;
    --force) FORCE=1; shift ;;
    -h|--help) usage "${BASH_SOURCE[0]}"; exit 0 ;;
    *) die "неизвестный аргумент: $1" ;;
  esac
done

case "${MODE}" in archive|p2p|rpc) ;; *) die "mode должен быть archive|p2p|rpc" ;; esac

if [ -f "${CONFIG}" ] && [ "${FORCE}" -ne 1 ]; then
  die "конфиг уже существует: ${CONFIG} (используйте --force для перезаписи)"
fi

SRC="${ROOT_DIR}/deploy/config.example.json"
[ -f "${SRC}" ] || die "не найден шаблон: ${SRC}"

need openssl
SECRET="$(openssl rand -hex 32)"
mkdir -p "${DATA_DIR}" "${DATA_DIR}/blocks"

# Простая подстановка через python3 (надёжный JSON).
need python3
python3 - "$SRC" "$CONFIG" "$DATA_DIR" "$BIND" "$MODE" "$PEERS" "$SECRET" <<'PY'
import json, sys
src, dst, data_dir, bind, mode, peers, secret = sys.argv[1:8]
with open(src) as f:
    cfg = json.load(f)
cfg["data_dir"] = data_dir
cfg["blocks_dir"] = data_dir.rstrip("/") + "/blocks"
cfg["source_mode"] = mode
cfg.setdefault("http", {})
cfg["http"]["bind_addr"] = bind
cfg["http"]["captcha_secret"] = secret
if peers:
    cfg.setdefault("p2p", {})
    cfg["p2p"]["peers"] = [p.strip() for p in peers.split(",") if p.strip()]
with open(dst, "w") as f:
    json.dump(cfg, f, indent=2)
    f.write("\n")
print(dst)
PY

chmod 0640 "${CONFIG}" 2>/dev/null || true
ok "создан конфиг: ${CONFIG} (mode=${MODE}, bind=${BIND})"
log "data_dir: ${DATA_DIR}"
log "captcha_secret сгенерирован (храните конфиг в тайне)"
