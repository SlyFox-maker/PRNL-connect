# Roadmap исправлений Connectivity Core по результатам аудита

Это последовательность принятых audit/remediation gates. Этапы 1.1 (AUD-01), 1.2 (AUD-02) и 1.3 (KI-19) выполнены локально на `feature/connectivity-core-remediation`; см. [отчёты AUD-01](remediation-aud-01-discovery-metadata.md), [AUD-02](remediation-aud-02-control-remote-state.md) и [KI-19](remediation-ki-19-observation-identity.md). Все три ожидают архитектурной приёмки.

## Этап 0 — Совместное решение по findings

**Статус:** audit report/findings приняты checkpoint `80919c7a099471698eeeacb913e6b7b34ba465a4`.
**Объём:** AUD-01 и AUD-02 semantics локально реализованы; KI-19 остаётся отдельным следующим заданием.
**Выход:** Regression tests, bounded Snapshot/cache measurements и отдельные remediation reports для AUD-01 и AUD-02.
**Не входит:** пакетный rewrite, удаление старых profiles/peer history, изменения wire format без отдельного решения.

## 1. Перед Core Freeze

### 1.1 Ограничить Snapshot discovery metadata — AUD-01

**Статус: COMPLETED locally, awaiting architecture review.**

- DHT-only hints разделены на bounded process-local metadata; discovery не создаёт persistent Registry entry.
- Capacity 256 peers, monotonic TTL 10 минут, до 8 addresses на peer; deterministic eviction затрагивает только временный cache.
- Snapshot включает bounded peer metadata и aggregate diagnostic counts. Evicted history не представлен как актуальная запись.
- Targeted cap/expiry/address tests, registry independence, manual/recovery path, connection lifecycle, concurrent Snapshot, saturation measurement и targeted Race прошли. Подробности и результаты — в отчёте AUD-01.

### 1.2 Ограничить Control remote state — AUD-02

**Статус: COMPLETED locally, awaiting architecture review.**

- Control remote State хранится только пока есть authenticated connection; последний disconnect очищает live запись, а hard cap 256 не допускает роста при churn.
- Несколько соединений учитываются отдельно по connection ID; старый disconnect и поздний handler не затрагивают новое соединение. Registry revision high-water не очищается.
- Saturation не вытесняет активные записи и не блокирует stream/Registry обработку валидированного State. Offline сведения остаются в bounded Peer Registry.
- Targeted Control/Node, Race, vet и один production CLI/IPC harness cycle прошли. Измерения и границы доказательств — в [отчёте AUD-02](remediation-aud-02-control-remote-state.md).

### 1.3 KI-19 observation identity lifecycle

**Статус: COMPLETED LOCALLY; awaiting architecture acceptance.**

- Удалён растущий fingerprint→random-ID map. Идентичность вычисляется HMAC-SHA-256 с фиксированным 32-байтным случайным ключом процесса, domain separation и 128-битным выводом в прежнем wire-представлении.
- Канонизация убирает `ExpiresAt` как Invite-local envelope; реальные `ObservedAt`, source metadata, network generation и socket generation сохраняются. Для текущих listener/reservation/diagnostic resource hints нормализуется только collection-time timestamp, а их пригодность повторно проверяется по live source.
- Приёмник по-прежнему фиксирует payload и монотонный TTL для ID в пределах v3 session; повтор после истечения не продлевает deadline, а конфликтующий payload отклоняется. Нет постоянного ID-кэша, записи на каждое наблюдение или новой зависимости.
- Подробные доказательства и границы модели — в [KI-19 remediation report](remediation-ki-19-observation-identity.md).

### 1.4 Closure criteria

- Targeted package tests и saturation regression tests.
- Race Detector только для изменённого совместно используемого state.
- Локальный production CLI/IPC сценарий через research harness, если изменился runtime lifecycle.
- После всех принятых code changes — полный suite/vet и platform cross-build по общему freeze плану; не выполнять повторные дорогие проверки после документационного изменения.

## 2. До ручных WAN испытаний

Аудит не выявил отдельной новой кодовой причины, блокирующей узкую ручную WAN матрицу. Перед запуском проверить текущие blockers и checkpoint:

1. Не использовать сессию/соединение, уже открытое до начала сценария, как доказательство Genesis.
2. Для ограниченного WAN исследования можно провести новый сценарий после фиксации аудиторских code findings; AUD-01/AUD-02 сами по себе не мешают малому числу узлов, но не позволяют трактовать тест как high-churn soak.
3. Для общего заявления о прямом upgrade необходим KI-01 повторяемый tracer-confirmed результат; для общих NAT claims нужны разные сети/семейства из KI-02/KI-05.
4. Windows испытания выполнять только на физической/целевой Windows среде; cross-build не закрывает KI-08.
5. Для Interactive Invite v2 заранее планировать подписанный Candidate Update/out-of-band обмен без продления исходного TTL; для v3 фиксировать обе стороны proof evidence.

Подробные шаги и формы протокола приведены отдельно в [`manual-wan-validation-plan.md`](manual-wan-validation-plan.md).

## 3. Перед v0.6 implementation gate

- Принять per-next-hop transport session ownership contract, независимый от Xray/VLESS.
- Зафиксировать authorization/consent для каждого hop и сервисного режима; Control Plane не переносит user payload или credentials.
- Уточнить cancellation, lifetime, admission, fair resource ceiling, end-to-end security и cleanup для потоков.
- Сохранить отличие route candidate от исполняемого Data Plane route; не подключать multi-hop forwarding к текущим control route tables.
- Архитектурно принять локальные remediation AUD-01/AUD-02/KI-19 для предполагаемой длительности сессии; KI-19 сохраняет документированное ограничение отсутствия durable replay после перезапуска получателя.
- Выполнить Core freeze validation plan по актуальному checkpoint. Это не означает автоматического разрешения начать v0.6.

## 4. Production release gates

Оставить существующие release blockers активными до соответствующих свидетельств:

- KI-01: повторяемый DCUtR integration/controlled WAN result.
- KI-02/KI-05: ограниченная, репрезентативная WAN/NAT/CGNAT матрица; результаты не распространять дальше испытанных сетей.
- KI-03/KI-04: честный UX candidate refresh и ясное ограничение отсутствия entry path.
- KI-08: физический Windows runtime test для поддерживаемых сценариев.
- KI-21/KI-22: claims о clock resilience только после согласованной изолированной матрицы; системное время не менять на production узлах.
- AUD-01/AUD-02/KI-19: локальные bounded lifecycle изменения подтверждены целевыми тестами и одним изолированным production CLI/IPC v3 harness cycle; все remediation требуют архитектурной приёмки. KI-19 не меняет timestamp-free restart/replay semantics.
- KI-18: не заявлять WAN throughput, пока есть measurements по установленному соединению и обе стороны/хэши подтверждены.

## 5. Отложенный долг и необязательные улучшения

- Разделение `internal/node` на новые packages только после конкретной причины: ownership, независимый lifecycle или тестовая граница.
- Улучшение диагностики failed multiaddress race только если libp2p предоставляет пригодный event/tracer API без изменения security semantics.
- Масштабное churn/многодневное soak профилирование после определения expected peer population и лимитов; не подменять его синтетическим выводом из числа строк.
- Новые транспорты, полный ICE, UPnP/PCP, Data Plane, Xray, Exit, system VPN и load balancing остаются отдельными этапами.
