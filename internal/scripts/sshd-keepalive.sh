#!/bin/bash
# claudebox — настройка sshd: соединение уснувшего или пропавшего компьютера
# закрывается через 3 минуты (иначе туннель к браузеру на сервере держится
# часами). Вход root и вход по паролю не трогаются: ими пользуются панели
# вроде Amnezia. Выполняется от root (через sudo от dev).

claudebox_keepalive() {
	set -euo pipefail
	ev() { printf '@@%s\n' "$*"; }
	local conf=/etc/ssh/sshd_config.d/00-claudebox.conf
	mkdir -p /etc/ssh/sshd_config.d
	cat >"$conf.tmp" <<'CONF'
# claudebox: соединение уснувшего или пропавшего компьютера закрывается через
# 3 минуты. Сессии в tmux от этого не прерываются. Вход root и вход по паролю
# claudebox не трогает.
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
		ev "keepalive-failed config"
		exit 20
	fi
	systemctl reload ssh 2>/dev/null || systemctl reload sshd 2>/dev/null || systemctl restart ssh 2>/dev/null || systemctl restart sshd 2>/dev/null || true
	ev "keepalive"
}

claudebox_keepalive </dev/null
