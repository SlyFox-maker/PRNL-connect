# Реестр находок аудита Connectivity Core

Этот документ содержит конкретные дефекты/ограничения с доказательствами. AUD-01, AUD-02 и KI-19 исправлены локально на `feature/connectivity-core-remediation` и ожидают архитектурной приёмки; измерения и проверки приведены в отдельных remediation reports. Архитектурные рекомендации без подтверждённой неисправности находятся в roadmap и основном отчёте.

## AUD-01 — Peer discovery metadata не ограничена временем жизни процесса

| Поле | Значение |
|---|---|
| Finding ID | AUD-01 |
| Title | Карты `discovered` и Snapshot metadata не имели видимого cap/expiry — исправлено локально |
| Component | DHT Discovery, peer Snapshot, Recovery metadata |
| Severity | P2 — Medium |
| Status | RESOLVED locally; awaiting review. No merge/push. |
| Confidence | CONFIRMED (первопричина подтверждена исходным кодом; bounds и regression tests проверены локально) |
| Evidence | Ранее `noteDiscovered()` записывал DHT hints в Registry, `discovered` и `lastActivity` без собственного lifecycle; Snapshot расширял KnownPeers через `discovered`; `latencies`/`lastActivity` не удалялись при последнем disconnect. Исправление вводит cache cap 256, monotonic TTL 10 минут и 8 адресов на peer; DHT-only discovery больше не пишет Registry, а live maps очищаются при последнем disconnect. Подробный code path и результаты — в [отчёте AUD-01](remediation-aud-01-discovery-metadata.md). |
| Affected files/functions | `internal/node/node.go`: `Node.discovered`, `lastActivity`, `latencies`; `runDiscovery()` (~1627), `noteDiscovered()` (~1727), `Snapshot()` (~1037); `internal/node/recovery.go:recoveryCandidates()` использует timestamps `discovered`. |
| Existing tests | Добавлены `discovery_metadata_test.go` capacity/expiry/address-limit/temporary-Recovery/concurrent-Snapshot/disconnect tests. Весь `internal/node` package test suite также прошёл. |
| Reproduction status | Bounded synthetic saturation воспроизводит capacity eviction и фиксирует Snapshot size/time; WAN/high-churn soak не выполнялся. |
| Potential consequences | Со временем растут память и стоимость обхода Snapshot; интерфейс может удерживать множество peer rows, хотя bounded Registry отказал в новых записях. При большом числе уникальных hints возможна деградация обновления Snapshot/Recovery. Порог практического воздействия неизвестен. |
| Remediation | Введён process-local cache: 256 records, monotonic TTL 10 минут, до 8 supported addresses на peer; deterministic oldest eviction с Peer ID tie-break. Expired entries удаляются до eviction. Registry/config/identity/live connections независимы. Snapshot сообщает aggregate counts; существующий Discovery worker и Snapshot выполняют opportunistic cleanup. |
| Validation | Targeted tests PASS; targeted Race PASS; `go test -p 1 ./internal/node -count=1` PASS; `go vet -p 1 ./internal/node` PASS; `git diff --check` PASS. Без WAN, full `./...`, build/cross-build. Saturation цифры см. в отчёте. |
| Estimated complexity | M — локальное изменение состояния и тестов; необходимо определить ожидаемую UX/Recovery retention. |
| Dependencies | Retention/eviction semantics согласованы для temporary DHT cache; общий Core Freeze и другие findings остаются отдельными gates. |
| v0.6 blocker | AUD-01 больше не является открытым blocker в этой локальной реализации; v0.6 остаётся закрытым до отдельной общей architecture acceptance. |
| Field testing blocker | Нет для этого bounded lifecycle изменения; этот этап не тестировал WAN или длительный peer churn. |
| Production release blocker | AUD-01 локально устранён, но public release blockers по WAN/Windows/DCUtR/clock и другие Known Issues не изменились. |

## AUD-02 — Control Protocol remote State cache не имеет видимого cap/TTL

| Поле | Значение |
|---|---|
| Finding ID | AUD-02 |
| Title | `control.Service.remote` сохраняет state каждого нового peer без удаления |
| Component | Control Protocol state cache |
| Severity | P2 — Medium |
| Confidence | STRONGLY SUPPORTED; устранение проверено отдельным локальным remediation checkpoint. |
| Evidence | До исправления `Service.remote` был `map[peer.ID]State` без disconnect удаления или hard cap. Размер сообщения и отдельный request metadata limit не ограничивали число уникальных peer IDs за срок процесса. В текущем коде cache ограничен 256 записями, привязан к идентификаторам активных соединений и очищается после последнего disconnect или shutdown. |
| Affected files/functions | `internal/control/control.go`: `Service.remote`, notifier, `RemoteState()`, cache Snapshot, deep clone и `Close()`; `internal/control/sync.go`: stream-bound admission; `internal/node/registry.go`: read-only revision high-water check; `internal/node/node.go`: Snapshot и shutdown. |
| Existing tests | Добавлены hard-cap/saturation, disconnect/reconnect, multi-connection retention, late-handler, revision high-water, clone isolation, concurrency, shutdown и реальная multi-Node lifecycle regression coverage. |
| Reproduction status | Root cause confirmed from the old map write path. Synthetic saturation now stores 256 of 268 states and rejects 12 without eviction; a final disconnect frees one slot. Это ограниченное измерение, не production scale claim. |
| Potential consequences | До remediation sequential peer churn мог удерживать State бесконечно. После remediation live cache ограничен; отдельный persistent Registry остаётся со своим bounded lifecycle и не очищается при disconnect. При достижении cache cap новые State не доступны через `RemoteState()` до освобождения места, но соединение и обработка валидированного объявления не блокируются. |
| Remediation | **RESOLVED LOCALLY; awaiting architecture review.** Live State хранится пока открыт хотя бы один authenticated connection; connection IDs защищают от старого disconnect/late handler; hard cap 256 не вытесняет произвольные активные записи. Registry revision high-water переживает очистку live cache. Подробности — в [AUD-02 remediation report](remediation-aud-02-control-remote-state.md). |
| Validation | Control package suite, targeted Node lifecycle/Registry/Relay/reachability/three-node tests, targeted Control and Node Race Detector, package vet, one isolated production CLI/IPC harness cycle, and `git diff --check` passed. Full repository suite, WAN/Windows validation, and long-run production churn were not run. |
| Dependencies | Existing libp2p connection notifications and bounded Registry revision records; no new package, dependency, protocol, or wire-format change. |
| v0.6 blocker | AUD-02 bounded semantics are implemented locally; architecture acceptance and broader Core Freeze gates remain required before v0.6. |
| Field testing blocker | No WAN impact is claimed. High-churn/long-duration production-scale behavior remains unmeasured. |
| Production release blocker | This local fix does not close existing WAN/Windows/DCUtR/clock release blockers or constitute public-release clearance. |

## KI-19 — Interactive v3 observation ID capacity and lifecycle

**Status: RESOLVED LOCALLY; awaiting architecture acceptance.** This is the existing finding, updated with its remediation evidence.

| Поле | Значение |
|---|---|
| Finding ID | KI-19 |
| Title | Неограниченный рост fingerprint map до fail-closed на 256 candidate records |
| Component | Interactive Invite v3 candidate identity and freshness/replay state |
| Severity | P2 — Medium |
| Confidence | CONFIRMED; the exact churn workload that reached the old limit was not captured. |
| Root cause | Полный `InviteCandidate` fingerprint включал envelope `ExpiresAt`, который ограничивался временем конкретного Invite, и synthetic collection-time `ObservedAt` для listener/relay current-state hints. Повторная выдача тех же источников поэтому могла создавать новые fingerprints без нового сетевого observation. Map never evicted entries to preserve identity stability and failed closed at 256. |
| Remediation | Заменён per-candidate map на HMAC-SHA-256 identity с фиксированным случайным 32-byte process key, domain separation и 128-bit output в прежнем 32-character hex форме. `ExpiresAt` исключён из канонического fingerprint; `ObservedAt` сохраняется для source observations и нормализуется только для live listener, active relay-reservation и diagnostic hints. Generations, source, claim, transport, family, and address остаются связанными с ID. |
| Freshness/replay invariants | Receiver-side same-session payload retention, monotonic candidate deadline, conflicting-ID rejection, local consent, transcript binding, online proof, expected Peer ID checks and generation invalidation не менялись. Повтор того же ID не продлевает TTL даже после deadline. Новый Identify observation с тем же endpoint, но новым source time получает новый ID. |
| Privacy and restart | HMAC key is local, ephemeral, and never transmitted. Cross-session correlation within one running process is unchanged from the former fingerprint map; process restart creates a new key. Timestamp-free v3 still has no durable replay registry: an old unseen Invite can be imported after receiver restart, without proving candidate freshness; this existing limitation is explicitly retained. Remote age remains `unknown`. |
| Memory | The issuer's identity bookkeeping is constant-size (32-byte key plus transient hash state), independent of candidate churn. Receiver retention remains bounded by 64 observations per session, with the existing global/per-peer session caps. |
| Validation | Targeted v3 identity/canonicalization (>4096 distinct candidate fingerprints), concurrent initialization, repeated expired-update fake-clock test, all `TestInteractiveV3` cases, candidate freshness/generation test, targeted Race, package vet, and one isolated production `local-v3` CLI/IPC harness run passed. See [KI-19 remediation report](remediation-ki-19-observation-identity.md). |
| Limitations | No WAN, Windows runtime, process-restart replay hardening, or long-duration production soak was performed. The fixed process key does not add age proof; source current-state candidates cannot distinguish a listener/reservation that disappears and later returns at the same endpoint within one still-active session without a source lifecycle generation. In this ambiguous case the same ID remains fail-closed for that session. |
| v0.6 / release gate | This removes the old 256-observation capacity failure but does not close the overall Core Freeze or public-release gates. The existing restart/replay limitation must remain documented. |

## Оценка других известных пунктов

KI-01, KI-02, KI-03, KI-04, KI-05, KI-06, KI-08, KI-13, KI-17, KI-18 и KI-20–KI-22 сохранены в `docs/known-issues.md`; основной отчёт описывает их текущую значимость. Новых подтверждённых уязвимостей или подтверждённой утечки goroutine в этом статическом аудите не установлено. Нет оснований заявлять об отсутствии всех таких дефектов без runtime профиля/тестов.
