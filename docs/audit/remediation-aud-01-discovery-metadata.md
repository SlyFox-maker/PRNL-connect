# AUD-01 — ограниченный жизненный цикл Discovery metadata

**Статус:** RESOLVED; final validation passed on `feature/connectivity-core-remediation`.
**Область:** только временные DHT discovery metadata, Snapshot и использование свежих DHT hints в Recovery. AUD-02 и KI-19 не изменялись.

## Первопричина

`runDiscovery()` передавал каждый результат в `noteDiscovered()`. Последний записывал peer и адреса через `registry.observeHint()` и `observeRoutingAddressHints()`, после чего сохранял ID в `discovered` без срока удаления. Он также обновлял `lastActivity` для peer, который не был подключён. Snapshot объединял все ключи `discovered` с Peer Registry и Routing Table, поэтому Registry cap не ограничивал число строк Snapshot. Успешные Ping добавляли ключи в `latencies`, но при последнем disconnect эти три map не очищались.

Таким образом, одной причиной были два разных дефекта: DHT discovery превращалось в постоянную запись Registry, а вспомогательные process-local map не имели bounded lifecycle. Практический ущерб ранее не измерялся; этот этап добавил ограниченный синтетический прогон, но не high-churn WAN/production нагрузку.

## Ownership и lifecycle после исправления

| Данные | Владелец и lifecycle |
|---|---|
| Только что обнаруженный DHT peer и его адреса | Process-local `discovered` cache: максимум 256 peer records, 10 минут от последнего observation, максимум 8 пригодных multiaddresses на peer. Вход ограничен обработкой 64 адресов на результат. |
| Активность и RTT | `lastActivity` и `latencies` описывают только peer с активным libp2p connection. `connection-removed` сохраняет записи, пока остаётся соединение; событие последнего disconnect удаляет обе записи. Успешный Ping записывает их только если peer всё ещё подключён. |
| Настроенные/manual entry points и ранее подтверждённые peers | Остаются в отдельном per-identity Peer Registry по существующим правилам. Capacity eviction временного discovery cache к ним не обращается. |
| Live neighbors и routes | Продолжают определяться существующими connection callbacks и route registry. DHT hint не объявляется подключением, маршрутом или подтверждением доступности. |

Cache использует `NetworkClock.Point().Elapsed`, то есть process-local монотонное время; monotonic значения не сериализуются. При каждом добавлении выполняется очистка истёкших записей, затем при необходимости вытесняется запись с самым ранним monotonic observation. При равенстве времени первой вытесняется запись с лексикографически меньшим Peer ID. TTL считается от последнего DHT observation.

Адреса валидируются, нормализуются, сортируются, дедуплицируются и ограничиваются. Неподдерживаемые transport multiaddresses и неверный `/p2p` suffix не сохраняются. Peerstore получает оставшиеся адреса с существующим `peerstore.TempAddrTTL`; более длительное окно Recovery обслуживает отдельный временный cache. Manual Connect может прочитать этот cache напрямую, даже если Peerstore hint уже истёк. Recovery повторно применяет существующую `recoveryAddressAllowed` policy: обычные loopback/private hints не становятся допустимыми только из-за DHT; диагностическое разрешение остаётся прежним и локальным. После dial Peer ID всё равно удостоверяется защищённым libp2p соединением.

DHT discovery больше не вызывает `registry.observeHint`, `observeRoutingAddressHints` или запись Registry на диск. Свежие cache addresses доступны Recovery, в том числе если у DHT-only peer ещё нет Registry record; ручной Connect продолжает использовать Peerstore hints напрямую. После успешной authenticated связи обычные connection callbacks сохраняют peer в Registry как и раньше. После перезапуска временный DHT cache пуст — это намеренное поведение.

Существующие записи `source=dht`, ранее сохранённые старой версией, автоматически не удаляются: они остаются обычными историческими Registry данными, чтобы не удалять пользовательскую историю. Новые открытия DHT больше не создают такие записи.

## Snapshot и фоновые задачи

Snapshot очищает истёкшие записи, получает ограниченную копию не более 256 временных записей и строит `KnownPeers` на её основе. Временные DHT addresses, если они не представлены другим источником, добавляются в `AddressDetails` как `candidate · unverified` с source `DHT Discovery`, даже если более короткий Peerstore TTL уже истёк. В `Snapshot.DiscoveryMetadata` добавлены только агрегаты: число временных записей, capacity, retention и насыщаемые счётчики admitted/expired/evicted/rejected. Полные временные адреса не дублируются в диагностических счётчиках. Изменения протокола, IPC версии и визуального дизайна TUI нет.

Очистка также вызывается в уже существующем цикле Discovery. Новых goroutines, таймерных циклов или менеджеров не добавлено. Snapshot не удерживает discovery lock во время чтения Registry, Peerstore, connections или формирования peer summaries. Shutdown использует прежнюю отмену и ожидание имеющихся workers.

`lastActivity` offline display может использовать `PeerRecord.LastSeen` как сохранённую историческую отметку; эта дата больше не создаётся DHT-only событием. Это не превращает историческую запись в live state.

## Проверки

- `go test -p 1 ./internal/node -run '^Test(DiscoveryMetadata.*|DHTDiscoveryIsTemporaryAndFeedsRecoveryAndManualConnect|LivePeerActivityMapsRetainUntilLastConnectionAndThenClear)$' -count=1 -v` — PASS.
- Тот же выбор тестов с `-race` — PASS.
- `go test -p 1 ./internal/node -count=1` — PASS, 274.966 с. Включает существующие discovery, recovery, cold-join, registry, connection и shutdown сценарии.
- `go vet -p 1 ./internal/node` — PASS.
- `git diff --check` — PASS.
- Полный `go test ./...`, расширенный vet, build и cross-build не запускались.

Целевой synthetic saturation test получил эти значения в одном локальном запуске; это измерение Snapshot плюс JSON serialization, не обещание latency:

| Временных peer records | JSON Snapshot | Измеренное время Snapshot + JSON |
|---:|---:|---:|
| 128 | 99 950 байт | 13,69 мс |
| 256 (capacity) | 192 896 байт | 18,10 мс |

В сценарии capacity 256 новых записей оставались в верхней границе; были посчитаны eviction. Тест также проверяет равные timestamps и детерминированный выбор eviction, сохранность настроенного Registry entry, wall clock jumps в обе стороны, точный monotonic TTL, максимум адресов, неудачный manual dial до уровня реальной попытки, DHT-only Recovery candidate, параллельные обновления с Snapshot и закрытие Node.

## Ограничения

- Результаты относятся к локальным unit/integration тестам, не к WAN churn или длительному production soak.
- Старые DHT-derived записи, уже попавшие в пользовательский Registry до обновления, не мигрируются и не удаляются.
- Capacity 256 и TTL 10 минут — локальная политика временных hints, а не оценка максимального размера поддерживаемой сети.
- AUD-02 (Control remote State cache) и KI-19 (Interactive v3 observation identity) были отдельными последующими remediation stages; их итоговые статусы и совместная валидация приведены в [remediation roadmap](connectivity-core-remediation-roadmap.md).
- WAN, Windows runtime, DCUtR, clock и Core Freeze gates остаются открытыми.
