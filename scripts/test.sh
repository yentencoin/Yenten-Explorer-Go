#!/usr/bin/env bash
# test.sh — run tests, the race detector, vet and formatting checks.
#
# Usage:
#   ./scripts/test.sh            # go test ./...
#   ./scripts/test.sh --race     # go test -race ./...
#   ./scripts/test.sh --all      # tests + race + vet + gofmt-check
#   ./scripts/test.sh --cover    # with a coverage report (coverage.out)
# ---
# test.sh — запуск тестов, race-детектора, vet и проверки форматирования.
#
# Использование:
#   ./scripts/test.sh            # go test ./...
#   ./scripts/test.sh --race     # go test -race ./...
#   ./scripts/test.sh --all      # тесты + race + vet + gofmt-check
#   ./scripts/test.sh --cover    # с отчётом покрытия (coverage.out)

source "$(dirname "${BASH_SOURCE[0]}")/common.sh"

check_go

MODE="plain"
for arg in "$@"; do
  case "$arg" in
    --race)  MODE="race" ;;
    --all)   MODE="all" ;;
    --cover) MODE="cover" ;;
    -h|--help) usage "${BASH_SOURCE[0]}"; exit 0 ;;
    *) die "неизвестный аргумент: $arg" ;;
  esac
done

export CGO_ENABLED=1   # Yespower-тесты требуют CGO

run_tests() {
  local -a flags=(-count=1 -p "$(go env GOMAXPROCS 2>/dev/null || echo 4)")
  [ "$1" = "race" ] && flags+=(-race)
  log "go test ${flags[*]} ./..."
  go test "${flags[@]}" ./... 2>&1 | grep -v "no test files" | sed 's/\t/ /g'
}

run_vet() {
  log "go vet ./..."
  go vet ./... || return 1
  ok "go vet: чисто"
}

run_fmt() {
  log "gofmt -l internal cmd"
  local out
  out="$(gofmt -l internal cmd)"
  if [ -n "${out}" ]; then
    warn "файлы не отформатированы:"
    echo "${out}"
    return 1
  fi
  ok "gofmt: чисто"
}

case "${MODE}" in
  plain) run_tests "" ;;
  race)  run_tests race ;;
  cover)
    log "go test -coverprofile=coverage.out ./..."
    go test -count=1 -coverprofile=coverage.out ./... >/dev/null 2>&1 || true
    go tool cover -func=coverage.out | tail -1
    ok "отчёт: coverage.out"
    ;;
  all)
    RC=0
    run_fmt || RC=1
    run_vet || RC=1
    run_tests race || RC=1
    [ "${RC}" -eq 0 ] && ok "ВСЕ ПРОВЕРКИ ПРОЙДЕНЫ" || die "есть ошибки (см. выше)"
    ;;
esac
