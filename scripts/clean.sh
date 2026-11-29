#!/usr/bin/env bash
# clean.sh — remove build artifacts and (optionally) data.
#
# Usage:
#   ./scripts/clean.sh            # remove the binary, dist/, run/, coverage.out
#   ./scripts/clean.sh --all      # ALSO remove data/ (Pebble, blocks) — DANGEROUS!
#   ./scripts/clean.sh --db       # only the Pebble directory (data/pebble)
# ---
# clean.sh — очистка артефактов сборки и (опционально) данных.
#
# Использование:
#   ./scripts/clean.sh            # удалить бинарник, dist/, run/, coverage.out
#   ./scripts/clean.sh --all      # ТАКЖЕ удалить data/ (Pebble, blocks) — ОПАСНО!
#   ./scripts/clean.sh --db       # только каталог Pebble (data/pebble)

source "$(dirname "${BASH_SOURCE[0]}")/common.sh"

MODE="artifacts"
case "${1:-}" in
  --all) MODE="all" ;;
  --db)  MODE="db" ;;
  "")    MODE="artifacts" ;;
  -h|--help) usage "${BASH_SOURCE[0]}"; exit 0 ;;
  *) die "неизвестный аргумент: $1" ;;
esac

case "${MODE}" in
  artifacts)
    log "удаляю артефакты сборки"
    rm -f  "${ROOT_DIR}/yenten-explorer" "${ROOT_DIR}/coverage.out"
    rm -rf "${ROOT_DIR}/dist" "${ROOT_DIR}/run"
    ok "готово"
    ;;
  db)
    log "удаляю каталог Pebble: ${DATA_DIR}/pebble"
    rm -rf "${DATA_DIR}/pebble"
    ok "готово (индекс будет пересоздан при следующем запуске)"
    ;;
  all)
    warn "БУДЕТ УДАЛЁН КАТАЛОГ ДАННЫХ: ${DATA_DIR}"
    read -r -p "Продолжить? введите 'yes': " ans
    [ "${ans}" = "yes" ] || die "отменено"
    rm -f  "${ROOT_DIR}/yenten-explorer" "${ROOT_DIR}/coverage.out"
    rm -rf "${ROOT_DIR}/dist" "${ROOT_DIR}/run" "${DATA_DIR}"
    ok "всё удалено"
    ;;
esac
