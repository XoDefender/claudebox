# claudebox — приём настройки Claude. Вход — поток tar с файлами (скиллы,
# агенты, команды, стили, CLAUDE.md) и отметкой конца. Файлы кладутся в
# ~/.claude с заменой по имени только после полного приёма; на сервере ничего
# не удаляется.
set -euo pipefail
dst="$HOME/.claude"
inc="$HOME/.claudebox/incoming"
mkdir -p "$dst" "$inc"
tmp="$(mktemp -d "$inc/claude.XXXXXX")"
trap 'rm -rf "$tmp"' EXIT
trap 'exit 1' HUP INT TERM PIPE
if ! tar -x -f - -C "$tmp" --no-same-owner || [ ! -f "$tmp/.claudebox-done" ]; then
	echo "@@broken"
	exit 3
fi
rm -f "$tmp/.claudebox-done"
mkdir -p "$tmp/p"
cp -R "$tmp/p/." "$dst/"
echo "@@done"
