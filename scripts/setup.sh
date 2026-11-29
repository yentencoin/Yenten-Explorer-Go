#!/usr/bin/env bash
# setup.sh — fully prepare the environment: check dependencies, build the
# binary, download and unpack the official bootstrap archive, create the config.
#
# Usage:
#   ./scripts/setup.sh                         # everything (with defaults)
#   ./scripts/setup.sh --skip-download        # don't download the archive (already present)
#   ./scripts/setup.sh --bind 0.0.0.0:8080 --mode p2p --peers 1.2.3.4:9981
#   ./scripts/setup.sh --force                 # overwrite the config
#
# On success: ./scripts/start.sh   (or systemd — see INSTALL.md)
# ---
# setup.sh — полностью подготовить окружение: проверить зависимости, собрать
# бинарник, скачать и распаковать официальный bootstrap-архив, создать конфиг.
#
# Использование:
#   ./scripts/setup.sh                         # всё подряд (с дефолтами)
#   ./scripts/setup.sh --skip-download        # не скачивать архив (уже есть)
#   ./scripts/setup.sh --bind 0.0.0.0:8080 --mode p2p --peers 1.2.3.4:9981
#   ./scripts/setup.sh --force                 # перезаписать конфиг
#
# После успеха: ./scripts/start.sh   (или systemd — см. INSTALL.md)

source "$(dirname "${BASH_SOURCE[0]}")/common.sh"

SKIP_DOWNLOAD=0
PASSTHRU=()
while [ $# -gt 0 ]; do
  case "$1" in
    --skip-download) SKIP_DOWNLOAD=1; shift ;;
    --bind|--mode|--peers) PASSTHRU+=("$1" "$2"); shift 2 ;;
    --force) PASSTHRU+=("$1"); shift ;;
    -h|--help) usage "${BASH_SOURCE[0]}"; exit 0 ;;
    *) die "неизвестный аргумент: $1" ;;
  esac
done

echo "=================================================================="
echo " Yenten Explorer — установка"
echo "=================================================================="

step() { echo; echo "---- $* ----"; }

step "1/5 проверка зависимостей"
check_go
need gcc
need curl
need sha256sum
ok "зависимости на месте"

step "2/5 сборка бинарника"
"${SCRIPT_DIR}/build.sh" --strip

step "3/5 подготовка каталога данных"
mkdir -p "${DATA_DIR}" "${DATA_DIR}/blocks"
ok "data_dir: ${DATA_DIR}"

if [ "${SKIP_DOWNLOAD}" -eq 1 ]; then
  step "4/5 загрузка архива — ПРОПУЩЕНА (--skip-download)"
  [ -f "${ARCHIVE}" ] || warn "архив не найден: ${ARCHIVE} (убедитесь, что blk*.dat уже распакованы)"
else
  step "4/5 загрузка официального bootstrap-архива"
  "${SCRIPT_DIR}/fetch-bootstrap.sh"
  step "4b/5 распаковка архива"
  "${BIN}" -bootstrap "${ARCHIVE}" -blocks-dir "${DATA_DIR}/blocks" \
    || die "распаковка не удалась"
fi

step "5/5 создание конфигурации"
"${SCRIPT_DIR}/init-config.sh" "${PASSTHRU[@]}"

echo
ok "установка завершена"
echo
echo "Дальнейшие шаги:"
echo "  1) (опционально) отредактируйте: ${CONFIG}"
echo "  2) запуск:   ./scripts/run.sh           # на переднем плане"
echo "              ./scripts/start.sh         # в фоне"
echo "  3) проверка: ./scripts/status.sh"
echo "  4) остановка:./scripts/stop.sh"
