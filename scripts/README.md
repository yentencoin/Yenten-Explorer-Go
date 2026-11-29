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
