# Roadmap исправлений Connectivity Core по результатам аудита

Это предложение по очередности, а не разрешение на реализацию. Ни один этап ниже не начат. Исходный код в аудиторской ветке не изменялся.

## Этап 0 — Совместное решение по findings

**Вход:** принятие архитектурного отчёта и реестра находок.
**Объём:** согласовать retention semantics и приоритет AUD-01/AUD-02; сохранить fail-closed KI-19 до появления доказанного безопасного решения.
**Выход:** закрытые/принятые finding IDs и тестовые критерии.
**Не входит:** пакетный rewrite, удаление старых profiles/peer history, изменения wire format без отдельного решения.

## 1. Перед Core Freeze

### 1.1 Ограничить Snapshot discovery metadata — AUD-01

- Разделить «недавно встречен» для DHT event dedup и долгоживущий peer metadata для UI/Recovery.
- Ввести явный лимит и expiry для DHT-only records/metadata; активные peers, ручные entry points и подтверждённый Registry не вытеснять произвольным порядком.
- Отображать truncation/limit state в diagnostics, если Snapshot неполон.
- Тесты: N уникальных synthetic discoveries, deterministic eviction, active-peer retention, Registry independence, bounded Snapshot size/time, shutdown.

### 1.2 Ограничить Control remote state — AUD-02

- Выбрать lifecycle для cache: удалять после последнего disconnect либо хранить только bounded TTL/LRU-снимок для detail view.
- Не смешивать live Control cache и persistent peer Registry; валидированное удалённое state не превращает node в доверенного.
- Тесты: N authenticated identities, disconnect/reconnect revision, eviction, cloned state isolation, concurrent accepts/reads.

### 1.3 KI-19 design review

- Составить краткое доказательство сохранения invariant «старый unchanged observation не получает свежий ID/TTL после очистки».
- Сначала выбрать модель identity/epoch и privacy scope; если безопасный bounded lifecycle не доказан, сохранить нынешний fail-closed с понятной диагностикой.
- Не расширять лимит как workaround и не удалять записи ради прохождения теста.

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
- Закрыть или формально принять AUD-01/AUD-02 и KI-19 для предполагаемой длительности сессии.
- Выполнить Core freeze validation plan по актуальному checkpoint. Это не означает автоматического разрешения начать v0.6.

## 4. Production release gates

Оставить существующие release blockers активными до соответствующих свидетельств:

- KI-01: повторяемый DCUtR integration/controlled WAN result.
- KI-02/KI-05: ограниченная, репрезентативная WAN/NAT/CGNAT матрица; результаты не распространять дальше испытанных сетей.
- KI-03/KI-04: честный UX candidate refresh и ясное ограничение отсутствия entry path.
- KI-08: физический Windows runtime test для поддерживаемых сценариев.
- KI-21/KI-22: claims о clock resilience только после согласованной изолированной матрицы; системное время не менять на production узлах.
- AUD-01/AUD-02: bounded long-lived state подтверждён тестами/измерением; KI-19 остаётся fail-closed, если cleanup не доказан.
- KI-18: не заявлять WAN throughput, пока есть measurements по установленному соединению и обе стороны/хэши подтверждены.

## 5. Отложенный долг и необязательные улучшения

- Разделение `internal/node` на новые packages только после конкретной причины: ownership, независимый lifecycle или тестовая граница.
- Улучшение диагностики failed multiaddress race только если libp2p предоставляет пригодный event/tracer API без изменения security semantics.
- Масштабное churn/многодневное soak профилирование после определения expected peer population и лимитов; не подменять его синтетическим выводом из числа строк.
- Новые транспорты, полный ICE, UPnP/PCP, Data Plane, Xray, Exit, system VPN и load balancing остаются отдельными этапами.
