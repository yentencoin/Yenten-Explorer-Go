#!/usr/bin/env bash
# install-systemd.sh — install Yenten Explorer as a systemd service.
#
# Usage (root required):
#   sudo ./scripts/install-systemd.sh
#   sudo APP_USER=yenten-explorer DATA_DIR=/var/lib/yenten-explorer \
#        CONFIG=/etc/yenten-explorer/config.json ./scripts/install-systemd.sh
#
# What it does:
#   1) creates a system user (if missing);
#   2) copies the binary to /usr/local/bin;
#   3) prepares /etc/yenten-explorer/config.json (from the example, if missing);
#   4) installs and enables the unit file;
#   5) validates it and prints the status.
# ---
# install-systemd.sh — установить Yenten Explorer как systemd-сервис.
#
# Использование (нужен root):
#   sudo ./scripts/install-systemd.sh
#   sudo APP_USER=yenten-explorer DATA_DIR=/var/lib/yenten-explorer \
#        CONFIG=/etc/yenten-explorer/config.json ./scripts/install-systemd.sh
#
# Что делает:
#   1) создаёт системного пользователя (если нет);
#   2) копирует бинарник в /usr/local/bin;
#   3) готовит /etc/yenten-explorer/config.json (из примера, если нет);
#   4) копирует и включает unit-файл;
#   5) проверяет синтаксис и печатает статус.

source "$(dirname "${BASH_SOURCE[0]}")/common.sh"

case "${1:-}" in
  -h|--help) usage "${BASH_SOURCE[0]}"; exit 0 ;;
esac

[ "$(id -u)" -eq 0 ] || die "нужны права root (sudo)"

APP_USER="${APP_USER:-yenten-explorer}"
INSTALL_BIN="${INSTALL_BIN:-/usr/local/bin/yenten-explorer}"
INSTALL_CONFIG_DIR="${INSTALL_CONFIG_DIR:-/etc/yenten-explorer}"
INSTALL_CONFIG="${INSTALL_CONFIG_DIR}/config.json"
SERVICE_NAME="yenten-explorer"
UNIT_SRC="${ROOT_DIR}/deploy/systemd/${SERVICE_NAME}.service"
UNIT_DST="/etc/systemd/system/${SERVICE_NAME}.service"

require_bin
[ -f "${UNIT_SRC}" ] || die "unit-шаблон не найден: ${UNIT_SRC}"

# 1) пользователь.
if ! id -u "${APP_USER}" >/dev/null 2>&1; then
  log "создаю системного пользователя ${APP_USER}"
  useradd --system --home "${DATA_DIR}" --shell /usr/sbin/nologin "${APP_USER}" \
    || die "не удалось создать пользователя"
else
  ok "пользователь ${APP_USER} уже есть"
fi

# 2) бинарник.
log "устанавливаю бинарник в ${INSTALL_BIN}"
install -m 0755 "${BIN}" "${INSTALL_BIN}"

# 3) конфиг + каталог данных.
mkdir -p "${INSTALL_CONFIG_DIR}" "${DATA_DIR}"
if [ ! -f "${INSTALL_CONFIG}" ]; then
  log "создаю ${INSTALL_CONFIG} из примера"
  install -m 0640 "${ROOT_DIR}/deploy/config.example.json" "${INSTALL_CONFIG}"
  # Подставляем пути и секрет.
  SECRET="$(openssl rand -hex 32)"
  NEED_PY=0; command -v python3 >/dev/null 2>&1 && NEED_PY=1
  if [ "${NEED_PY}" -eq 1 ]; then
    python3 - "${INSTALL_CONFIG}" "${DATA_DIR}" "${SECRET}" <<'PY'
import json, sys
cfg_path, data_dir, secret = sys.argv[1:4]
cfg = json.load(open(cfg_path))
cfg["data_dir"] = data_dir
cfg["blocks_dir"] = data_dir.rstrip("/") + "/blocks"
cfg["http"]["captcha_secret"] = secret
json.dump(cfg, open(cfg_path, "w"), indent=2)
PY
  else
    warn "python3 не найден — ОБЯЗАТЕЛЬНО отредактируйте ${INSTALL_CONFIG} (data_dir, captcha_secret)"
  fi
else
  ok "конфиг уже существует: ${INSTALL_CONFIG} (не перезаписываю)"
fi
chown -R "${APP_USER}:${APP_USER}" "${DATA_DIR}" 2>/dev/null || true

# 4) unit.
log "устанавливаю unit: ${UNIT_DST}"
install -m 0644 "${UNIT_SRC}" "${UNIT_DST}"
systemctl daemon-reload

# 5) проверка и запуск.
systemd-analyze verify "${UNIT_DST}" 2>/dev/null && ok "unit прошёл проверку"
systemctl enable --now "${SERVICE_NAME}" || die "не удалось запустить сервис"
sleep 2
systemctl --no-pager status "${SERVICE_NAME}" | head -n 20 || true

echo
ok "установлено. Логи: journalctl -u ${SERVICE_NAME} -f"
echo "Не забудьте: sudo -u ${APP_USER} ${INSTALL_BIN} -bootstrap <archive.7z> -blocks-dir ${DATA_DIR}/blocks"
