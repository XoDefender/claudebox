# claudebox — факты о сервере для строки над меню и «Проверить».
# Печатает строки ключ=значение. $1: quick — без медленных проверок,
# reach — только пускает ли Claude адрес сервера (перед входом).
export PATH="$HOME/.local/bin:/usr/local/bin:$PATH"
mode="${1:-full}"
tmo() { if command -v timeout >/dev/null 2>&1; then timeout "$@"; else shift; "$@"; fi; }
one() { tr '\r\n' '  '; }

# reach — «код тип_ошибки» ответа API Anthropic на запрос без ключа: из
# страны, где Claude доступен, — 401 authentication_error, из закрытой —
# 403 forbidden; 403 без ответа API — адрес закрыт Cloudflare. Сам claude.ai
# для проверки не годится: он показывает проверку любому curl.
reach() {
	local out
	out="$(tmo 20 curl -sS --max-time 15 -w '\n%{http_code}' -X POST -H 'content-type: application/json' -d '{}' https://api.anthropic.com/v1/messages 2>/dev/null)"
	printf '%s %s\n' "$(printf '%s' "$out" | tail -n 1)" \
		"$(printf '%s' "$out" | grep -o '"type" *: *"[a-z_]*"' | tail -n 1 | sed 's/.*"\([a-z_]*\)"$/\1/')"
}
trace() { tmo 10 curl -sS --max-time 8 https://claude.ai/cdn-cgi/trace 2>/dev/null | one; }

if [ "$mode" = reach ]; then
	printf 'reach=%s\n' "$(reach)"
	printf 'trace=%s\n' "$(trace)"
	exit 0
fi

v="$(tmo 20 claude --version 2>/dev/null | head -1)"
printf 'claude_version=%s\n' "$v"
if [ -s "$HOME/.claude/.credentials.json" ]; then echo 'credentials=1'; else echo 'credentials=0'; fi
printf 'account_email=%s\n' "$(grep -o '"emailAddress"[[:space:]]*:[[:space:]]*"[^"]*"' "$HOME/.claude.json" 2>/dev/null | head -1 | sed 's/.*"\([^"]*\)"$/\1/')"
# План подписки, с которым Claude Code вошёл (только он, без данных входа).
printf 'plan=%s\n' "$(grep -o '"subscriptionType"[[:space:]]*:[[:space:]]*"[^"]*"' "$HOME/.claude/.credentials.json" 2>/dev/null | head -1 | sed 's/.*"\([^"]*\)"$/\1/')"
printf 'trace=%s\n' "$(trace)"
if [ "$mode" = quick ]; then
	exit 0
fi
if [ -n "$v" ]; then
	printf 'auth_status=%s\n' "$(tmo 30 claude auth status 2>/dev/null | one)"
fi
printf 'reach=%s\n' "$(reach)"
printf 'mem=%s\n' "$(awk '/^MemTotal:/ {t=$2} /^MemAvailable:/ {a=$2} /^SwapTotal:/ {s=$2} END {print t+0, a+0, s+0}' "${CLAUDEBOX_MEMINFO:-/proc/meminfo}" 2>/dev/null)"
printf 'disk=%s\n' "$(df -Pk "$HOME" 2>/dev/null | awk 'NR==2 {print $2, $4}')"
printf 'cpus=%s\n' "$(nproc 2>/dev/null || getconf _NPROCESSORS_ONLN 2>/dev/null)"
printf 'vscode_ext=%s\n' "$(ls -1 "$HOME/.vscode-server/extensions" 2>/dev/null | grep -i '^anthropic\.claude-code' | head -1)"
# kept_lost — службы, открытые наружу до установки (снимок claudebox), которые
# теперь слушают только на петле сервера: например, контейнер VPN пересоздали
# без явного адреса 0.0.0.0.
snap="${CLAUDEBOX_SNAPSHOT:-/etc/claudebox/listening.snapshot}"
lost=""
if [ -r "$snap" ] && command -v ss >/dev/null 2>&1; then
	listen="$(ss -H -tuln 2>/dev/null | awk '{print $1, $5}')"
	while read -r proto port _; do
		[ -n "${port:-}" ] || continue
		addrs="$(printf '%s\n' "$listen" | awk -v p="$proto" -v port="$port" '
			$1 == p { n = split($2, a, ":"); if (a[n] == port) print substr($2, 1, length($2) - length(port) - 1) }')"
		[ -n "$addrs" ] || continue # служба не запущена — не наше дело
		if ! printf '%s\n' "$addrs" | grep -qvE '^(127\.|\[?::1\]?$|\[?::ffff:127\.)'; then
			lost="$lost $port/$proto"
		fi
	done <"$snap"
fi
printf 'kept_lost=%s\n' "${lost# }"
tools=""
for t in git docker node npm tmux ffmpeg python3; do
	command -v "$t" >/dev/null 2>&1 || tools="$tools $t"
done
printf 'missing_tools=%s\n' "${tools# }"
if docker info >/dev/null 2>&1; then echo 'docker_ok=1'; else echo 'docker_ok=0'; fi
