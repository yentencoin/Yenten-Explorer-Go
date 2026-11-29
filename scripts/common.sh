# Shared functions and variables for all Yenten Explorer scripts.
# Sourced by other scripts. Not meant to be run directly.
#
# Overridable variables (env):
#   BIN        — output binary path (default ./yenten-explorer)
#   CONFIG     — JSON config path (default ./config.json)
#   DATA_DIR   — data directory (default ./data)
#   ARCHIVE    — .7z archive path (default $DATA_DIR/yenten_block_data_standard.7z)
#   LOG_LEVEL  — debug|info|warn|error (default info)
# ---
# Общие функции и переменные для всех скриптов проекта Yenten Explorer.
# Подключается через `source` из других скриптов. Не запускается напрямую.
#
# Переопределяемые переменные (env):
#   BIN        — путь к выходному бинарнику (по умолчанию ./yenten-explorer)
#   CONFIG     — путь к JSON-конфигу (по умолчанию ./config.json)
#   DATA_DIR   — каталог данных (по умолчанию ./data)
#   ARCHIVE    — путь к .7z архиву (по умолчанию $DATA_DIR/yenten_block_data_standard.7z)
#   LOG_LEVEL  — debug|info|warn|error (по умолчанию info)

set -euo pipefail

# Original working directory (used to resolve relative script paths after cd).
ORIG_PWD="$(pwd)"

# Корень репозитория (каталог, где лежит scripts/).
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT_DIR="$(cd "${SCRIPT_DIR}/.." && pwd)"
cd "${ROOT_DIR}"

BIN="${BIN:-${ROOT_DIR}/yenten-explorer}"
CONFIG="${CONFIG:-${ROOT_DIR}/config.json}"
DATA_DIR="${DATA_DIR:-${ROOT_DIR}/data}"
ARCHIVE="${ARCHIVE:-${DATA_DIR}/yenten_block_data_standard.7z}"
LOG_LEVEL="${LOG_LEVEL:-info}"

# Официальный источник архива (Yenten 6.0.4, standard, НЕ txindex).
BOOTSTRAP_URL="https://github.com/yentencoin/yenten/releases/download/6.0.4/yenten_block_data_standard.7z"

# Цветной вывод (только в терминал).
if [ -t 1 ]; then
  C_RESET=$'\033[0m'; C_RED=$'\033[31m'; C_GRN=$'\033[32m'
  C_YEL=$'\033[33m'; C_BLU=$'\033[34m'; C_DIM=$'\033[2m'
else
  C_RESET=; C_RED=; C_GRN=; C_YEL=; C_BLU=; C_DIM=
fi

log()  { printf '%s[%s]%s %s\n' "${C_BLU}" "$(date -u +%H:%M:%S)" "${C_RESET}" "$*"; }
ok()   { printf '%s[ok]%s %s\n'   "${C_GRN}" "${C_RESET}" "$*"; }
warn() { printf '%s[warn]%s %s\n' "${C_YEL}" "${C_RESET}" "$*" >&2; }
die()  { printf '%s[err]%s %s\n'  "${C_RED}" "${C_RESET}" "$*" >&2; exit 1; }

# Проверить наличие команды.
need() {
  command -v "$1" >/dev/null 2>&1 || die "не найдена команда '$1' (установите её)"
}

# Проверить наличие Go нужной версии.
check_go() {
  need go
  local ver
  ver="$(go env GOVERSION 2>/dev/null || go version | awk '{print $3}')"
  log "Go: ${ver}"
  # Extract major.minor (e.g. go1.26.0 -> 1.26) and enforce >= 1.26.
  local mm
  mm="$(printf '%s' "${ver}" | sed -E 's/^go([0-9]+\.[0-9]+).*/\1/')"
  if [ -n "${mm}" ]; then
    local major="${mm%.*}" minor="${mm#*.}"
    if [ "${major}" -eq 1 ] && [ "${minor}" -lt 26 ]; then
      die "требуется Go >= 1.26 (найден ${ver}); обновите Go или GOTOOLCHAIN"
    fi
  fi
}

# Убедиться, что бинарник собран и исполняем.
require_bin() {
  [ -x "${BIN}" ] || die "бинарник не найден: ${BIN}. Сначала запустите ./scripts/build.sh"
}

# Убедиться, что конфиг существует.
require_config() {
  [ -f "${CONFIG}" ] || die "конфиг не найден: ${CONFIG}. Сначала запустите ./scripts/init-config.sh"
}

# Печать блока комментариев-заголовка скрипта (строки 2..N до первой не-# строки).
usage() {
  local file="$1"
  case "${file}" in
    /*) ;;
    *) file="${ORIG_PWD}/${file#./}" ;;
  esac
  awk 'NR==1{next} /^#/{sub(/^# ?/,""); print; next} {exit}' "${file}"
}
