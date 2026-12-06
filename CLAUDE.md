# CLAUDE.md

claudebox — программа на компьютере ученика VibeCamp (macOS и Windows): одной
командой превращает купленный зарубежный VPS в рабочее место с Claude Code и
даёт меню для работы с ним. Спека — `_specs/claudebox/spec.md`, работа идёт по
ней: `/implement claudebox`.

- Установку для ученика и его агента описывает `setup/README.md`. Меняешь
  установку, команды или сообщения об ошибках — правь и его.
- В коде, названиях и текстах нет упоминаний чужого проекта, с которого
  началась идея.

## Сборка и тесты

- Go — через `tools/go` (тулчейн клона из `.toolchain/`, его ставит
  `tools/prepare-go`; без него — go из PATH). CGO выключен, зависимости в
  `vendor/` (`tools/go` собирает с `-mod=vendor`). После `tools/go get …` —
  `GOFLAGS=-mod=mod tools/go mod tidy && GOFLAGS=-mod=mod tools/go mod vendor`.
- Тесты: `tools/go test ./...`. Живой тест скрипта настройки сервера (тег
  `live`) поднимает одноразовый Ubuntu с systemd в Docker:
  `tools/go test -tags live -run TestLiveSetup -v -timeout 60m ./internal/ops/`
  (`CLAUDEBOX_LIVE_BASE=debian:12` — другой образ, `CLAUDEBOX_LIVE_KEEP=1` —
  не удалять контейнер, `CLAUDEBOX_LIVE_COMPUTER=<папка>` — оставить «компьютер»,
  `CLAUDEBOX_LIVE_PREDOCKER=0` — без Docker на сервере до установки). Команды
  CLI против оставленного сервера:
  `CLAUDEBOX_SMOKE_COMPUTER=<папка> tools/go test -tags live -run TestLiveCommands -v ./internal/cli/`.
- Код для Windows пишется на маке вслепую: проверка — `GOOS=windows
  GOARCH=amd64` (и `arm64`) `tools/go vet ./...`; живьём — на стенде Windows.
- Релиз: `tools/build [версия]` кладёт в `dist/` четыре сборки (и их `.gz` —
  их качают установщики), `install.sh`, `install.ps1` и `SHA256SUMS`; на тег
  `v*` то же делает `.github/workflows/release.yml` и выкладывает релиз в
  публичный `XoDefender/claudebox` — оттуда качает команда установки. `setup/install.ps1` генерируется
  `tools/gen-install-ps1` из `setup/install.ps1.tmpl` (русские строки — в
  base64, файл ASCII): правь шаблон. Ссылку на инструкцию курса по
  регистрации и оплате Claude, которую программа показывает ученику, сборка
  берёт из `CLAUDEBOX_COURSE_GUIDE` (в GitHub — переменная репозитория с тем же
  именем: Settings → Secrets and variables → Actions → Variables); нет её —
  программа отсылает к инструкции курса без ссылки.

## Устройство

- `cmd/claudebox` → `internal/cli` — разбор аргументов, меню стрелками,
  вопросы «да/нет», вывод (ошибка — `ops.Problem`: что случилось, что делать,
  ниже — подробности). Ctrl+C внутри прерываемого участка (вход в Claude,
  браузер) отменяет только его.
- `internal/ops` — операции: установка по шагам (`Setup`), перенос проекта
  (`PrepareMove`/`Move`), перенос настройки Claude (`SyncClaude`), проекты,
  долгая задача, браузер на сервере, вход в Claude, добавление компьютера,
  проверка. Отдают данные, ход и ошибки; печатает и спрашивает cli.
- `internal/server` — шов сервера: `Run` (команда bash, вход, вывод, код
  выхода) и `Dial` (туннель). Реализации: SSH (`x/crypto/ssh`, без внешнего
  ssh) и `Local` — «сервер» во временной папке через локальный bash (тесты; в
  `Bin` — подменённые curl/claude/docker/tmux).
- `internal/desktop` — шов рабочего стола: VS Code (найти, поставить без
  прав администратора, запустить), окно выбора папки, ссылка в браузере,
  системный терминал. `darwin.go`, `windows.go`, `other.go` (Linux — не цель,
  но собирается).
- `internal/scripts` — bash, который выполняется на сервере: настройка от root
  (`server-setup.sh`, идёт отдельно от сеанса SSH через `run-detached.sh`,
  обрыв связи её не прерывает), настройка sshd (`sshd-keepalive.sh`: закрывает
  брошенные соединения; вход root и вход по паролю не трогает — ими пользуется
  Amnezia), приём проекта и настройки Claude (поток tar, атомарно через временную папку), факты для
  проверки, помощники в `~/.claudebox/bin` (`claudebox-session` — tmux,
  `claudebox-browser` — Chromium в Docker). Скрипты для тестов через `Local`
  должны работать и в bash 3.2 macOS.
- `internal/sshkeys` — ключ claudebox (`~/.ssh/claudebox_ed25519`), блок
  `Host claudebox` в `~/.ssh/config` (в начале файла, с `Host *` после),
  `known_hosts` под именем `claudebox` (`HostKeyAlias`). `internal/vscode` —
  правка настроек VS Code через hujson. `internal/claudecfg` — что из `~/.claude`
  переносится и слияние `settings.json`. `internal/pack` — поток tar папки.
- Свои данные на компьютере — `config.json` в папке настроек пользователя
  (`~/Library/Application Support/claudebox`, `%AppData%\claudebox`), там же
  `setup.log`.
