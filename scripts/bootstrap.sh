#!/usr/bin/env bash
# bootstrap.sh — распаковка официального .7z архива в каталог блоков.
#
# Использование:
#   ./scripts/bootstrap.sh                       # из $ARCHIVE в $DATA_DIR/blocks
#   ./scripts/bootstrap.sh /path/archive.7z      # явный путь к архиву
#   ARCHIVE=/x.7z DATA_DIR=/data ./scripts/bootstrap.sh
#
# Извлекаются blk*.dat и blocks/index; chainstate не извлекается.
# Перед распаковкой проверяется наличие архива; контрольная сумма — если есть
# файл ${ARCHIVE}.sha256.

source "$(dirname "${BASH_SOURCE[0]}")/common.sh"

require_bin

[ $# -ge 1 ] && ARCHIVE="$1"
[ -f "${ARCHIVE}" ] || die "архив не найден: ${ARCHIVE} (используйте ./scripts/fetch-bootstrap.sh)"

mkdir -p "${DATA_DIR}/blocks"

# Проверка контрольной суммы, если опубликована.
if [ -f "${ARCHIVE}.sha256" ]; then
  log "проверка SHA-256..."
  ( cd "$(dirname "${ARCHIVE}")" && sha256sum -c "$(basename "${ARCHIVE}").sha256" ) \
    || die "контрольная сумма не совпала — прерываю"
fi

log "распаковка ${ARCHIVE} -> ${DATA_DIR}/blocks"
"${BIN}" -bootstrap "${ARCHIVE}" -blocks-dir "${DATA_DIR}/blocks" \
  || die "распаковка не удалась"

ok "готово. Найдено blk-файлов: $(ls "${DATA_DIR}/blocks"/blk*.dat 2>/dev/null | wc -l)"
