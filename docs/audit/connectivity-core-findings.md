# Реестр находок аудита Connectivity Core

Этот документ содержит только конкретные дефекты/ограничения с доказательствами. Архитектурные рекомендации без подтверждённой неисправности находятся в roadmap и основном отчёте. Измерений потребления ресурсов в этой задаче не проводилось.

## AUD-01 — Peer discovery metadata не ограничена временем жизни процесса

| Поле | Значение |
|---|---|
| Finding ID | AUD-01 |
| Title | Карты `discovered` и Snapshot metadata не имеют видимого cap/expiry |
| Component | DHT Discovery, peer Snapshot, Recovery metadata |
| Severity | P2 — Medium |
| Confidence | STRONGLY SUPPORTED (отсутствие cap/удаления подтверждено кодом; реальное влияние на ресурсы не измерено) |
| Evidence | `runDiscovery()` вызывает `noteDiscovered()` для каждого нового DHT peer и записывает адреса в Peerstore. `noteDiscovered()` обновляет `lastActivity` и сохраняет peer ID в `discovered`. В просмотренных путях нет TTL/cap/удаления этих записей. `Snapshot()` объединяет все ключи `discovered` в список `KnownPeers`, поэтому ограничение Registry в 256 peer records не ограничивает весь отображаемый/обрабатываемый список. |
| Affected files/functions | `internal/node/node.go`: `Node.discovered`, `lastActivity`, `latencies`; `runDiscovery()` (~1627), `noteDiscovered()` (~1727), `Snapshot()` (~1037); `internal/node/recovery.go:recoveryCandidates()` использует timestamps `discovered`. |
| Existing tests | `internal/node/node_test.go` включает discovery/Ping smoke test; `cold_join_test.go` покрывает cold join. Найденного churn/saturation regression test для этих map не обнаружено. Тесты не запускались в рамках аудита. |
| Reproduction status | Воспроизводимость именно массовым DHT churn не проверялась. Рост ключей следует из кода при последовательном обнаружении уникальных ID. |
| Potential consequences | Со временем растут память и стоимость обхода Snapshot; интерфейс может удерживать множество peer rows, хотя bounded Registry отказал в новых записях. При большом числе уникальных hints возможна деградация обновления Snapshot/Recovery. Порог практического воздействия неизвестен. |
| Recommended remediation | Ввести явную bounded/expiring metadata policy. Разделить краткосрочную дедупликацию событий Discovery и данные, нужные Recovery/Snapshot. Не evict-ить Registry records/identity без существующей политики; выбирать детерминированный лимит и отражать truncation в Snapshot. Удаление по TTL должно учитывать активные соединения и текущие registry peers. |
| Proposed validation | Unit test на cap/expiry и сохранение активных peers; stress test с уникальными синтетическими discoveries проверяет верхнюю границу `discovered`/Snapshot и время Snapshot; targeted Race; локальный CLI test с DHT churn и штатным shutdown. Не создавать отдельную invite parser/harness. |
| Estimated complexity | M — локальное изменение состояния и тестов; необходимо определить ожидаемую UX/Recovery retention. |
| Dependencies | Согласование retention/eviction semantics между Snapshot, Recovery и Registry. |
| v0.6 blocker | YES — закрыть либо принять измеренный cap до freeze/длительной эксплуатации Core перед Data Plane. |
| Field testing blocker | NO для ограниченной ручной WAN матрицы; YES для claims о длительной автономности/высоком peer churn. |
| Production release blocker | YES для заявления о неограниченной длительности/масштабе; закрытие не заменяет существующие WAN/Windows/DCUtR gates. |

## AUD-02 — Control Protocol remote State cache не имеет видимого cap/TTL

| Поле | Значение |
|---|---|
| Finding ID | AUD-02 |
| Title | `control.Service.remote` сохраняет state каждого нового peer без удаления |
| Component | Control Protocol state cache |
| Severity | P2 — Medium |
| Confidence | STRONGLY SUPPORTED (структура map и write path подтверждены; устойчивый рост и его объём не измерены) |
| Evidence | `Service.remote` — `map[peer.ID]State`, инициализируется в `New()`. `acceptRemote()` помещает валидированное состояние по ключу peer ID. В просмотренных вызовах `RemoteState()` только читает кэш; удаления/expiry/cap не обнаружены. Validation и размер Control envelope ограничивают отдельное сообщение, но не число различных peer IDs за весь срок работы процесса. Ограничитель `allow()` для request metadata — отдельная структура и не ограничивает `remote`. |
| Affected files/functions | `internal/control/control.go`: `Service.remote`, `New()`, `RemoteState()`; `internal/control/sync.go:acceptRemote()`; вызовы из Control message handler и `sync()`. |
| Existing tests | `internal/control/control_test.go` проверяет ревизии/обновление remote state и лимиты запросов/наблюдений; найденного теста для cap/expiry remote state cache не обнаружено. Тесты не запускались в рамках аудита. |
| Reproduction status | Поведение с уникальными authenticated peers не измерялось. Источник роста подтверждается сохранением новых peer keys без видимого eviction. |
| Potential consequences | Уникальные peers, подключавшиеся по очереди, остаются в памяти как State, хотя соединение уже закрыто. С ростом cache увеличиваются память и стоимость копирования/доступа к remote state; фактический предел может зависеть от внешнего libp2p resource manager и не выводится из этой map. |
| Recommended remediation | Определить жизненный цикл: удаление при последнем disconnect либо bounded TTL/LRU для только-диагностического remote state; не удалять независимые Registry records. Если UI требует offline state, хранить его в Registry с собственным cap/TTL, а live Control cache держать ограниченным. Рассмотреть предел по числу peers и размеру копируемого State. |
| Proposed validation | Test принимает состояния от N разных authenticated peers, закрывает соединения и проверяет выбранную eviction/expiry семантику и максимальный размер map; проверить ревизии при повторном reconnect; targeted Race для `acceptRemote`/`RemoteState`; измерить heap на заданном N без заявления о production capacity. |
| Estimated complexity | M — небольшой lifecycle/cap change, но требует согласовать поведение offline detail view. |
| Dependencies | Event от libp2p disconnect и/или shared bounded cache policy; согласование live Control cache с Registry. |
| v0.6 blocker | YES — закрыть или явно bounded design до Core freeze и начала долгоживущих Data Plane сессий. |
| Field testing blocker | NO для малой контролируемой матрицы; YES для high-churn/long-run stress claim. |
| Production release blocker | YES для claim о неограниченном числе peer sessions; не самостоятельный блокер базовой локальной работы. |

## KI-19 — Interactive v3 observation ID capacity

**Это существующая Known Issue, не новая копия записи.** Аудит выполнил требуемый разбор причин и последствий.

| Поле | Значение |
|---|---|
| Finding ID | KI-19 |
| Title | 256-entry observation-ID map fail-closed без безопасной очистки |
| Component | Interactive Invite v3 candidate freshness/replay state |
| Severity | P2 — Medium |
| Confidence | CONFIRMED для кода и отказа; частота исчерпания не измерена |
| Evidence | `interactiveV3ObservationID()` сериализует полный candidate fingerprint, ищет ранее присвоенный ID, при лимите 256 возвращает `candidate observation identity capacity reached`, затем не удаляет старые записи. Комментарий объясняет invariant: eviction может позволить тому же неизменному observation получить новый ID и ошибочно выглядеть свежим. Regression test `TestInteractiveV3ObservationIDCacheNeverReissuesEvictedIdentity` проверяет fail-closed поведение. |
| Affected files/functions | `internal/node/interactive_v3.go:22–27`, `localInteractiveCandidateStateV3()`, `interactiveV3ObservationID()` (~693–727), `internal/node/interactive_v3_test.go`. |
| Existing tests | Есть capacity regression test; отсутствует заявленное multi-week source-rate/profile saturation измерение. Тесты не запускались в этом аудите. |
| Reproduction status | Fail-closed при 256 уникальных fingerprints уже покрыт существующим regression test; долгоживущий production workload не проверялся. |
| Potential consequences | После 256 разных fingerprints процесс не сможет назначить ID новому candidate state; Interactive Invite v3 candidate generation откажет. Порог достижимости за нормальный период работы неизвестен. |
| Recommended remediation | Не удалять entry простым LRU/TTL: это разрушает no-renewal invariant. Сравнить варианты: сохраняемый монотонный generation/tombstone для канонического endpoint; ключевая детерминированная идентичность observation с отдельной защитой от повторного продления TTL; либо безопасный ограниченный epoch, где переповтор старого fingerprint распознаётся. Для каждого варианта доказать privacy, restart и replay semantics до изменения протокола. До этого сохранить текущий fail-closed. |
| Proposed validation | Существующий capacity test + fake-clock test на неизменный fingerprint после boundary; property test на повторное появление старого observation, candidate refresh и restart; protocol compatibility fixtures; Race только если изменится shared map lifecycle. |
| Estimated complexity | M/L — инвариант freshness/replay затрагивает протокол и может потребовать additive schema/version change. |
| Dependencies | Архитектурное решение по observation identity, privacy, process restart и candidate TTL. |
| v0.6 blocker | NO отдельно; однако нужно решить до обещания длительной непрерывной v3 сессии и включить в Core freeze review. |
| Field testing blocker | NO для ограниченных invite сессий; YES для длительного soak, если тест уже достиг capacity error. |
| Production release blocker | YES для безусловной гарантии indefinite v3 availability; текущий bounded/fail-closed контракт должен оставаться явно документированным. |

## Оценка других известных пунктов

KI-01, KI-02, KI-03, KI-04, KI-05, KI-06, KI-08, KI-13, KI-17, KI-18 и KI-20–KI-22 сохранены в `docs/known-issues.md`; основной отчёт описывает их текущую значимость. Новых подтверждённых уязвимостей или подтверждённой утечки goroutine в этом статическом аудите не установлено. Нет оснований заявлять об отсутствии всех таких дефектов без runtime профиля/тестов.
