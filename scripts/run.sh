#!/usr/bin/env bash
# run.sh — run Yenten Explorer in the foreground (debugging/first run).
#
# Usage:
#   ./scripts/run.sh                       # run with $CONFIG
#   CONFIG=/etc/yenten-explorer/config.json ./scripts/run.sh
#   LOG_LEVEL=debug ./scripts/run.sh
#
# For production use systemd (see scripts/install-systemd.sh) or
# scripts/start.sh (background run with a PID file).
# ---
# run.sh — запуск Yenten Explorer на переднем плане (для отладки/первого запуска).
#
# Использование:
#   ./scripts/run.sh                       # запуск с $CONFIG
#   CONFIG=/etc/yenten-explorer/config.json ./scripts/run.sh
#   LOG_LEVEL=debug ./scripts/run.sh
#
# Для продакшена используйте systemd (см. scripts/install-systemd.sh) или
# scripts/start.sh (фоновый запуск с PID-файлом).

source "$(dirname "${BASH_SOURCE[0]}")/common.sh"

case "${1:-}" in
  -h|--help) usage "${BASH_SOURCE[0]}"; exit 0 ;;
esac

require_bin
require_config

log "запуск: ${BIN} -config ${CONFIG} (log_level=${LOG_LEVEL})"
log "Ctrl+C для остановки (graceful shutdown)"
exec "${BIN}" -config "${CONFIG}"
