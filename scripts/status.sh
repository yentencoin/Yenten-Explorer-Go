#!/usr/bin/env bash
# status.sh — process status and health check of a running explorer.
#
# Usage:
#   ./scripts/status.sh
#   HTTP_ADDR=127.0.0.1:8080 ./scripts/status.sh
# ---
# status.sh — статус процесса и health-проверка работающего explorer.
#
# Использование:
#   ./scripts/status.sh
#   HTTP_ADDR=127.0.0.1:8080 ./scripts/status.sh

source "$(dirname "${BASH_SOURCE[0]}")/common.sh"

case "${1:-}" in
  -h|--help) usage "${BASH_SOURCE[0]}"; exit 0 ;;
esac

RUN_DIR="${RUN_DIR:-${ROOT_DIR}/run}"
PID_FILE="${RUN_DIR}/explorer.pid"
LOG_FILE="${RUN_DIR}/explorer.log"
HTTP_ADDR="${HTTP_ADDR:-127.0.0.1:8080}"

echo "=== процесс ==="
if [ -f "${PID_FILE}" ] && kill -0 "$(cat "${PID_FILE}")" 2>/dev/null; then
  PID="$(cat "${PID_FILE}")"
  ok "запущен (pid ${PID})"
  ps -o pid,ppid,etime,rss,cmd -p "${PID}" 2>/dev/null || true
else
  warn "не запущен (PID-файл: ${PID_FILE})"
fi

echo
echo "=== health (${HTTP_ADDR}) ==="
if command -v curl >/dev/null 2>&1; then
  if curl -fsS --max-time 5 "http://${HTTP_ADDR}/healthz"; then
    echo
  else
    warn "health-проверка недоступна"
  fi
else
  warn "curl не установлен"
fi

echo
echo "=== последние записи лога ==="
[ -f "${LOG_FILE}" ] && tail -n 8 "${LOG_FILE}" || echo "(лог не найден: ${LOG_FILE})"
