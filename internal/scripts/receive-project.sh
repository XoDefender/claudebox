# claudebox — приём проекта на сервере. Вход — поток tar (проект под p/ и в
# конце отметка .claudebox-done). Проект распаковывается во временную папку
# рядом с ~/projects и только после полного успеха переименовывается в
# ~/projects/<имя>: обрыв связи не оставляет полупроекта под именем проекта.
#
# Аргументы: $1 — имя проекта в base64, $2 — 1, если проект с Windows,
# $3 — 1, если git на компьютере выписывает файлы с CRLF (core.autocrlf).
set -euo pipefail
name="$(printf '%s' "$1" | base64 -d)"
from_windows="${2:-0}"
crlf_checkout="${3:-0}"
projects="$HOME/projects"
dest="$projects/$name"
inc="$HOME/.claudebox/incoming"
mkdir -p "$projects" "$inc"
find "$inc" -mindepth 1 -maxdepth 1 -mmin +720 -exec rm -rf {} + 2>/dev/null || true
if [ -e "$dest" ]; then
	echo "@@exists"
	exit 4
fi
tmp="$(mktemp -d "$inc/move.XXXXXX")"
trap 'rm -rf "$tmp"' EXIT
trap 'exit 1' HUP INT TERM PIPE
if ! tar -x -f - -C "$tmp" --no-same-owner; then
	echo "@@broken"
	exit 3
fi
if [ ! -f "$tmp/.claudebox-done" ]; then
	echo "@@broken"
	exit 3
fi
src="$tmp/p"
mkdir -p "$src"

if [ -d "$src/.git" ] && command -v git >/dev/null 2>&1; then
	(
		cd "$src"
		tab="$(printf '\t')"
		# Права на запуск — по режиму файлов в git (на Windows их нет).
		if [ "$from_windows" = 1 ]; then
			git ls-files -s -z 2>/dev/null | while IFS= read -r -d '' e; do
				mode="${e%% *}"
				path="${e#*"$tab"}"
				if [ "$mode" = 100755 ] && [ -f "$path" ] && [ ! -L "$path" ]; then
					chmod +x "$path"
				fi
			done || true
		fi
		# Файлы, которые лежат с CRLF только из-за core.autocrlf (в git — LF),
		# приводятся к LF: так git status совпадает с компьютерным, а скрипты
		# bash работают. Если git компьютера CRLF не выписывает, CRLF — правка
		# ученика, и файл переезжает как есть; файлы с eol=crlf в атрибутах и
		# не текстовые — тоже.
		conv="$tmp/converted.list"
		: >"$conv"
		if [ "$crlf_checkout" = 1 ]; then
			git ls-files --eol -z 2>/dev/null | while IFS= read -r -d '' e; do
				info="${e%%"$tab"*}"
				path="${e#*"$tab"}"
				case "$info" in *eol=crlf* | *-text* | *binary*) continue ;; esac
				set -- $info
				if [ "${1:-}" = i/lf ] && [ "${2:-}" = w/crlf ] && [ -f "$path" ] && [ ! -L "$path" ]; then
					perl -pi -e 's/\r\n/\n/g' -- "$path"
					printf '%s\0' "$path" >>"$conv"
				fi
			done || true
		fi
		# В индексе с Windows записан размер файла с CRLF: при другом размере
		# git считает файл изменённым, не сверяя содержимое. Записи этих файлов
		# ставятся заново (без данных о размере) — git сверит содержимое.
		if [ -s "$conv" ]; then
			xargs -0 env GIT_LITERAL_PATHSPECS=1 git ls-files -s -z -- <"$conv" 2>/dev/null |
				git update-index -z --index-info 2>/dev/null || true
		fi
		echo "@@status-begin"
		git -c core.quotepath=false status --porcelain 2>/dev/null || true
		echo "@@status-end"
	)
fi
if [ -e "$dest" ]; then
	echo "@@exists"
	exit 4
fi
mv "$src" "$dest"
echo "@@moved"
