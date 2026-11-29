#!/usr/bin/env bash
# fetch-bootstrap.sh — download the official Yenten 6.0.4 bootstrap archive (standard).
#
# Usage:
#   ./scripts/fetch-bootstrap.sh                # download to $ARCHIVE (resumable)
#   ./scripts/fetch-bootstrap.sh --check        # verify SHA-256 and exit
#
# Only the official standard archive is downloaded (NOT txindex). Resuming is
# supported (curl -C -). If the official checksum is known, put it in
# ${ARCHIVE}.sha256 and run with --check.
# ---
# fetch-bootstrap.sh — скачать официальный bootstrap-архив Yenten 6.0.4 (standard).
#
# Использование:
#   ./scripts/fetch-bootstrap.sh                # скачать в $ARCHIVE (с докачкой)
#   ./scripts/fetch-bootstrap.sh --check        # проверить SHA-256 и выйти
#
# Скачивается ТОЛЬКО официальный стандартный архив (НЕ txindex). Докачка
# поддерживается (curl -C -). Если официальная контрольная сумма известна —
# положите её в файл ${ARCHIVE}.sha256 и запустите с --check.

source "$(dirname "${BASH_SOURCE[0]}")/common.sh"

case "${1:-}" in
  -h|--help) usage "${BASH_SOURCE[0]}"; exit 0 ;;
esac

need curl
mkdir -p "$(dirname "${ARCHIVE}")"

if [ "${1:-}" = "--check" ]; then
  [ -f "${ARCHIVE}" ] || die "архив не найден: ${ARCHIVE}"
  if [ -f "${ARCHIVE}.sha256" ]; then
    ( cd "$(dirname "${ARCHIVE}")" && sha256sum -c "$(basename "${ARCHIVE}").sha256" ) \
      && ok "контрольная сумма совпала" || die "контрольная сумма НЕ совпала"
  else
    warn "файл ${ARCHIVE}.sha256 не найден — вычислите вручную:"
    sha256sum "${ARCHIVE}"
  fi
  exit 0
fi

if [ -f "${ARCHIVE}" ]; then
  log "архив уже существует, докачиваю (curl -C -): ${ARCHIVE}"
fi

log "источник: ${BOOTSTRAP_URL}"
log "назначение: ${ARCHIVE}"

curl -L --fail --retry 8 --retry-delay 3 -C - \
  -o "${ARCHIVE}" \
  "${BOOTSTRAP_URL}" \
  || die "загрузка не удалась"

SIZE="$(stat -c%s "${ARCHIVE}")"
ok "загружено: ${ARCHIVE} (${SIZE} байт)"
log "SHA-256: $(sha256sum "${ARCHIVE}" | awk '{print $1}')"
warn "сверьте SHA-256 с опубликованной официальной контрольной суммой, если она есть"
