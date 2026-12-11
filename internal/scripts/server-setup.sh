#!/bin/bash
# claudebox — настройка сервера. Выполняется от root через «bash -s».
#
# Весь скрипт — одна функция, которая вызывается в последней строке с
# закрытым входом: оборванная загрузка не выполнится наполовину, а команды
# внутри (apt, curl | bash) не съедят остаток скрипта из stdin.
# Повторный запуск безопасен: каждый шаг сначала проверяет, сделан ли он.
#
# Строки «@@…» читает claudebox: шаги, факты, предупреждения. Остальной
# вывод уходит в журнал с техническими подробностями.
#
# Вход (переменные окружения):
#   CLAUDEBOX_PUBKEY        — открытый ключ claudebox этого компьютера
#   CLAUDEBOX_SSH_PORT      — порт SSH, по которому зашёл claudebox
#   CLAUDEBOX_BROWSER_IMAGE — образ браузера на сервере
#   CLAUDEBOX_SKIP_BROWSER  — 1: не скачивать образ браузера (живые тесты)
#   CLAUDEBOX_MODE          — browser: только браузер (без Node.js и лишних пакетов)

claudebox_setup() {
	set -euo pipefail
	export DEBIAN_FRONTEND=noninteractive NEEDRESTART_MODE=a NEEDRESTART_SUSPEND=1
	export LANG=C.UTF-8 LC_ALL=C.UTF-8

	ev() { printf '@@%s\n' "$*"; }
	APT=(apt-get -y -q -o DPkg::Lock::Timeout=900 -o Dpkg::Options::=--force-confdef -o Dpkg::Options::=--force-confold)
	STATE=/etc/claudebox
	SSH_PORT="${CLAUDEBOX_SSH_PORT:-22}"
	IMAGE="${CLAUDEBOX_BROWSER_IMAGE:-lscr.io/linuxserver/chromium:latest}"
	MODE="${CLAUDEBOX_MODE:-full}"
	ev "begin"

	# --- 1. Система: до любых изменений -------------------------------------
	if [ "$(id -u)" -ne 0 ]; then
		ev "fail not-root"
		exit 12
	fi
	local os_id="" os_ver="" pretty=""
	if [ -r /etc/os-release ]; then
		os_id="$(. /etc/os-release && printf '%s' "${ID:-}")"
		os_ver="$(. /etc/os-release && printf '%s' "${VERSION_ID:-}")"
		pretty="$(. /etc/os-release && printf '%s' "${PRETTY_NAME:-}")"
	fi
	# Ubuntu 22.04 и новее, Debian 12 и новее: новые выпуски проходят без
	# правки списка (тот же порог — в CheckOS).
	local os_major="${os_ver%%.*}"
	case "$os_major" in '' | *[!0-9]*) os_major=0 ;; esac
	case "$os_id" in
		ubuntu) [ "$os_major" -ge 22 ] ;;
		debian) [ "$os_major" -ge 12 ] ;;
		*) false ;;
	esac || {
		ev "unsupported-os ${pretty:-$(uname -sr)}"
		exit 10
	}
	local arch
	arch="$(uname -m)"
	case "$arch" in
		x86_64 | aarch64) ;;
		*)
			ev "unsupported-arch $arch"
			exit 11
			;;
	esac
	local mem_mb cpus disk_gb
	mem_mb="$(awk '/^MemTotal:/ {print int($2/1024)}' /proc/meminfo)"
	cpus="$(nproc)"
	disk_gb="$(df -Pk / | awk 'NR==2 {print int($2/1024/1024)}')"
	ev "facts os=$os_id-$os_ver arch=$arch mem_mb=$mem_mb cpus=$cpus disk_gb=$disk_gb"

	# --- 2. Снимок служб, открытых наружу, — до изменений файрвола ----------
	mkdir -p "$STATE"
	chmod 755 "$STATE"
	# Порты SSH: по которому зашёл claudebox и на которых слушает sshd (на
	# Ubuntu 24.04 его порт держит systemd — по имени процесса SSH не узнать).
	local ssh_ports
	mkdir -p /run/sshd
	ssh_ports="$(
		{
			echo "$SSH_PORT"
			/usr/sbin/sshd -T 2>/dev/null | awk '$1 == "port" {print $2}'
		} | sort -un | tr '\n' ' '
	)"
	if [ ! -f "$STATE/listening.snapshot" ]; then
		ss -H -tulnp 2>/dev/null | awk -v sshports=" $ssh_ports " '
			{
				proto = $1; local_ = $5; proc = $7
				n = split(local_, a, ":"); port = a[n]
				addr = substr(local_, 1, length(local_) - length(port) - 1)
				sub(/%.*/, "", addr); gsub(/[][]/, "", addr)
				if (addr ~ /^127\./ || addr == "::1" || addr ~ /^::ffff:127\./ || addr ~ /^fe80/) next
				if (proto == "udp" && (port == 68 || port == 546)) next
				if (proto == "tcp" && index(sshports, " " port " ")) next
				if (proc ~ /"sshd"/) next
				name = "-"
				if (match(proc, /\(\("[^"]+"/)) name = substr(proc, RSTART + 3, RLENGTH - 4)
				key = proto "/" port
				if (!(key in seen)) { seen[key] = 1; print proto, port, name }
			}' >"$STATE/listening.snapshot.tmp" || true
		mv "$STATE/listening.snapshot.tmp" "$STATE/listening.snapshot"
	fi

	# --- 3. Пакеты -------------------------------------------------------------
	ev "step packages"
	# Прежний запуск мог оборваться посреди dpkg — доводим его до конца.
	dpkg --configure -a >/dev/null 2>&1 || true
	local pkgs
	if [ "$MODE" = browser ]; then
		pkgs="curl ca-certificates gnupg python3 ufw"
	else
		pkgs="git tmux curl ca-certificates gnupg ffmpeg python3 python3-pip python3-venv build-essential ufw unzip jq rsync locales"
	fi
	local missing=""
	local p
	for p in $pkgs; do
		dpkg-query -W -f='${Status}' "$p" 2>/dev/null | grep -q "ok installed" || missing="$missing $p"
	done
	local need_docker=0
	command -v docker >/dev/null 2>&1 || need_docker=1
	if [ -n "$missing" ] || [ "$need_docker" = 1 ]; then
		"${APT[@]}" update
	fi
	if [ -n "$missing" ]; then
		# shellcheck disable=SC2086
		"${APT[@]}" install --no-install-recommends $missing
	fi
	ev "step docker"
	if [ "$need_docker" = 1 ]; then
		# Docker из пакетов системы — если он не старше 24: только с 24 порты
		# контейнеров в своих сетях (compose) можно закрыть от интернета
		# настройкой. Иначе (Debian 12) — Docker из официального репозитория.
		local cand
		cand="$(apt-cache policy docker.io 2>/dev/null | awk '/Candidate:/ {print $2}' | sed 's/^[0-9]*://' | cut -d. -f1)"
		if [ -n "$cand" ] && [ "$cand" != "(none)" ] && [ "${cand:-0}" -ge 24 ] 2>/dev/null; then
			if [ "$MODE" = browser ]; then
				"${APT[@]}" install --no-install-recommends docker.io
			else
				local compose=docker-compose
				if apt-cache show docker-compose-v2 >/dev/null 2>&1; then compose=docker-compose-v2; fi
				"${APT[@]}" install --no-install-recommends docker.io "$compose"
			fi
		else
			local codename
			codename="$(. /etc/os-release && printf '%s' "${VERSION_CODENAME:-}")"
			install -m 0755 -d /etc/apt/keyrings
			curl -fsSL "https://download.docker.com/linux/$os_id/gpg" -o /etc/apt/keyrings/docker.asc
			chmod a+r /etc/apt/keyrings/docker.asc
			printf 'deb [arch=%s signed-by=/etc/apt/keyrings/docker.asc] https://download.docker.com/linux/%s %s stable\n' \
				"$(dpkg --print-architecture)" "$os_id" "$codename" >/etc/apt/sources.list.d/docker.list
			"${APT[@]}" update
			if [ "$MODE" = browser ]; then
				"${APT[@]}" install --no-install-recommends docker-ce docker-ce-cli containerd.io
			else
				"${APT[@]}" install --no-install-recommends docker-ce docker-ce-cli containerd.io docker-buildx-plugin docker-compose-plugin
			fi
		fi
	elif [ "$MODE" != browser ] && ! docker compose version >/dev/null 2>&1 && ! command -v docker-compose >/dev/null 2>&1; then
		"${APT[@]}" install --no-install-recommends docker-compose-v2 ||
			"${APT[@]}" install --no-install-recommends docker-compose-plugin ||
			"${APT[@]}" install --no-install-recommends docker-compose || true
	fi
	systemctl enable --now docker >/dev/null 2>&1 || systemctl start docker || true

	if [ "$MODE" != browser ]; then
		ev "step node"
		local node_major=0
		if command -v node >/dev/null 2>&1; then
			node_major="$(node -p 'process.versions.node.split(".")[0]' 2>/dev/null || echo 0)"
		fi
		if [ "$node_major" -lt 20 ]; then
			curl -fsSL https://deb.nodesource.com/setup_lts.x -o /tmp/claudebox-nodesource.sh
			bash /tmp/claudebox-nodesource.sh
			rm -f /tmp/claudebox-nodesource.sh
			"${APT[@]}" install nodejs
		fi

		# Язык системы — UTF-8: tmux и Claude рисуют русские буквы и рамки.
		if ! grep -qs '^LANG=' /etc/default/locale; then
			update-locale LANG=C.UTF-8 >/dev/null 2>&1 || echo 'LANG=C.UTF-8' >>/etc/default/locale
		fi
	fi

	# --- 4. Подкачка ----------------------------------------------------------
	ev "step swap"
	if [ -z "$(swapon --show --noheadings 2>/dev/null)" ] && ! systemd-detect-virt -cq 2>/dev/null; then
		local swap_gb=4
		local free_gb
		free_gb="$(df -Pk / | awk 'NR==2 {print int($4/1024/1024)}')"
		if [ "$free_gb" -lt 8 ]; then
			swap_gb=1
		elif [ "$free_gb" -lt 20 ]; then
			swap_gb=2
		fi
		if [ ! -f /swapfile ]; then
			fallocate -l "${swap_gb}G" /swapfile 2>/dev/null || dd if=/dev/zero of=/swapfile bs=1M count=$((swap_gb * 1024)) status=none
			chmod 600 /swapfile
			mkswap /swapfile >/dev/null
		fi
		if swapon /swapfile 2>/dev/null; then
			grep -q '^/swapfile ' /etc/fstab || echo '/swapfile none swap sw 0 0' >>/etc/fstab
		else
			rm -f /swapfile
			ev "warn swap-unavailable"
		fi
	fi

	# --- 5. Пользователь dev ---------------------------------------------------
	ev "step user"
	if ! id dev >/dev/null 2>&1; then
		useradd -m -s /bin/bash dev
	fi
	getent group docker >/dev/null && usermod -aG docker dev
	getent group sudo >/dev/null && usermod -aG sudo dev
	printf 'dev ALL=(ALL) NOPASSWD:ALL\n' >/etc/sudoers.d/90-claudebox-dev.tmp
	chmod 440 /etc/sudoers.d/90-claudebox-dev.tmp
	if visudo -cf /etc/sudoers.d/90-claudebox-dev.tmp >/dev/null; then
		mv /etc/sudoers.d/90-claudebox-dev.tmp /etc/sudoers.d/90-claudebox-dev
	else
		rm -f /etc/sudoers.d/90-claudebox-dev.tmp
	fi
	local devhome
	devhome="$(getent passwd dev | cut -d: -f6)"
	install -d -m 700 -o dev -g dev "$devhome/.ssh"
	install -d -m 755 -o dev -g dev "$devhome/projects"
	local ak="$devhome/.ssh/authorized_keys"
	touch "$ak"
	add_key() {
		local line="$1" blob
		blob="$(printf '%s\n' "$line" | awk '{print $2}')"
		[ -n "$blob" ] || return 0
		grep -qF -- "$blob" "$ak" && return 0
		if [ -s "$ak" ] && [ -n "$(tail -c1 "$ak")" ]; then echo >>"$ak"; fi
		printf '%s\n' "$line" >>"$ak"
	}
	# Ключи root переносятся dev (только строки без ограничений command=…).
	if [ -f /root/.ssh/authorized_keys ]; then
		local line
		while IFS= read -r line || [ -n "$line" ]; do
			case "$line" in
				ssh-ed25519\ * | ssh-rsa\ * | ecdsa-sha2-*\ * | sk-*\ *) add_key "$line" ;;
			esac
		done </root/.ssh/authorized_keys
	fi
	if [ -n "${CLAUDEBOX_PUBKEY:-}" ]; then add_key "$CLAUDEBOX_PUBKEY"; fi
	chown dev:dev "$ak"
	chmod 600 "$ak"

	# Claude Code ставится от имени dev в ~/.local/bin; ссылка делает его
	# доступным и в командах без входа в оболочку.
	if [ "$MODE" != browser ] && { [ ! -e /usr/local/bin/claude ] || [ -L /usr/local/bin/claude ]; }; then
		ln -sfn "$devhome/.local/bin/claude" /usr/local/bin/claude
	fi

	# --- 6. Docker публикует порты только на петле ------------------------------
	ev "step docker-loopback"
	local docker_ver docker_major
	docker_ver="$(docker version -f '{{.Server.Version}}' 2>/dev/null || true)"
	docker_major="$(printf '%s' "$docker_ver" | cut -d. -f1)"
	case "$docker_major" in '' | *[!0-9]*) docker_major=0 ;; esac
	if [ -n "$docker_ver" ] && [ "$docker_major" -lt 24 ]; then
		# Docker ученика, стоявший до установки, не меняем — только предупреждаем.
		ev "warn docker-old ${docker_ver:-?}"
	fi
	local dj_state
	dj_state="$(
		python3 - "$docker_major" <<'PY'
import json, os, sys
path = "/etc/docker/daemon.json"
major = int(sys.argv[1] or 0) if sys.argv[1].isdigit() else 0
try:
    with open(path) as f:
        text = f.read()
    cfg = json.loads(text) if text.strip() else {}
except FileNotFoundError:
    cfg = {}
except ValueError:
    print("invalid")
    sys.exit(0)
changed = False
# first — порты на петлю переводятся впервые: только тогда контейнеры без
# явного адреса публиковали порты наружу, и их надо закрепить открытыми.
# Позже такие контейнеры создавал уже ученик — на петле, и трогать их нельзя.
first = cfg.get("ip") != "127.0.0.1"
if first:
    cfg["ip"] = "127.0.0.1"
    changed = True
if major >= 24:
    opts = cfg.setdefault("default-network-opts", {}).setdefault("bridge", {})
    if opts.get("com.docker.network.bridge.host_binding_ipv4") != "127.0.0.1":
        opts["com.docker.network.bridge.host_binding_ipv4"] = "127.0.0.1"
        changed = True
if changed:
    os.makedirs("/etc/docker", exist_ok=True)
    with open(path + ".tmp", "w") as f:
        json.dump(cfg, f, indent=2)
        f.write("\n")
    os.replace(path + ".tmp", path)
    print("changed-first" if first else "changed")
else:
    print("same")
PY
	)"
	case "$dj_state" in
		invalid) ev "warn docker-daemon-json-invalid" ;;
		changed | changed-first)
			# Контейнеры, которые до установки публиковали порты наружу
			# (например, свой VPN), остаются открытыми: их адрес публикации
			# закрепляется явно. Только при первом переводе на петлю.
			local running pin root_dir id kept ids=""
			running="$(docker ps -q 2>/dev/null || true)"
			pin=""
			kept=""
			if [ "$dj_state" = changed-first ]; then ids="$(docker ps -aq 2>/dev/null || true)"; fi
			for id in $ids; do
				if docker inspect -f '{{json .HostConfig.PortBindings}}' "$id" 2>/dev/null | grep -q '"HostIp":""'; then
					pin="$pin $id"
					# имя|порт:порт/протокол,…|файл compose — что сказать ученику.
					kept="$kept$(docker inspect -f '{{.Name}}|{{range $p, $b := .HostConfig.PortBindings}}{{range $b}}{{if not .HostIp}}{{.HostPort}}:{{$p}},{{end}}{{end}}{{end}}|{{index .Config.Labels "com.docker.compose.project.config_files"}}' "$id" 2>/dev/null || true)
"
				fi
			done
			if [ -n "$pin" ]; then
				root_dir="$(docker info -f '{{.DockerRootDir}}' 2>/dev/null || echo /var/lib/docker)"
				systemctl stop docker.socket docker >/dev/null 2>&1 || true
				for id in $pin; do
					python3 - "$root_dir/containers/$(docker_full_id "$id" "$root_dir")/hostconfig.json" <<'PY' || true
import json, sys, os
path = sys.argv[1]
with open(path) as f:
    cfg = json.load(f)
for binds in (cfg.get("PortBindings") or {}).values():
    for b in binds or []:
        if not b.get("HostIp"):
            b["HostIp"] = "0.0.0.0"
with open(path + ".tmp", "w") as f:
    json.dump(cfg, f)
os.replace(path + ".tmp", path)
PY
				done
				# Запоминаются на сервере: настройку могут оборвать, и ученик
				# должен услышать о них при следующем запуске.
				printf '%s' "$kept" | while IFS= read -r line; do
					[ -n "$line" ] || continue
					grep -qxF -- "$line" "$STATE/docker-kept" 2>/dev/null || printf '%s\n' "$line" >>"$STATE/docker-kept"
				done
				systemctl start docker
			else
				systemctl restart docker
			fi
			for id in $running; do docker start "$id" >/dev/null 2>&1 || true; done
			;;
	esac

	if [ -s "$STATE/docker-kept" ]; then
		while IFS= read -r line; do
			if [ -n "$line" ]; then ev "docker-kept $line"; fi
		done <"$STATE/docker-kept"
	fi

	# --- 7. Файрвол: SSH и службы из снимка ------------------------------------
	ev "step firewall"
	local was_active=0
	ufw status 2>/dev/null | grep -q '^Status: active' && was_active=1
	local p_
	for p_ in $ssh_ports; do
		ufw allow "$p_/tcp" comment 'claudebox ssh' >/dev/null
	done
	local proto port name
	while read -r proto port name; do
		[ -n "${port:-}" ] || continue
		ufw allow "$port/$proto" comment "claudebox keep $name" >/dev/null
		ev "keep-open $proto $port $name"
	done <"$STATE/listening.snapshot"
	if [ "$was_active" = 0 ]; then
		ufw default deny incoming >/dev/null
		ufw default allow outgoing >/dev/null
		ufw --force enable >/dev/null
	fi

	# --- 10. Образ браузера на сервере -----------------------------------------
	if [ "${CLAUDEBOX_SKIP_BROWSER:-}" != 1 ]; then
		ev "step browser-image"
		docker image inspect "$IMAGE" >/dev/null 2>&1 || docker pull -q "$IMAGE" >/dev/null
	fi

	ev "home $devhome"
	ev "done"
}

# docker_full_id — полный id контейнера (папка в каталоге Docker).
docker_full_id() {
	local short="$1" root="$2" d
	for d in "$root"/containers/"$short"*; do
		[ -d "$d" ] && basename "$d" && return 0
	done
	printf '%s\n' "$short"
}

claudebox_setup </dev/null
