# Аудит архитектуры Connectivity Core

**Аудиторская ветка:** `feature/connectivity-core-audit`
**Базовый checkpoint:** `cf2be0f20255ed986c0e2c5c3c574f6b8ec6c2c4`
**Статус:** source-level review завершён; ожидает совместной архитектурной приёмки.
**Граница:** исходный код, зависимости и сетевое окружение не изменялись. WAN, Windows runtime, Go tests, Race Detector, vet и сборки не запускались.

**Последующий статус:** архитектурный аудит был принят на checkpoint `80919c7a099471698eeeacb913e6b7b34ba465a4`. AUD-01 позднее исправлен на отдельной ветке; актуальный implementation и validation status находится в [отчёте remediation](remediation-aud-01-discovery-metadata.md). Этот исходный аудит остаётся исторической фиксацией baseline. AUD-02 и KI-19 остаются открытыми.

## Резюме

Connectivity Core уже имеет ясную базовую границу: один libp2p Host на identity, отдельные пакеты для конфигурации, identity, Control Protocol, Coordination, Invite, IPC и TUI; сетевые решения остаются в `internal/node`. Peer Registry, live neighbors и route candidates различаются, а неизвестные адреса и заявления удалённых узлов сами по себе не подтверждают достижимость или разрешение на транзит.

Проверенный код показывает ограниченные очереди и параллелизм для основных сетевых операций, bounded Peer Registry и Route Table, конечные deadlines у сетевых stream-протоколов, штатные AutoNAT/Relay/DCUtR механизмы libp2p и отменяемый Recovery worker. Эти свойства подтверждены чтением реализации; в этой аудиторской ветке их динамическое поведение повторно не тестировалось.

Найдены два структурно подтверждённых риска роста памяти на длительном горизонте: локальный набор обнаруженных Peer IDs одновременно расширяет Snapshot независимо от лимита Registry, а Control Protocol сохраняет remote State без видимого TTL, размера или удаления. Для обоих случаев отсутствуют измерения нагрузки; это не утверждение о немедленном исчерпании памяти. Отдельно разобран уже зарегистрированный KI-19: observation ID map намеренно ограничен 256 записями и отказывает закрыто, однако безопасный lifecycle при длительной работе пока не определён.

Аудит не выявил основания переписывать Connectivity Core или дробить `internal/node` только из-за размера. Главные gates перед заявлениями о стабильности остаются известными: нестабильность DCUtR integration tests (KI-01), узкий охват WAN/NAT/CGNAT доказательств (KI-02/KI-05), ручное обновление candidate в части Invite v2 сессий (KI-03), непроверенный физический Windows runtime (KI-08) и незакрытые clock gaps (KI-21/KI-22). Наличие этих ограничений не означает, что все подключения неисправны.

## 1. Объём и метод

Проверены `AGENTS.md`, `ARCHITECTURE.md`, `README.md`, `HANDOFF.md`, `ROADMAP.md`, `CHANGELOG.md`, `docs/known-issues.md`, freeze-документация Connectivity Core, документы v0.5.17, профильные исходники `internal/node`, `internal/control`, `internal/coordination`, `internal/invite`, `internal/networkclock`, `internal/localapi`, `internal/identity`, `internal/config`, `internal/tui`, и соответствующие тестовые файлы.

Применён Graphify-first порядок: freshness исходного графа проверена; scoped queries и `graphify explain` использованы для навигации от `runRecovery`, `recoveryCandidates`, `ReplaceWithPolicy`, `runInteractiveV3Checks`, `receivedExchange`, `acceptRoute` к исходникам. Каждое утверждение ниже сверено с кодом. Inferred edges не использовались как доказательство runtime зависимости. Полный `graph.json` не загружался.

Это статический архитектурный аудит. Он не заменяет тесты, профилирование или контролируемые сетевые испытания. В разделе findings отдельно отмечено, где есть кодовое доказательство, а где отсутствует измеренное последствие.

## 2. Фактическая карта компонентов

```mermaid
flowchart TD
  Config[internal/config<br/>profiles, startup settings] --> Identity[internal/identity<br/>persistent key and process lock]
  Identity --> Node[internal/node<br/>one libp2p Host and lifecycle]
  Node --> DHT[go-libp2p Kademlia<br/>Routing Discovery]
  Node --> Registry[Peer Registry / Neighbor Registry / Route Candidates]
  Node --> Recovery[Recovery Manager]
  Node --> Reach[Reachability / network generation]
  Node --> Invite[Advanced and Interactive Invite]
  Node --> Coord[Connection Coordination / Candidate Manager]
  Node --> Ctrl[internal/control<br/>authenticated bounded streams]
  Node --> DataPlane[No general user Data Plane]
  TUI[internal/tui] --> API[Snapshot / Events / Core APIs]
  CLI[Automation CLI] --> IPC[internal/localapi<br/>profile-local IPC]
  IPC --> API
  API --> Node
```

| Подсистема | Ответственность и границы | Source review |
|---|---|---|
| Startup / profiles | `internal/config` выбирает профиль и его конфигурацию; `internal/identity` загружает постоянный ключ и системную блокировку профиля. | `internal/config`, `internal/identity/lock_linux.go`, `lock_windows.go`; тесты профилей и identity. |
| Host lifecycle | `internal/node.Node` владеет одним libp2p Host для identity, listener-ами, DHT и сетевыми workers. Host включает TCP/QUIC, shared QUIC socket, Ping, AutoNAT v1/v2, AutoRelay, Noise-before-TLS для transport upgrader, и опциональный DCUtR/port mapping. | `internal/node/node.go:243+`, `StartWithOptions`, `Close`. |
| Discovery / DHT | Kademlia с prefix `/pornaul`, Routing Discovery namespace из существующего config, `ModeAutoServer`; Bootstrap role не меняет DHT режим. DHT результаты являются hints, не live connections. | `internal/node/node.go`, `internal/config/network.go`, `runDiscovery`. |
| Peerstore / Registry | Peerstore хранит dial hints; локальный Registry хранит ограниченные peer records и происхождение адресов; Neighbor Registry отражает подтверждённые соединения; Route Table хранит ограниченные описания путей. Эти состояния не взаимозаменяемы. | `internal/node/registry.go`, `recovery.go`, `propagation.go`. |
| Recovery | Единственный прикладной Recovery loop выбирает ограниченный набор кандидатов, проверяет пригодность адресов, ограничивает параллелизм и использует per-peer retry/backoff. Libp2p продолжает владеть dial backoff, Happy Eyeballs и transport behavior. | `internal/node/recovery.go`, `recovery_policy.go`, `node.go`. |
| Control | `/pornaul/control/1.0.0`; JSON до 16 KiB, 64 state entries, deadline 5 s; проверяется совпадение заявленного Peer ID с аутентифицированным remote Peer ID. | `internal/control/control.go`, `sync.go`. |
| Coordination / candidates | Отдельный аутентифицированный control-plane механизм короткоживущего обмена кандидатами. Candidate Manager ограничивает наборы, источники, адреса и TTL; кандидаты не становятся соединением до libp2p authentication. | `internal/coordination`, `internal/node/coordination.go`. |
| Reachability / network changes | Reachability Manager отделяет global AutoNAT v1 от per-address AutoNAT v2, listening addresses и unverified observations. Network monitor имеет polling/debounce и generation invalidation. | `internal/node/reachability.go`, `network_change.go`. |
| Connectivity services | Shared QUIC/UDP socket, Distributed/External STUN, finite port mapping, Relay v2/AutoRelay и DCUtR используют штатные механизмы libp2p/существующие managers; политика, readiness и evidence представлены отдельно. | `quic_shared.go`, `stun_state.go`, `external_stun.go`, `portmapping`, `relay.go`, `hole_punch.go`. |
| Invites | `internal/invite` содержит wire validators/canonicalization; `internal/node` оркестрирует candidate collection, session lifecycle, consent, checks и proof. v1/v2 сохранены; v3 — отдельный протокол. | `advanced_invite.go`, `interactive_invite.go`, `interactive_v3.go`, `internal/invite/*`. |
| TUI / CLI / IPC | TUI строит view из Snapshot/Events и вызывает Core API. Automation CLI обращается к уже запущенному profile Core через локальный IPC; он не создаёт второй Host. | `internal/tui`, `cmd/pornaul`, `internal/localapi`. |
| Chat | One-to-one text protocol на существующем защищённом Host; это application protocol, а не универсальный Data Plane. История ограничена памятью процесса. | `internal/chat`, `docs/chat-protocol.md`. |

### Зависимости и lifecycle

`internal/node` является крупным orchestration boundary: он соединяет registry, recovery, control, relay, candidate collection и диагностику, но большинство подсистем имеют отдельные файлы и собственные managers. Это осознанная точка композиции, а не само по себе доказательство плохого дизайна. Дробить package без конкретной цели (например, независимое тестирование политики либо владение состоянием) не рекомендуется.

`Node.Close()` сначала отменяет root context, закрывает Chat, помечает Interactive lifecycle закрывающимся и ждёт `workers`; затем закрывает LAN discovery, дожидается external STUN, закрывает managers, сохраняет Registry, закрывает DHT/локальный DCUtR/Relay и в конце Host. Source order выглядит согласованным. Статический обзор не подтверждает отсутствие гонок в каждом interleaving; такое утверждение требует профильных тестов и runtime evidence.

## 3. Аудит по направлениям

### Connectivity и Genesis

- **Direct transports:** Host использует TCP и QUIC v1; обычные участники могут слушать автоматически выбранные порты. QUIC reuse делит UDP socket между libp2p/QUIC и PRNL механизмами, где это поддержано. QUIC использует встроенный TLS 1.3; TCP transport upgrader предпочитает stock Noise, оставляя TLS для совместимости.
- **IPv4/IPv6:** кандидаты и reachability разделяются по address family; `publicInviteEndpoint`/Candidate Manager фильтруют пригодность кандидатов. Наличие локального listener не является доказательством публичного входящего пути.
- **Address sources:** listener, Identify observations, peer-assisted observation, Distributed STUN, External STUN, mapping, saved Registry и DHT hints различаются по происхождению/проверке. STUN observation, port mapping и успешный исходящий dial не объявляются подтверждением inbound reachability.
- **AutoNAT:** в Host включены штатный AutoNAT v2 и AutoNAT v1 service с библиотечными лимитами. Reachability worker подписан на libp2p events; глобальное и per-address состояние не принудительно определяется по роли. Небольшая сеть может оставить отдельные адреса или глобальное состояние `unknown`; это корректное отсутствие доказательств, не обязательно дефект.
- **Relay/DCUtR:** Circuit Relay v2, AutoRelay, reservation policy и DCUtR tracer отделены от ролей Bootstrap. Relay reservations и relayed connection различаются с заявленной готовностью. Обычный direct connection не равен подтверждённому DCUtR успеху. Известная нестабильность DCUtR интеграционных тестов остаётся KI-01.
- **Candidates / Genesis / Cold Join:** кандидаты проходят source/scope/TTL/identity checks. Recovery для возвращающегося профиля может использовать Registry и доступного обычного peer как entry point. При полном отсутствии доступной точки входа/relay либо пригодного прямого пути первое подключение не гарантируется. Полный ICE, peer-reflexive/triggered checks и гарантированная Genesis достижимость не реализованы; это scope limits, не дефекты сами по себе.
- **Network change:** монитор сопоставляет снимки интерфейсов, debounce-ит изменения и увеличивает generation после смены сети или длительного паузы; старые observations/candidates становятся stale для текущего поколения. Реальные длительные sleep/wake сценарии в Windows не проверялись.
- **Router mapping:** только активные PRNL listeners; finite lease и lifecycle находятся в port mapping manager. Mapping не меняет firewall и не является reachability proof. `disabled` policy должна исключать запросы к gateway.

### Recovery и долгосрочная автономность

В коде один `runRecovery()` worker (`node.go` запускает его один раз). Он формирует candidates из ограниченного Registry, отфильтрованных адресов, допустимых LAN hints и ограниченного числа холодных DHT lookups; выбирает кандидата, ограничивает dial concurrency и применяет экспоненциальный backoff с jitter. Каждая попытка ограничена контекстом; network generation и новые адреса могут влиять на retry. Успешное аутентифицированное соединение очищает соответствующую Recovery ошибку и retry state.

Recovery не заменяет dial backoff и transport ranker libp2p. `recoveryAddressPolicy.rank()` сначала вызывает штатный `swarm.DefaultDialRanker`, затем даёт ограниченное предпочтение недавно успешному адресу; connection gater отсекает неуместные локальные/частные hints с диагностическим исключением в пределах локальной подсети. Взаимодействие со всеми libp2p backoff/black-hole состояниями повторно не измерялось в этом аудите.

KI-20 подтверждает правильную границу отмены: Invite v3 cancellation — отмена конкретной сессии/check worker. Это не peer-wide ban, не Disconnect и не запрет независимому Recovery позже подключиться к тому же peer.

### Invites и candidate lifecycle

- Advanced Invite v2 и Interactive Invite v1/v2 используют подписанные/канонизированные сообщения с проверкой expected identity и абсолютных временных полей. Старые протоколы сохранены для совместимости.
- Interactive Invite v2 отделяет максимальный срок сессии, срок ручного действия, TTL кандидата и connectivity check window. Candidate Update подписан, связан с transcript и имеет последовательность; исходная подпись/время не изменяются. Если нет общего аутентифицированного signaling пути, нужен дополнительный out-of-band обмен.
- Interactive Invite v3 имеет отдельный wire protocol `/pornaul/interactive-invite/3.0.0`: timestamp-free signed messages, локальные monotonic deadlines после принятия, явное подтверждение responder identity/consent, candidate update и proof. Candidate Update требует отдельного локального approval перед dial. Replay state и сессии process-local и ограничены.
- KI-19 подробно разобран в [реестре находок](connectivity-core-findings.md#ki-19--interactive-v3-observation-id-capacity). Карта имеет лимит 256 fingerprints, не удаляет ID в течение процесса и начинает fail closed при заполнении. Это предотвращает повторную выдачу новому ID неизменившемуся observation после простого eviction, но может прекратить выпуск новых уникальных кандидатов. Источники новых fingerprints — сериализованный `InviteCandidate` из результата `CreateAdvancedInviteContext`; меняющиеся адрес, source, observation/expiry, network epoch или socket generation могут создать отличное содержимое. Скорость этого накопления не измерялась. Произвольное удаление записей небезопасно.

### Безопасность и trust boundaries

Проверенные свойства: libp2p защищённое соединение аутентифицирует Peer ID; Control State сверяет заявленный ID с remote соединения; Invite/Coordination сообщения проверяют подписи и ожидаемого участника; multiaddress проверяется относительно peer ID и scope; неизвестные Control message types сбрасываются; JSON ограничен по размеру; Control streams имеют deadlines; запросы наблюдения/времени имеют concurrency/rate/replay ограничения; локальный IPC ограничен profile, приватным endpoint и конечными deadlines; токены/identity не должны попадать в общую диагностику. Удалённые роли, reachability, relay readiness и endpoint claims остаются декларациями, не авторизацией.

Audit не выполнял fuzzing, malformed-message runtime campaign, систематический replay stress, pen-test, Windows ACL runtime test или проверку внешней поверхности на физической машине. Никакая подтверждённая удалённая эксплуатация в рамках этого обзора не установлена.

### Clock Resilience

`internal/networkclock` отделяет monotonic elapsed от wall time и предоставляет наблюдения, которые не являются UTC, не меняют системные часы, не дают права расширить TTL и не ранжируют кандидатов. v3 uses local monotonic deadlines after acceptance; older Invite formats still depend on absolute timestamps. Network generation participates in invalidation.

Не устранены календарные зависимости библиотеки/подсистем: TLS и QUIC certificate validity, Relay reservation expiry, AutoRelay refresh, DHT/Registry persisted freshness, legacy Invite expiry, QUIC token age и OS suspend/resume. KI-21: wrong-clock matrix не выполнялась, исторический `bad_certificate` root cause неизвестен. KI-22: список зависимостей подтверждён источниками/документацией, но runtime поведение после часов/сна не проверено. Не выводить из этого clock-skew причину одиночного TLS error.

### Resource management

| Область | Ограничение/жизненный цикл по коду | Оценка |
|---|---|---|
| Node workers | Workers, запущенные Core, регистрируются в `WaitGroup`; `Close` отменяет общий context и ждёт их перед закрытием host/managers. | Хорошая структура; динамический leak-test не запускался. |
| Очереди | Events, ping и sync очереди имеют ёмкость 128; clock observation queue — 32; dial semaphore — 2. | Ограничено; заполнение/потеря события зависит от конкретного enqueue пути, не измерялась. |
| Recovery | Один worker; одна ограниченная попытка одновременно через semaphore; до 4 активных recovery neighbors; backoff 2 s с exponential ceiling 2 min + jitter; попытки и DHT lookup с deadline. | Ограничено; multi-week soak не проведён. |
| Registry/routes | 256 peers/neighbors, 512 route/revision entries, ограниченные addresses/hints, TTL и persistence checks. | Bounded store. Snapshot-side maps отдельно рассмотрены в AUD-01. |
| Candidate Manager | До 12 кандидатов на peer, 5 min max TTL, 256 peer sets; expired entries pruned. | Bounded. |
| Control wire | JSON 16 KiB, до 64 state entries, stream deadline 5 s; observations concurrency 2 и ограниченные per-peer request/replay records. | Wire/requests bounded; remote state cache отдельно рассмотрен в AUD-02. |
| Invite v3 | До 32 sessions, до 4 на peer; bounded updates/proofs/dials and handler semaphore; observation map 256, fail closed. | Большинство структур ограничено; KI-19 — capacity/reuse trade-off. |
| Chat | bounded frame/payload, stream timeout, concurrency/rate/dedup and volatile history caps. | Не является general user data plane. |
| Local API | bounded JSON request, finite deadlines, concurrency cap, per-profile request rate; Unix socket/named pipe scoped to profile. | Проверяемая локальная граница; физический Windows runtime ещё нужен. |
| Discovered peer view | `discovered`, `lastActivity` и `latencies` maps сохраняют ID без видимого TTL/cap; `Snapshot()` включает каждую запись `discovered` в `KnownPeers`. | Структурный риск неограниченного роста и всё более дорогого Snapshot: AUD-01; нагрузка не измерена. |
| Control remote cache | `Service.remote` сохраняет по одному validated State на уникальный peer; в просмотренных путях нет TTL, глобального cap или удаления. | Структурный риск длительного роста: AUD-02; рабочий размер/скорость не измерены. |

Общий вывод для недель/месяцев: большинство протокольных и очередных структур ограничены, но текущая реализация не даёт полного доказательства bounded per-peer metadata по времени жизни процесса. До claims о бесконечной автономной работе следует закрыть AUD-01/AUD-02 и отдельно повторно оценить KI-19.

### Windows и cross-platform

Есть отдельные реализации profile locks: Linux использует OS file locking; Windows использует `LockFileEx` с немедленной эксклюзивной блокировкой, которая снимается закрытием handle. Windows IPC использует Named Pipe с ограничительным DACL; Linux — Unix socket с приватной директорией/правами. В TUI есть общие renderer и Windows terminal-specific capability checks; сеть строится на Go/libp2p cross-platform sockets.

На уровне исходников отмечены platform-sensitive зоны: Windows named-pipe ACL/runtime, console/Unicode, socket binding/UDP shared QUIC socket, интерфейсные события, пути/permissions и suspend/resume. Linux-only тесты не доказывают Windows поведение. Cross-build (который запрещён в текущем аудите) тоже не был бы runtime доказательством. Последняя физическая Windows validation отсутствует (KI-08).

### TUI / Automation CLI / IPC

TUI — адаптер Snapshot/Event/Core API; сетевые решения в нём не дублируются. Automation CLI адресует одну уже запущенную named profile через local IPC; start использует существующий profile identity lock. Invite file/stdin пути позволяют передавать полный URI вне PTY/clipboard. CLI предоставляет structured diagnostics и команды состояния/соединения/Invite/Chat.

Для ручных исследований без запуска дополнительного кода достаточно использовать production Automation CLI и sanitized JSON diagnostics. При ошибке отдельный endpoint, реально выбранный одной из конкурентных multiaddress dial attempts, может быть неизвестен; диагностика должна сообщать candidate set, выбранный transport/path только если он наблюдался, и исходную причину, не выдумывая конкретный адрес. Headless и TUI работают поверх одного Core.

## 4. Data Plane readiness

Текущий Core готов как Control Plane, но не как VPN/Exit/многошаговая пользовательская сеть. Реализованы identity, discovery, roles/capabilities, bounded state and candidate exchange, соединение с одним next hop, control streams и отдельный Chat application stream. Нет общего per-hop transport session abstraction, Xray/VLESS адаптера, системного VPN интерфейса, Exit или Transit forwarding, multiplexing пользовательского трафика и Data Plane route execution.

Перед v0.6 архитектурно нужны согласованные интерфейсы для транспорта одной next-hop сессии, обязательная привязка к authenticated Peer ID и явное разрешение сервиса, безопасное согласование секретов (не через Control/Registry/DHT), bounded admission/resource ownership, end-to-end защита, отмена/закрытие и наблюдаемость. Это prerequisites будущей работы, а не текущие дефекты. Ресурсная доступность, качество egress и балансировка должны остаться отдельными сервисами согласно существующим архитектурным решениям.

## 5. Известные ограничения и gates

| Известный пункт | Оценка этого аудита |
|---|---|
| KI-01 DCUtR integration instability | Остаётся публичным release blocker для общего утверждения о надёжном direct upgrade. Нужен повторяемый tracer-confirmed WAN/controlled сценарий. |
| KI-02/KI-05 WAN, NAT/CGNAT coverage | Единичные подтверждённые пути не представляют все типы сети. В этой задаче новые WAN проверки не проводились. |
| KI-03 Invite v2 candidate refresh | TTL не должен продлеваться искусственно. Out-of-band update остаётся usability/Genesis limit до отдельного signaling решения. |
| KI-04 cold join with no path | Фундаментальное ограничение: без reachable entry/peer/relay нет гарантии первого соединения. |
| KI-06 peer-assisted rejection | Причина прежнего события не реконструирована; не считать его устранённым. |
| KI-08 physical Windows runtime | Cross-platform source и тесты не заменяют физическую проверку целевого Windows runtime. |
| KI-13 observations/mappings | Это hints/evidence разного уровня, но не автоматическое доказательство публичного inbound endpoint. |
| KI-17 test-only parser | Остаётся ограничением test-only инструмента; production Invite CLI path не объявлять затронутым. |
| KI-18 WAN throughput | Измерений нет; не делать throughput claims. |
| KI-19 observation ID capacity | 256 fingerprints и fail-closed; подробно зарегистрирован отдельно, без дублирования в Known Issues. |
| KI-20 session cancellation | Ожидаемая session-scoped семантика, не peer ban и не disconnect. |
| KI-21/KI-22 clock | Ошибочная OS clock и suspend/resume не прошли runtime матрицу; TLS/QUIC time dependency остаётся. |

Эти пункты не все блокируют ограниченное ручное тестирование. В частности, узкие наблюдения Arch↔Pornaul нельзя распространять на все NAT. Для широких production/connectivity claims release blockers остаются открытыми.

## 6. Приоритеты исправлений

1. **До Core Freeze:** определить и закрыть bounded lifecycle для Snapshot peer metadata (AUD-01), а также для Control remote State cache (AUD-02); добавить тесты насыщения/удаления/стоимости Snapshot. Провести согласованный технический разбор KI-19, не удаляя fingerprint без доказательства сохранения no-renewal свойства.
2. **До расширения v0.6 реализацией:** совместно принять per-next-hop transport/session boundary и admission/authorization lifecycle; сохранить Control/Data Plane separation. Включить AUD-01/AUD-02 в freeze gate; не начинать реализацию до отдельного разрешения.
3. **До широких field/release заявлений:** закрыть KI-01, KI-02/KI-05, KI-08, а для Invite Genesis явно учесть KI-03 и KI-04. Испытания планируются отдельно, не выполнялись этим аудитом.
4. **Не блокировать отдельным rewrite:** `internal/node` не дробить без локально измеримой цели. Дальнейшее улучшение диагностики выбирать только если оно позволяет классифицировать существующую причину ошибки точнее, чем текущие structured snapshots.

Полный последовательный remediation plan в [дорожной карте аудита](connectivity-core-remediation-roadmap.md), ручная матрица — в [плане WAN](manual-wan-validation-plan.md).

## 7. Тестовая стратегия и Graphify

Тестовая инфраструктура содержит unit/integration tests для `node`, Registry/Recovery, Control, Coordination/Candidates, Invite v1/v2/v3, NetworkClock, identity, config, localapi, TUI, Chat, Relay, STUN и port mapping. Есть harness с `local-suite`, `existing`, `wan`, `wan-stream` и `local-v3`; для соединения harness обязан применять production Automation CLI/IPC Invite flow. Existing mode — read-only и не рестартует указанные Core. Fake-clock тесты покрывают временные политики без реального ожидания длительных сроков.

Рекомендуемая risk-based validation policy:

- **Небольшая локальная документация/UI:** профильные golden/snapshot tests только при изменении UI source; `git diff --check`.
- **Один компонент:** package tests с постоянным Go cache и `-p 1`; Race для изменяемого shared/concurrent state.
- **Межкомпонентное изменение:** релевантные package tests + production CLI local integration; проверить shutdown/cancel и диагностику.
- **Wire/security/identity/resource limits:** позитивные, malformed, oversized, replay, saturation и concurrency cases; targeted Race, совместимость схемы и полный suite перед release gate.
- **Большое изменение архитектуры/Connectivity Core:** полный suite, vet, нужные cross-builds и контролируемые integration tests; WAN только отдельным разрешением с бюджетом и диагностическим планом.

В текущем аудите тесты не запускались по заданному ограничению. Предыдущие PASS упоминаются только как исторические свидетельства исходных checkpoint, а не как проверка этой ветки.

Graphify помог быстро переходить от названных механизмов к исходным функциям и связанных downstream call sites. Широкие запросы были шумными и требовали сужения до точных symbols. В сохранённом Graphify benchmark небольшой sample из пяти tasks показал больше времени/вывода у graph-based flow, чем targeted `rg`; измеренной экономии токенов нет. Graphify — навигационная подсказка, source verification остаётся обязательной.

## 8. Ограничения аудита

- Статическое чтение текущего кода и документов; без запуска тестов, сборки, `vet`, Race Detector, runtime профилей и нагрузочного генератора.
- Ни одного WAN/SSH/удалённого эксперимента и изменения системного времени/сети.
- Нет физической Windows runtime проверки, многочасового/многодневного soak test и measurement memory/goroutines/FDs на заданной нагрузке.
- Не доказаны производительность, детерминированность всех гонок и поведение при adversarial high peer churn.
- Найденные AUD-01/AUD-02 требуют целевых tests и небольшой измерительной проверки до утверждения масштаба воздействия.
