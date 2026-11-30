# claudebox — запуск скрипта настройки сервера отдельно от сеанса SSH: обрыв
# связи (или Ctrl+C на компьютере) не прерывает его на середине установки
# пакетов. Скрипт приходит на вход, переменные — в CLAUDEBOX_ENV (строки
# export …). Вывод скрипта показывается, пока он идёт; код выхода — его.
# Повторный запуск ждёт, пока закончится прежний (flock).
set -eu
umask 022
mkdir -p /etc/claudebox /var/log/claudebox
cat >/etc/claudebox/setup.sh.tmp
mv /etc/claudebox/setup.sh.tmp /etc/claudebox/setup.sh
printf '%s\n' "${CLAUDEBOX_ENV:-}" >/etc/claudebox/setup.env
chmod 600 /etc/claudebox/setup.env
log="/var/log/claudebox/setup-$(date +%Y%m%d-%H%M%S)-$$.log"
ex="$log.exit"
: >"$log"
find /var/log/claudebox -name 'setup-*' -mtime +30 -delete 2>/dev/null || true
setsid bash -c '
	exec 9>/etc/claudebox/setup.lock
	flock -n 9 || { echo "@@step wait-previous"; flock 9; }
	. /etc/claudebox/setup.env
	bash /etc/claudebox/setup.sh
	echo $? >"$1"
' claudebox-setup "$ex" >>"$log" 2>&1 </dev/null &
pid=$!
tail -n +1 -f --pid="$pid" "$log" 2>/dev/null || true
wait "$pid" 2>/dev/null || true
exit "$(cat "$ex" 2>/dev/null || echo 1)"
