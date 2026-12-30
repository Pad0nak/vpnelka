# Очередное ревью vpnelka — Astra

Дата: 2026-12-30.

Репозиторий: `/home/pad0nak/projects/vpnelka`.

Проверенный коммит: `0e7c5a0` (`b8d4be3..0e7c5a0`).

Рабочее дерево проекта чистое, `HEAD` совпадает с `origin/main`.

## Вывод

Исправления из `CODE_REVIEW_ASTRA_2.md` закрывают основные предыдущие сценарии: неоднозначный результат `Pay` сохраняет pending-заказ и idempotency key, provider payment ID записывается на заказ до создания локального payment, billing reconcile подключён в часовой цикл, выдача заказа стала повторяемой, а race в тесте автоплатежа устранён.

Остаётся дефект в восстановлении устаревшего claim выдачи. `ListUngranted` специально выбирает оплаченные заказы с `granted=granting`, если они застряли более десяти минут, но `finishOrder` затем вызывает `ClaimGrant`, который принимает переход только из `granted=0`. После сбоя процесса между claim и фактической выдачей такой заказ не может быть повторно захвачен и остаётся невыполненным.

## Основное замечание

### 1. [P1] Stale `granting` выбирается reconcile, но никогда не переходит к повторной выдаче

Места: `internal/store/billing.go:247–267`, `internal/store/billing.go:290–303`, `internal/service/billing.go:99–134`.

`ClaimGrant` выполняет только:

```sql
UPDATE orders SET granted=-1
WHERE id=? AND granted=0
```

При этом `ListUngranted` включает старые записи с `granted=-1`:

```sql
granted=0 OR (granted=-1 AND paid_at < now-10min)
```

`Billing.Reconcile` передаёт такую запись в `finishOrder`, но `ClaimGrant` возвращает `false`, потому что значение уже `-1`. `finishOrder` считает это конкурентным claim и возвращает `nil`. Заказ остаётся `paid, granting` навсегда, несмотря на регулярный reconcile.

Сценарий возникает, если процесс завершился после `ClaimGrant`, но до `grantTariff` или `MarkGranted`. Нужно атомарно забирать как `granted=0`, так и просроченный `granted=-1` с условием по времени claim, либо при reconcile сначала переводить stale claim в `0`, а затем повторно захватывать его. Время claim должно храниться отдельно или использоваться вместе с `paid_at` только при чётко определённой модели восстановления.

## Статус исправлений прошлого отчёта

| Пункт | Статус |
|---|---|
| Неоднозначный результат внешнего списания | Исправлено для transport/5xx/429 и повторного idempotency key |
| Потеря локального payment после списания | Исправлено provider payment ID и billing reconcile |
| Повторная проводка после `MarkSucceeded` | Исправлено через `finishOrder` и `granted` |
| Billing reconcile в production wiring | Исправлено; вызывается раз в час при настроенной ЮKassa |
| Race в тесте autopay | Исправлено; `go test -race` проходит |
| Восстановление stale `granted=granting` | Не исправлено |

## Проверки

- `go test ./...` — успешно.
- `go test -race ./...` — успешно.
- `go vet ./...` — успешно.
- `go build ./...` — успешно.
- Targeted-тесты resume и stuck payment проходят.
- Проверка SQL и переходов `granting` выявила несовместимость `ListUngranted` с `ClaimGrant`.
- Рабочее дерево: `main...origin/main`.
- Реальные платежи, webhook-запросы, Telegram-отправки и production-ноды не использовались.

## Приоритет исправления

1. Сделать stale `granting` повторно захватываемым с атомарным lease/timeout и добавить тест падения процесса между claim и grant.
