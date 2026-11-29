#!/usr/bin/env bash
# build.sh — compile Yenten Explorer into a single binary.
#
# Usage:
#   ./scripts/build.sh                 # normal build (CGO enabled for Yespower)
#   ./scripts/build.sh --strip         # drop debug info (-s -w)
#   ./scripts/build.sh --race          # build with the race detector (for tests)
#   GOARCH=arm64 ./scripts/build.sh    # cross-build (needs aarch64-gcc, see INSTALL.md)
#
# Environment: BIN (output path), GOOS, GOARCH, CGO_ENABLED.
# ---
# build.sh — компиляция Yenten Explorer в один бинарник.
#
# Использование:
#   ./scripts/build.sh                 # обычная сборка (CGO включён для Yespower)
#   ./scripts/build.sh --strip         # убрать debug-информацию (-s -w)
#   ./scripts/build.sh --race          # сборка с race-детектором (для тестов)
#   GOARCH=arm64 ./scripts/build.sh    # кросс-сборка (нужен aarch64-gcc, см. INSTALL.md)
#
# Переменные окружения: BIN (путь к выходу), GOOS, GOARCH, CGO_ENABLED.

source "$(dirname "${BASH_SOURCE[0]}")/common.sh"

check_go
need gcc   # Yespower требует CGO-компилятор

LDFLAGS=""
for arg in "$@"; do
  case "$arg" in
    --strip) LDFLAGS="-s -w" ;;
    --race)  RACE="-race" ;;
    -h|--help)
      usage "${BASH_SOURCE[0]}"
      exit 0 ;;
    *) die "неизвестный аргумент: $arg (см. --help)" ;;
  esac
done

# Yespower — C-код, поэтому CGO обязателен.
export CGO_ENABLED="${CGO_ENABLED:-1}"
[ "${CGO_ENABLED}" = "1" ] || die "CGO_ENABLED=0 недопустим: Yespower требует CGO"

# Кросс-сборка под arm64 по умолчанию не сработает без aarch64-gcc.
GOOS="${GOOS:-$(go env GOOS)}"
GOARCH="${GOARCH:-$(go env GOARCH)}"
if [ "${GOARCH}" = "arm64" ] && [ "${GOOS}" = "linux" ] && [ -z "${CC:-}" ]; then
  if command -v aarch64-linux-gnu-gcc >/dev/null 2>&1; then
    export CC=aarch64-linux-gnu-gcc
  else
    warn "для GOARCH=arm64 нужен aarch64-linux-gnu-gcc; при отсутствии соберите нативно на arm64"
  fi
fi

VERSION="$(grep -oE 'Version = "[^"]+"' internal/version/version.go | head -1 | cut -d'"' -f2 || echo dev)"
GIT_COMMIT="$(git -C "${ROOT_DIR}" rev-parse --short HEAD 2>/dev/null || echo none)"
BUILD_TIME="$(date -u +%Y-%m-%dT%H:%M:%SZ)"

log "сборка: ${GOOS}/${GOARCH}  version=${VERSION}  commit=${GIT_COMMIT}  cgo=${CGO_ENABLED}"
log "выход: ${BIN}"

go build ${RACE:-} \
  -trimpath \
  -buildvcs=false \
  -ldflags "${LDFLAGS}" \
  -o "${BIN}" \
  ./cmd/explorer

ok "собрано: $(ls -la "${BIN}" | awk '{print $5" байт"}')"

# Проверка запуска.
"${BIN}" -version >/dev/null && ok "проверка запуска прошла: $("${BIN}" -version)"
