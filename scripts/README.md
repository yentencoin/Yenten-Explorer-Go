# Yenten Explorer scripts

A set of bash scripts to build, configure and operate the explorer. All scripts
share `scripts/common.sh` and check their dependencies.

All scripts are executable (`chmod +x`). Run them from any directory — they `cd`
to the repository root themselves.

## One-shot quick start

```bash
# 1) Full install: checks, build, download+unpack the archive, config.
./scripts/setup.sh

# 2) Start in the background + check.
./scripts/start.sh
./scripts/status.sh

# 3) Stop.
./scripts/stop.sh
```

## Scripts

| Script | Purpose |
|--------|---------|
| `setup.sh` | Full one-shot install: dependencies → build → download and unpack the official `.7z` → create the config. |
| `build.sh` | Build a single binary (CGO for Yespower). Flags: `--strip`, `--race`. |
| `build-all.sh` | Build for linux/amd64 and linux/arm64 into `dist/` + SHA-256. |
| `test.sh` | Tests. Flags: `--race`, `--all` (tests+vet+gofmt), `--cover`. |
| `fetch-bootstrap.sh` | Download the official 6.0.4 standard archive with resume; `--check` verifies SHA-256. |
| `bootstrap.sh` | Unpack the `.7z` into `data/blocks` (blk*.dat + blocks/index). |
| `init-config.sh` | Create `config.json` from the example, filling in paths and generating `captcha_secret`. |
| `run.sh` | Run in the foreground (debugging, first run). |
| `start.sh` | Start in the background with a PID file and log (`./run/explorer.pid`, `./run/explorer.log`). |
| `stop.sh` | Stop via the PID file (graceful SIGTERM, then SIGKILL after the timeout). |
| `status.sh` | Process status + health check + the last log lines. |
| `install-systemd.sh` | Install as a systemd service (root required): user, binary, config, unit. |
| `clean.sh` | Clean artifacts; `--db` (Pebble only), `--all` (remove data/ — dangerous). |

## Environment variables (override the defaults)

| Variable | Default | Purpose |
|----------|---------|---------|
| `BIN` | `./yenten-explorer` | binary path |
| `CONFIG` | `./config.json` | JSON config path |
| `DATA_DIR` | `./data` | data directory (Pebble in `data/pebble`) |
| `ARCHIVE` | `$DATA_DIR/yenten_block_data_standard.7z` | archive path |
| `LOG_LEVEL` | `info` | `debug`/`info`/`warn`/`error` |
| `RUN_DIR` | `./run` | PID/log of the background process |
| `HTTP_ADDR` | `127.0.0.1:8080` | address for `status.sh` |
| `GOOS`/`GOARCH`/`CC` | — | for cross-builds |
| `APP_USER` | `yenten-explorer` | systemd user |
| `STOP_TIMEOUT` | `40` | seconds allowed for a graceful stop |

## Examples

```bash
# Strip build (smaller binary) and race tests.
./scripts/build.sh --strip
./scripts/test.sh --all

# Config with an external bind and P2P mode.
./scripts/init-config.sh --force --bind 0.0.0.0:8080 --mode p2p --peers 1.2.3.4:9981

# Unpack an already downloaded archive.
ARCHIVE=/downloads/yenten_block_data_standard.7z ./scripts/bootstrap.sh

# Install as a system service.
sudo DATA_DIR=/var/lib/yenten-explorer CONFIG=/etc/yenten-explorer/config.json \
  ./scripts/install-systemd.sh
```

## Requirements

- bash 4+, `gcc`/`cc` (CGO for Yespower), Go 1.26+.
- `curl` — to download the archive.
- `sha256sum` — for checksums.
- `python3` — to generate the config (optional; without it the config is copied as is).
- `openssl` — to generate `captcha_secret`.

## Notes

- The scripts do **not** run `yentend` and do not require a wallet.
- Only the official standard archive is downloaded (`...standard.7z`), not txindex.
- arm64 needs `aarch64-linux-gnu-gcc` or a native build on arm64 (see `INSTALL.md` §10).
- In production prefer systemd (`install-systemd.sh`); `start.sh` is for quick runs.

---

# Скрипты Yenten Explorer

Набор bash‑скриптов для сборки, настройки и управления обозревателем. Все
скрипты используют общий `scripts/common.sh` и проверяют зависимости.

Все скрипты исполняемы (`chmod +x`). Запускать из любого каталога — они сами
переходят в корень репозитория.

## Быстрый сценарий «под ключ»

```bash
# 1) Полная установка: проверки, сборка, загрузка+распаковка архива, конфиг.
./scripts/setup.sh

# 2) Запуск в фоне + проверка.
./scripts/start.sh
./scripts/status.sh

# 3) Остановка.
./scripts/stop.sh
```

## Перечень скриптов

| Скрипт | Назначение |
|--------|-----------|
| `setup.sh` | Полная установка «под ключ»: зависимости → сборка → загрузка и распаковка официального `.7z` → создание конфига. |
| `build.sh` | Сборка одного бинарника (CGO для Yespower). Флаги: `--strip`, `--race`. |
| `build-all.sh` | Сборка под linux/amd64 и linux/arm64 в `dist/` + SHA‑256. |
| `test.sh` | Тесты. Флаги: `--race`, `--all` (тесты+vet+gofmt), `--cover`. |
| `fetch-bootstrap.sh` | Скачивание официального стандартного архива 6.0.4 с докачкой; `--check` для проверки SHA‑256. |
| `bootstrap.sh` | Распаковка `.7z` в `data/blocks` (blk*.dat + blocks/index). |
| `init-config.sh` | Создание `config.json` из примера с подстановкой путей и генерацией `captcha_secret`. |
| `run.sh` | Запуск на переднем плане (отладка, первый запуск). |
| `start.sh` | Фоновый запуск с PID‑файлом и логом (`./run/explorer.pid`, `./run/explorer.log`). |
| `stop.sh` | Остановка по PID‑файлу (graceful SIGTERM, затем SIGKILL по таймауту). |
| `status.sh` | Статус процесса + health‑проверка + последние строки лога. |
| `install-systemd.sh` | Установка как systemd‑сервис (нужен root): пользователь, бинарник, конфиг, unit. |
| `clean.sh` | Очистка артефактов; `--db` (только Pebble), `--all` (удалить data/ — опасно). |

## Переменные окружения (переопределяют умолчания)

| Переменная | По умолчанию | Назначение |
|------------|--------------|-----------|
| `BIN` | `./yenten-explorer` | путь к бинарнику |
| `CONFIG` | `./config.json` | путь к JSON‑конфигу |
| `DATA_DIR` | `./data` | каталог данных (Pebble в `data/pebble`) |
| `ARCHIVE` | `$DATA_DIR/yenten_block_data_standard.7z` | путь к архиву |
| `LOG_LEVEL` | `info` | `debug`/`info`/`warn`/`error` |
| `RUN_DIR` | `./run` | PID/лог фонового процесса |
| `HTTP_ADDR` | `127.0.0.1:8080` | адрес для `status.sh` |
| `GOOS`/`GOARCH`/`CC` | — | для кросс‑сборки |
| `APP_USER` | `yenten-explorer` | пользователь для systemd |
| `STOP_TIMEOUT` | `40` | секунд на graceful‑остановку |

## Примеры

```bash
# Сборка со strip (меньший бинарник) и race-тесты.
./scripts/build.sh --strip
./scripts/test.sh --all

# Конфиг с внешним bind и P2P-режимом.
./scripts/init-config.sh --force --bind 0.0.0.0:8080 --mode p2p --peers 1.2.3.4:9981

# Распаковка уже скачанного архива.
ARCHIVE=/downloads/yenten_block_data_standard.7z ./scripts/bootstrap.sh

# Установка как системный сервис.
sudo DATA_DIR=/var/lib/yenten-explorer CONFIG=/etc/yenten-explorer/config.json \
  ./scripts/install-systemd.sh
```

## Требования

- bash 4+, `gcc`/`cc` (CGO для Yespower), Go 1.26+.
- `curl` — для загрузки архива.
- `sha256sum` — для контрольных сумм.
- `python3` — для генерации конфига (опционально; без него конфиг копируется как есть).
- `openssl` — для генерации `captcha_secret`.

## Примечания

- Скрипты **не** запускают `yentend` и не требуют кошелька.
- Архив скачивается **только** официальный стандартный (`...standard.7z`), не txindex.
- Для arm64 нужен `aarch64-linux-gnu-gcc` либо нативная сборка на arm64 (см. `INSTALL.md` §10).
- В продакшене предпочтителен systemd (`install-systemd.sh`); `start.sh` — для быстрого запуска.
