# claudebox — факты о сервере для строки над меню и «Проверить».
# Печатает строки ключ=значение. $1 = quick — без медленных проверок.
export PATH="$HOME/.local/bin:/usr/local/bin:$PATH"
mode="${1:-full}"
UA='Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0 Safari/537.36'
tmo() { if command -v timeout >/dev/null 2>&1; then timeout "$@"; else shift; "$@"; fi; }
one() { tr '\r\n' '  '; }

v="$(tmo 20 claude --version 2>/dev/null | head -1)"
printf 'claude_version=%s\n' "$v"
if [ -s "$HOME/.claude/.credentials.json" ]; then echo 'credentials=1'; else echo 'credentials=0'; fi
printf 'account_email=%s\n' "$(grep -o '"emailAddress"[[:space:]]*:[[:space:]]*"[^"]*"' "$HOME/.claude.json" 2>/dev/null | head -1 | sed 's/.*"\([^"]*\)"$/\1/')"
printf 'trace=%s\n' "$(tmo 10 curl -sS --max-time 8 https://claude.ai/cdn-cgi/trace 2>/dev/null | one)"
if [ "$mode" = quick ]; then
	exit 0
fi
if [ -n "$v" ]; then
	printf 'auth_status=%s\n' "$(tmo 30 claude auth status 2>/dev/null | one)"
fi
printf 'reach=%s\n' "$(tmo 20 curl -sS -o /dev/null -D - --max-time 15 -A "$UA" https://claude.ai/login 2>/dev/null | grep -iE '^(HTTP/|location:|cf-mitigated:)' | one)"
printf 'mem=%s\n' "$(awk '/^MemTotal:/ {t=$2} /^MemAvailable:/ {a=$2} /^SwapTotal:/ {s=$2} END {print t+0, a+0, s+0}' "${CLAUDEBOX_MEMINFO:-/proc/meminfo}" 2>/dev/null)"
printf 'disk=%s\n' "$(df -Pk "$HOME" 2>/dev/null | awk 'NR==2 {print $2, $4}')"
printf 'cpus=%s\n' "$(nproc 2>/dev/null || getconf _NPROCESSORS_ONLN 2>/dev/null)"
printf 'vscode_ext=%s\n' "$(ls -1 "$HOME/.vscode-server/extensions" 2>/dev/null | grep -i '^anthropic\.claude-code' | head -1)"
printf 'helpers=%s\n' "$(cat "$HOME/.claudebox/helpers.sum" 2>/dev/null)"
tools=""
for t in git docker node npm tmux ffmpeg python3; do
	command -v "$t" >/dev/null 2>&1 || tools="$tools $t"
done
printf 'missing_tools=%s\n' "${tools# }"
if docker info >/dev/null 2>&1; then echo 'docker_ok=1'; else echo 'docker_ok=0'; fi
