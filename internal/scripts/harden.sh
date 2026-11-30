#!/bin/bash
# claudebox — вход на сервер только по ключу. Выполняется от root (через sudo
# от dev) и только после того, как claudebox вошёл как dev по ключу: иначе
# можно запереть ученика снаружи.

claudebox_harden() {
	set -euo pipefail
	ev() { printf '@@%s\n' "$*"; }
	local conf=/etc/ssh/sshd_config.d/00-claudebox.conf
	mkdir -p /etc/ssh/sshd_config.d
	cat >"$conf.tmp" <<'CONF'
# claudebox: вход только по ключу, root по SSH не входит.
# Файл стоит первым (00-): в sshd выигрывает первое значение.
PasswordAuthentication no
KbdInteractiveAuthentication no
PermitRootLogin no
# Соединение уснувшего или пропавшего компьютера закрывается через 3 минуты
# (иначе туннель к браузеру на сервере держится часами). Сессии в tmux
# от этого не прерываются.
ClientAliveInterval 30
ClientAliveCountMax 6
CONF
	mv "$conf.tmp" "$conf"
	if ! grep -Eq '^[[:space:]]*Include[[:space:]]+/etc/ssh/sshd_config\.d/\*\.conf' /etc/ssh/sshd_config; then
		cp /etc/ssh/sshd_config /etc/ssh/sshd_config.claudebox.bak
		{ echo 'Include /etc/ssh/sshd_config.d/*.conf'; cat /etc/ssh/sshd_config.claudebox.bak; } >/etc/ssh/sshd_config
	fi
	mkdir -p /run/sshd
	if ! /usr/sbin/sshd -t; then
		rm -f "$conf"
		ev "harden-failed config"
		exit 20
	fi
	systemctl reload ssh 2>/dev/null || systemctl reload sshd 2>/dev/null || systemctl restart ssh 2>/dev/null || systemctl restart sshd 2>/dev/null || true
	local eff
	eff="$(/usr/sbin/sshd -T 2>/dev/null | tr 'A-Z' 'a-z')"
	if printf '%s\n' "$eff" | grep -qx 'passwordauthentication no' && printf '%s\n' "$eff" | grep -qx 'permitrootlogin no'; then
		ev "hardened"
	else
		ev "harden-failed effective"
		exit 21
	fi
}

claudebox_harden </dev/null
