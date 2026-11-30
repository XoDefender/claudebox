# Одноразовый «VPS» для живых тестов claudebox: Ubuntu с systemd и sshd,
# вход root по паролю, как у свежего сервера от провайдера. Плюс две службы,
# открытые наружу до установки (как свой VPN), — их claudebox должен оставить.
ARG BASE=ubuntu:24.04
FROM ${BASE}
ENV DEBIAN_FRONTEND=noninteractive
RUN apt-get update && apt-get install -y --no-install-recommends \
      systemd systemd-sysv openssh-server sudo iproute2 netcat-openbsd curl ca-certificates \
    && rm -rf /var/lib/apt/lists/* \
    && echo 'root:claudebox-root-pass' | chpasswd \
    && mkdir -p /etc/ssh/sshd_config.d \
    && printf 'PermitRootLogin yes\nPasswordAuthentication yes\n' > /etc/ssh/sshd_config.d/50-cloud-init.conf \
    && systemctl enable ssh \
    && printf '[Unit]\nDescription=fake vpn\n[Service]\nExecStart=/bin/nc -klu 0.0.0.0 51820\n[Install]\nWantedBy=multi-user.target\n' > /etc/systemd/system/fakevpn.service \
    && printf '[Unit]\nDescription=fake panel\n[Service]\nExecStart=/bin/nc -kl 0.0.0.0 8443\n[Install]\nWantedBy=multi-user.target\n' > /etc/systemd/system/fakepanel.service \
    && systemctl enable fakevpn fakepanel
STOPSIGNAL SIGRTMIN+3
CMD ["/sbin/init"]
