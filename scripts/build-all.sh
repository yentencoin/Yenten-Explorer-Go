#!/usr/bin/env bash
# build-all.sh — build for several architectures (linux/amd64, linux/arm64).
#
# Usage:
#   ./scripts/build-all.sh              # build amd64 and arm64 into dist/
#   ./scripts/build-all.sh --strip      # with strip flags
#
# Requirements: arm64 needs aarch64-linux-gnu-gcc (see INSTALL.md §10).
# Artifacts go to dist/yenten-explorer-<os>-<arch> and are SHA-256 hashed.
# ---
# build-all.sh — сборка под несколько архитектур (linux/amd64, linux/arm64).
#
# Использование:
#   ./scripts/build-all.sh              # собрать amd64 и arm64 в dist/
#   ./scripts/build-all.sh --strip      # со strip-флагами
#
# Требования: для arm64 нужен aarch64-linux-gnu-gcc (см. INSTALL.md §10).
# Артефакты кладутся в dist/yenten-explorer-<os>-<arch> и хэшируются SHA-256.

source "$(dirname "${BASH_SOURCE[0]}")/common.sh"

check_go

STRIP=""
for arg in "$@"; do
  case "$arg" in
    --strip) STRIP="-s -w" ;;
    -h|--help) usage "${BASH_SOURCE[0]}"; exit 0 ;;
    *) die "неизвестный аргумент: $arg" ;;
  esac
done

command -v sha256sum >/dev/null 2>&1 || die "нужен sha256sum"

DIST="${ROOT_DIR}/dist"
mkdir -p "${DIST}"

export CGO_ENABLED=1
VERSION="$(grep -oE 'Version = "[^"]+"' internal/version/version.go | head -1 | cut -d'"' -f2 || echo dev)"
GIT_COMMIT="$(git -C "${ROOT_DIR}" rev-parse --short HEAD 2>/dev/null || echo none)"

build_one() {
  local goarch="$1"; local cc="${2:-}"
  local out="${DIST}/yenten-explorer-linux-${goarch}"
  log "сборка linux/${goarch} -> ${out}"
  local envs=(GOOS=linux GOARCH="${goarch}" CGO_ENABLED=1)
  if [ -n "${cc}" ]; then
    if ! command -v "${cc}" >/dev/null 2>&1; then
      warn "пропуск ${goarch}: не найден C-компилятор '${cc}'"
      return 1
    fi
    envs+=(CC="${cc}")
  fi
  if env "${envs[@]}" go build -trimpath -buildvcs=false -ldflags "${STRIP}" \
       -o "${out}" ./cmd/explorer; then
    ok "готово: ${out} ($(stat -c%s "${out}") байт)"
    return 0
  fi
  warn "не удалось собрать ${goarch}"
  return 1
}

RC=0
build_one amd64 "" || RC=1
build_one arm64 "aarch64-linux-gnu-gcc" || RC=1

# Контрольные суммы.
if ls "${DIST}"/yenten-explorer-* >/dev/null 2>&1; then
  ( cd "${DIST}" && sha256sum yenten-explorer-* > SHA256SUMS )
  ok "контрольные суммы: ${DIST}/SHA256SUMS"
  cat "${DIST}/SHA256SUMS"
fi

exit "${RC}"
