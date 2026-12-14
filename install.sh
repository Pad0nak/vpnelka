#!/usr/bin/env bash
# install.sh — установка VPNelka на сервер (systemd + бинарник).
# Использование:
#   sudo ./install.sh                    — установка/обновление
#   sudo ./install.sh --uninstall        — удаление (БД не трогаем)
set -euo pipefail

BIN_SRC="$(cd "$(dirname "$0")" && pwd)/vpnelka"
INSTALL_DIR="/opt/vpnelka"
DATA_DIR="/var/lib/vpnelka"
CONF_DIR="/etc/vpnelka"
UNIT="/etc/systemd/system/vpnelka.service"
SERVICE_USER="vpnelka"

if [[ "${1:-}" == "--uninstall" ]]; then
  systemctl stop vpnelka 2>/dev/null || true
  systemctl disable vpnelka 2>/dev/null || true
  rm -f "$UNIT" "$INSTALL_DIR/vpnelka"
  systemctl daemon-reload
  echo "VPNelka удалена. БД и конфиг оставлены: $DATA_DIR, $CONF_DIR"
  exit 0
fi

[[ -f "$BIN_SRC" ]] || { echo "Ошибка: $BIN_SRC не найден — сначала 'make build'"; exit 1; }

# Пользователь сервиса
if ! id "$SERVICE_USER" &>/dev/null; then
  useradd --system --home "$INSTALL_DIR" --shell /usr/sbin/nologin "$SERVICE_USER"
fi

install -d -o "$SERVICE_USER" -g "$SERVICE_USER" -m 0750 "$INSTALL_DIR" "$DATA_DIR" "$CONF_DIR"
install -o root -g root -m 0755 "$BIN_SRC" "$INSTALL_DIR/vpnelka"

# Конфиг-окружение: не перезаписываем существующий
ENV_FILE="$CONF_DIR/vpnelka.env"
if [[ ! -f "$ENV_FILE" ]]; then
  cat > "$ENV_FILE" <<'EOF'
# Конфигурация VPNelka (окружение). Заполните и перезапустите: systemctl restart vpnelka
VPNELKA_HTTP_ADDR=127.0.0.1:8080
VPNELKA_DB_PATH=/var/lib/vpnelka/vpnelka.db

# Административный API (сгенерируйте: openssl rand -hex 24)
VPNELKA_ADMIN_TOKEN=

# Telegram-бот (@BotFather)
VPNELKA_TG_TOKEN=
VPNELKA_PUBLIC_URL=
# Ваш Telegram-id для алертов (опционально)
VPNELKA_ADMIN_TG=

# ЮKassa (магазин)
VPNELKA_YK_SHOP_ID=
VPNELKA_YK_SECRET=

# Лицензия
VPNELKA_LICENSE=
VPNELKA_LICENSE_SECRET=
EOF
  chmod 0600 "$ENV_FILE"
  echo "Создан конфиг $ENV_FILE — заполните значения."
fi

cat > "$UNIT" <<EOF
[Unit]
Description=VPNelka — VPN shop panel (Xray panel + billing + bot)
After=network-online.target
Wants=network-online.target

[Service]
User=$SERVICE_USER
Group=$SERVICE_USER
EnvironmentFile=$ENV_FILE
ExecStart=$INSTALL_DIR/vpnelka
WorkingDirectory=$DATA_DIR
Restart=on-failure
RestartSec=3
# SQLite нуждается только в fs-доступе
ReadWritePaths=$DATA_DIR

[Install]
WantedBy=multi-user.target
EOF

systemctl daemon-reload
systemctl enable --now vpnelka 2>/dev/null || systemctl restart vpnelka

echo
echo "Готово. Статус: systemctl status vpnelka"
echo "Проверка: curl http://127.0.0.1:8080/healthz"
echo "Конфиг:   $ENV_FILE  (заполните и: systemctl restart vpnelka)"
