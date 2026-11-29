#!/usr/bin/env bash
# stop.sh — stop the background Yenten Explorer (graceful, via the PID file).
#
# Usage:
#   ./scripts/stop.sh          # SIGTERM and wait (up to 40s)
#   STOP_TIMEOUT=60 ./scripts/stop.sh
# ---
# stop.sh — остановка фонового Yenten Explorer (graceful, по PID-файлу).
#
# Использование:
#   ./scripts/stop.sh          # SIGTERM и ожидание (до 40с)
#   STOP_TIMEOUT=60 ./scripts/stop.sh

source "$(dirname "${BASH_SOURCE[0]}")/common.sh"

case "${1:-}" in
  -h|--help) usage "${BASH_SOURCE[0]}"; exit 0 ;;
esac

RUN_DIR="${RUN_DIR:-${ROOT_DIR}/run}"
PID_FILE="${RUN_DIR}/explorer.pid"
STOP_TIMEOUT="${STOP_TIMEOUT:-40}"

if [ ! -f "${PID_FILE}" ]; then
  warn "PID-файл не найден: ${PID_FILE} (возможно, процесс не запущен)"
  exit 0
fi

PID="$(cat "${PID_FILE}")"
if ! kill -0 "${PID}" 2>/dev/null; then
  warn "процесс ${PID} не существует; удаляю устаревший PID-файл"
  rm -f "${PID_FILE}"
  exit 0
fi

log "остановка explorer (pid ${PID}, graceful SIGTERM)..."
kill -TERM "${PID}" 2>/dev/null || true

for i in $(seq 1 "${STOP_TIMEOUT}"); do
  if ! kill -0 "${PID}" 2>/dev/null; then
    rm -f "${PID_FILE}"
    ok "остановлен"
    exit 0
  fi
  sleep 1
done

warn "не остановился за ${STOP_TIMEOUT}с, отправляю SIGKILL"
kill -KILL "${PID}" 2>/dev/null || true
rm -f "${PID_FILE}"
die "процесс убит принудительно (возможна потеря несохранённого хвоста — переиндексируется при старте)"
