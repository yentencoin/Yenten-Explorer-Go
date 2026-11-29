#!/usr/bin/env bash
# start.sh — start Yenten Explorer in the background with a PID file and log.
#
# Usage:
#   ./scripts/start.sh                         # start in the background
#   LOG_LEVEL=debug ./scripts/start.sh
#
# Variables: BIN, CONFIG, RUN_DIR (default ./run), LOG_LEVEL.
# PID:   ${RUN_DIR}/explorer.pid
# Log:   ${RUN_DIR}/explorer.log
# ---
# start.sh — фоновый запуск Yenten Explorer с PID-файлом и логом.
#
# Использование:
#   ./scripts/start.sh                         # запустить в фоне
#   LOG_LEVEL=debug ./scripts/start.sh
#
# Переменные: BIN, CONFIG, RUN_DIR (по умолчанию ./run), LOG_LEVEL.
# PID:   ${RUN_DIR}/explorer.pid
# Лог:   ${RUN_DIR}/explorer.log

source "$(dirname "${BASH_SOURCE[0]}")/common.sh"

require_bin
require_config

RUN_DIR="${RUN_DIR:-${ROOT_DIR}/run}"
LOG_FILE="${RUN_DIR}/explorer.log"
PID_FILE="${RUN_DIR}/explorer.pid"
mkdir -p "${RUN_DIR}"

if [ -f "${PID_FILE}" ] && kill -0 "$(cat "${PID_FILE}")" 2>/dev/null; then
  die "explorer уже запущен (pid $(cat "${PID_FILE}"))"
fi

log "запуск в фоне: ${BIN} -config ${CONFIG}"
log "лог: ${LOG_FILE}   pid: ${PID_FILE}"

nohup setsid "${BIN}" -config "${CONFIG}" >>"${LOG_FILE}" 2>&1 </dev/null &
echo $! >"${PID_FILE}"

sleep 2
PID="$(cat "${PID_FILE}")"
if kill -0 "${PID}" 2>/dev/null; then
  ok "explorer запущен (pid ${PID})"
  log "последние строки лога:"
  tail -n 5 "${LOG_FILE}" || true
else
  rm -f "${PID_FILE}"
  die "не удалось запустить; см. ${LOG_FILE}"
fi
