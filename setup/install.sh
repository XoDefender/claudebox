#!/bin/sh
# claudebox — установка на macOS одной командой в Терминале:
#
#   curl -fsSL https://github.com/XoDefender/claudebox/releases/latest/download/install.sh | sh
#
# Кладёт программу в ~/.local/bin (прав администратора не нужно), добавляет
# эту папку в PATH пользователя и сразу запускает настройку сервера. Повторный
# запуск команды обновляет программу.
#
# Весь скрипт — одна функция, вызываемая в последней строке: оборванная
# загрузка не выполнится наполовину.
#
# Переменные (для агента и проверок):
#   CLAUDEBOX_BASE_URL  — откуда скачивать сборки (по умолчанию — релизы GitHub)
#   CLAUDEBOX_BINARY    — поставить готовый файл программы вместо скачивания
#   CLAUDEBOX_NO_SETUP  — 1: только поставить, настройку не запускать

claudebox_install() {
	set -eu
	base="${CLAUDEBOX_BASE_URL:-https://github.com/XoDefender/claudebox/releases/latest/download}"

	say() { printf '%s\n' "$*"; }
	fail() {
		printf '✗ %s\n' "$*" >&2
		exit 1
	}

	[ "$(uname -s)" = Darwin ] || fail "Эта команда — для macOS. На Windows открой PowerShell и вставь: irm $base/install.ps1 | iex"
	if [ "$(sysctl -in hw.optional.arm64 2>/dev/null || echo 0)" = 1 ]; then arch=arm64; else arch=amd64; fi

	dir="$HOME/.local/bin"
	mkdir -p "$dir"
	tmp="$(mktemp -d)"
	trap 'rm -rf "$tmp"' EXIT

	if [ -n "${CLAUDEBOX_BINARY:-}" ]; then
		cp "$CLAUDEBOX_BINARY" "$tmp/claudebox"
	else
		asset="claudebox-darwin-$arch.gz"
		say "Скачиваю claudebox для macOS ($arch)…"
		curl -fsSL --retry 3 "$base/SHA256SUMS" -o "$tmp/SHA256SUMS" ||
			fail "Не удалось скачать claudebox — проверь интернет и повтори команду."
		# Полоса хода: на медленной связи скачивание идёт минуты, и без неё
		# кажется, что всё зависло.
		curl -fL --retry 3 --progress-bar "$base/$asset" -o "$tmp/$asset" ||
			fail "Не удалось скачать claudebox — проверь интернет и повтори команду."
		want="$(awk -v f="$asset" '$2 == f || $2 == "*"f {print $1}' "$tmp/SHA256SUMS")"
		got="$(shasum -a 256 "$tmp/$asset" | awk '{print $1}')"
		[ -n "$want" ] && [ "$want" = "$got" ] ||
			fail "Скачанная программа не совпала с контрольной суммой — повтори команду."
		gunzip -c "$tmp/$asset" >"$tmp/claudebox" ||
			fail "Скачанная программа не распаковалась — повтори команду."
	fi
	chmod 755 "$tmp/claudebox"
	mv -f "$tmp/claudebox" "$dir/claudebox"

	# PATH пользователя: строка в профилях оболочек, если её там нет.
	line='export PATH="$HOME/.local/bin:$PATH" # claudebox'
	for rc in "$HOME/.zprofile" "$HOME/.bash_profile"; do
		if [ ! -f "$rc" ] || ! grep -q '# claudebox$' "$rc"; then
			printf '\n%s\n' "$line" >>"$rc"
		fi
	done
	say "✓ claudebox $("$dir/claudebox" version | awk '{print $2}') установлен: $dir/claudebox"
	say "  Команда claudebox заработает в новых окнах Терминала."

	if [ "${CLAUDEBOX_NO_SETUP:-}" = 1 ]; then
		return 0
	fi
	if ! (: </dev/tty) 2>/dev/null; then
		say "Запусти настройку в Терминале: $dir/claudebox setup"
		return 0
	fi
	say ""
	exec "$dir/claudebox" setup </dev/tty
}

claudebox_install "$@"
