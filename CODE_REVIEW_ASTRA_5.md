# Очередное ревью vpnelka — Astra

Дата: 2026-12-30.

Репозиторий: `/home/pad0nak/projects/vpnelka`.

Проверенный коммит: `865a84f` (`f5cf397..865a84f`).

Рабочее дерево проекта чистое, `HEAD` совпадает с `origin/main`.

## Вывод

Исправление из `CODE_REVIEW_ASTRA_4.md` корректно отделяет время lease от `paid_at`: два последовательных claim-а старого оплаченного заказа больше не выигрывают оба, свежий claim не перехватывается, а stale claim восстанавливается через reconcile.

Остаётся миграционный дефект. Заказы, которые успели застрять в `granted=-1` до применения миграции `0008`, получают `grant_claimed_at=''`. Новый `ListUngranted` требует непустой lease для stale-записей, поэтому такие legacy-заказы не выбираются billing reconcile и остаются без выдачи навсегда.

## Основное замечание

### 1. [P1] Legacy `granting` без `grant_claimed_at` исчезает из reconcile

Места: `internal/store/migrations/0008_grant_lease.sql:3`, `internal/store/billing.go:296–313`.

Миграция добавляет колонку с пустым значением:

```sql
ALTER TABLE orders ADD COLUMN grant_claimed_at TEXT NOT NULL DEFAULT '';
```

После этого `ListUngranted` выбирает зависшие claims только при условии:

```sql
granted=-1 AND grant_claimed_at <> '' AND grant_claimed_at < ?
```

Поэтому существующий заказ со статусами `paid`, `granted=-1`, `grant_claimed_at=''` не попадает в список reconcile. Синтетическая проверка на текущем HEAD это подтверждает: `ListUngranted` возвращает ноль записей для такого заказа.

Нужна миграционная стратегия для уже существующих claims: backfill `grant_claimed_at` из доступного времени создания/оплаты с явной пометкой риска, отдельный статус ручного reconcile либо fallback в `ListUngranted` для `granted=-1` без lease. Без этого исправление защищает новые claims, но оставляет необработанными заказы, зависшие между версиями схемы.

## Статус исправлений прошлых отчётов

| Пункт | Статус |
|---|---|
| Неоднозначный результат внешнего списания | Исправлено |
| Потеря локального payment после списания | Исправлено через provider payment ID и reconcile |
| Повторная проводка после `MarkSucceeded` | Исправлено через `finishOrder` |
| Billing reconcile в production wiring | Исправлено |
| Race в тесте autopay | Исправлено |
| Повторный свежий `ClaimGrant` старого заказа | Исправлено отдельным lease |
| Stale claim после миграции из версии 0007 | Не исправлено |

## Проверки

- `go test ./...` — успешно.
- `go test -race ./...` — успешно.
- `go vet ./...` — успешно.
- `go build ./...` — успешно.
- Тесты двух claim-ов, свежего claim-а и stale recovery проходят.
- Дополнительный синтетический сценарий подтвердил, что legacy `granted=-1` с пустым lease не виден `ListUngranted`.
- Рабочее дерево: `main...origin/main`.
- Реальные платежи, webhook-запросы, Telegram-отправки и production-ноды не выполнялись.

## Приоритет исправления

1. Добавить backfill/fallback для `granted=-1` с пустым `grant_claimed_at` и отдельно проверить уже существующие базы после миграции `0008`.
