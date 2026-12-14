# VPNelka

Self-hosted панель-магазин для продавцов VPN: панель управления, биллинг,
Telegram-бот и страница подписки — в одном бинарнике.

> Поставил за 10 минут — и сразу продаёшь.

Статус: раннее развитие. План разработки — [PLAN.md](PLAN.md).

## Возможности

- **Магазин**: тарифы, заказы, оплата через ЮKassa (webhook с проверкой через API) или ручное подтверждение админом.
- **Ноды**: регистрация Xray-нод, раскатка/снятие VLESS-юзеров через gRPC API, автоматический reconcile.
- **Telegram-бот**: `/start` — покупка тарифа (inline-меню, ссылка на оплату), `/my` — активные подписки; после оплаты юзер получает готовый VLESS-конфиг и URL подписки.
- **Подписочная страница**: `GET /s/<uuid>` — base64-подписка для клиентов (Happ, v2rayNG) или HTML для браузера.
- **Автоматика**: автостоп истёкших подписок (1 мин), reconcile раскатки (5 мин).
- **Лицензирование**: HMAC-подписанные ключи со сроком действия.
- **Хранилище**: SQLite (WAL), без внешних зависимостей.

## Установка (Ubuntu/Debian, systemd)

```bash
make build
sudo ./install.sh          # ставит бинарник, юзера, systemd-сервис
sudo nano /etc/vpnelka/vpnelka.env   # заполнить конфиг
sudo systemctl restart vpnelka
curl http://127.0.0.1:8080/healthz   # {"status":"ok",...}
```

Обновление: `make build && sudo ./install.sh && sudo systemctl restart vpnelka` (перезапишет бинарник; БД не трогает — рестарт нужен, т.к. `enable --now` не перезапускает работающий сервис).
Удаление: `sudo ./install.sh --uninstall` (БД и конфиг остаются).

## Настройка ноды: транспорт и Reality

Ссылки, которые получает клиент, строятся из параметров **инбаунда** в панели.
`security=none` — открытый текст, годится для тестов; для прода нужен **reality** (VLESS + REALITY).

Порядок:

1. Сгенерируйте пару ключей: `vpnelka -reality-gen`
   (первая строка — приватный ключ в конфиг Xray, вторая — публичный в панель).
2. В Xray-ноде опишите инбаунд:
   ```json
   {"listen":"0.0.0.0","port":443,"protocol":"vless","tag":"vless-in",
    "settings":{"clients":[],"decryption":"none"},
    "streamSettings":{"network":"tcp","security":"reality",
     "realitySettings":{"dest":"www.cloudflare.com:443","serverNames":["www.cloudflare.com"],
      "privateKey":"<приватный ключ>","shortIds":["ab"]}}}
   ```
   `dest` должен отвечать с самой ноды (`curl -I https://www.cloudflare.com`) — иначе reality не поднимется.
3. В админке (вкладка «Инбаунды») создайте инбаунд: порт `443`, тег `vless-in`,
   security `reality`, sni `www.cloudflare.com`, fp `chrome`, pbk — публичный ключ, sid `ab`, flow `xtls-rprx-vision`.
   Форма не даст сохранить reality без pbk/sni.
4. Панель при выдаче подписки сама проверяет host ноды и transport-параметры:
   без них юзер не получит заведомо нерабочую ссылку.

`security=none` в ссылке означает, что трафик клиента до ноды не шифруется.

## Веб-админка

`http://<адрес-панели>/admin` — вход админ-токеном из `VPNELKA_ADMIN_TOKEN`:
просмотр заказов (с кнопкой ручного подтверждения оплаты), подписок (с трафиком),
нод и тарифов (создание тарифа формой).

## Конфигурация (окружение)

| Переменная | Назначение |
|---|---|
| `VPNELKA_HTTP_ADDR` | адрес HTTP (по умолч. 127.0.0.1:8080) |
| `VPNELKA_DB_PATH` | путь к SQLite-базе |
| `VPNELKA_ADMIN_TOKEN` | bearer-токен админ-API (`/api/...`) |
| `VPNELKA_TG_TOKEN` | токен Telegram-бота (@BotFather) |
| `VPNELKA_PUBLIC_URL` | публичный URL панели — **обязателен для прода**: попадает в ссылки подписки |
| `VPNELKA_ADMIN_TG` | (опц.) ваш Telegram-id: служебные алерты (оплаченный заказ без выдачи) |
| `VPNELKA_YK_SHOP_ID` / `VPNELKA_YK_SECRET` | ЮKassa магазин |
| `VPNELKA_LICENSE` / `VPNELKA_LICENSE_SECRET` | лицензионный ключ и секрет |

Секреты задаются через окружение — не храните их в репозитории.

## Лицензии

```bash
# владелец генерит ключ (срок до даты включительно):
VPNELKA_LICENSE_SECRET=... vpnelka -license-gen 2027-12-31
```

Без ключа панель работает в trial-режиме (полный функционал, отметка в healthz).

## Разработка

```bash
make build test
```

Живые интеграционные тесты Xray требуют бинарник `xray` в PATH (иначе пропускаются).
