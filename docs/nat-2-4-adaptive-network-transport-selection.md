# NAT.2.4 — Adaptive Network & Transport Selection

## Область и checkpoint

Работа велась в worktree `/home/sly/PRNL Connect-nat24` на ветке `feature/nat-2-4-adaptive-network-transport-selection`, от принятого NAT.2.3 checkpoint `088723a3f56708a3aad3e4987ff3c8f1cebe56f9`. Изменение кода зафиксировано локальным commit `9d7f1be46703322b9563c7574149f773e2dfe091` (`Invalidate cached interfaces on network generation change`). Итоговый local checkpoint включает следующий documentation commit. Merge, push и release не выполнялись.

Реализация узкая: после обнаруженного network change Recovery больше не использует до 30 секунд кэш старых interface prefixes. Сетевой scheduler, transport set, системные маршруты, protocol, dependencies и Data Plane не менялись.

## Architecture audit

- **libp2p остаётся владельцем dial scheduling.** В pinned go-libp2p `v0.50.0` `swarm.DefaultDialRanker` уже ранжирует существующие QUIC/TCP адреса, IPv6/IPv4 и Relay. Он сохраняет Happy-Eyeballs-подобный fallback: IPv6 получает первую попытку, IPv4 не исключается, TCP откладывается относительно QUIC, а Relay получает ограниченную задержку, когда есть Direct candidates. Внутренний swarm scheduler управляет параллельными address dials, backoff и black-hole suppression.
- **Recovery не подменяет этот механизм.** `recoveryAddressPolicy.rank` начинает с `swarm.DefaultDialRanker`, затем применяет уже существующее ограниченное предпочтение для свежего успешного exact endpoint. NAT.1 допускает только peer-specific, authenticated, свежие observations текущих network/socket generations; отдельный адрес не получает доказательство достижимости от соседнего адреса.
- **Network monitor уже наблюдает локальную конфигурацию.** Существующий монитор опрашивает адреса интерфейсов и по одному source-route probe для каждой IP family, не отправляя пакет в сеть назначения и не изменяя таблицу маршрутов. После подтверждённого изменения он увеличивает network generation, инвалидирует сетевые observations, инвалидирует pending Interactive Invite state и будит существующий Recovery worker.
- **Найденный разрыв:** Recovery policy кэшировала interface prefixes до 30 секунд. При переходе на новую сеть после инкремента generation и пробуждения Recovery фильтрация private/shared address hints могла кратковременно опираться на старую классификацию интерфейсов. Это было особенно важно для защиты от dial к адресу, похожему на локальную container/virtual subnet.
- **Изменение:** `pollNetworkChange` теперь инвалидирует этот кэш сразу после получения нового snapshot/change и до обновления reachability generation и пробуждения Recovery. Следующий policy check перечитывает интерфейсы ОС. Инвалидация синхронизирована тем же mutex, что и чтение/обновление кэша.
- **IPv4/IPv6 и transports:** default configuration уже включает IPv4/IPv6 TCP и QUIC listeners. PRNL использует общий QUIC UDP socket; libp2p host поддерживает существующие TCP/Noise, TCP/TLS и QUIC пути. Кандидаты другого transport/IP family остаются доступными по действующему ranker при неуспехе предпочитаемого пути. Новые транспорты, candidate kinds, scheduler, probes и route changes не добавлялись.
- **Несколько сетевых интерфейсов:** listener binding и системная таблица маршрутов остаются владельцами выбора исходящего пути. PRNL не выбирает source interface для каждого candidate и не запускает параллельные source-bound sockets. Без transport/route-control расширения безопасно и кроссплатформенно испытывать независимые source paths нельзя; в NAT.2.4 такой механизм не имитируется.
- **Evidence не расширяется:** наличие адреса интерфейса или route probe не считается достижимостью. Candidate transport/IP observations не переносятся на другой endpoint. Relay остаётся допустимым fallback по существующим правилам.

## Изменённое поведение

Добавлен метод `recoveryAddressPolicy.invalidateInterfaceCache()`. `Node.pollNetworkChange` вызывает его для нового network snapshot/change до обновления generation и до `wakeRecoveryAfterNetworkChange`. Initial network baseline также инвалидирует кэш, что безопасно приводит к свежему чтению интерфейсов при следующей классификации.

Добавлены регрессии, подтверждающие сохранение IPv4-only и IPv6-only candidates, QUIC→TCP fallback delay, исключение UDP hint без поддерживаемого libp2p transport, явную инвалидизацию/перечитывание interface cache и concurrent cache read/invalidation. Существующие fairness, attempt budgets, cancellation, generation freshness, Relay fallback и Relay preservation остаются без изменения.

## Проверки кода

Targeted component tests прошли:

```text
GOMAXPROCS=1 GOMEMLIMIT=512MiB GOPROXY=off go test -p 1 -count=1 -timeout=4m -run 'TestUsableRecordAddressesRetainsSupportedTransportFallbacks|TestRecoveryRankerPreservesSingleStackAndTransportFallbacks|TestRecoveryRankerKeepsNativeIPv6ToIPv4FallbackSchedule|TestRecoveryAddressPolicyRefreshesInterfaceCacheAfterInvalidation|TestRecoveryAddressPolicyInterfaceRefreshAndInvalidationAreConcurrentSafe|TestNetworkChangeMonitorReportsIPv4AndIPv6RoutesIndependently|TestNetworkChangeMonitorDebouncesAddressAndRouteChanges|TestNetworkChangeMonitorDetectsRouteLossAndLongPause|TestNetworkGenerationMakesPreviousReachabilityAndIdentifyObservationsStale|TestInteractiveV3NetworkGenerationInvalidatesLocalCandidateSnapshot|TestConnectFallsBackAcrossTransportAddressesFromOneInvitation|TestRecoveryCandidateRankingUsesFreshPathWithoutBreakingFairnessOrRelayFallback|TestInteractiveV3DirectBudgetFallsBackToRelay|TestInteractiveDirectFailureRetainsExistingRelayConnection|TestIPv6DirectEntryPointOverTCPAndQUIC' ./internal/node
```

Вывод: `ok .../internal/node 33.226s`.

Targeted Race Detector прошёл:

```text
GOMAXPROCS=1 GOMEMLIMIT=512MiB GOPROXY=off go test -race -p 1 -count=1 -timeout=4m -run 'TestRecoveryAddressPolicyInterfaceRefreshAndInvalidationAreConcurrentSafe|TestRecoveryAddressPolicyRefreshesInterfaceCacheAfterInvalidation|TestNetworkChangeMonitorReportsIPv4AndIPv6RoutesIndependently|TestInteractiveNetworkGenerationInvalidatesPendingSession|TestRecoveryCandidateRankingUsesFreshPathWithoutBreakingFairnessOrRelayFallback' ./internal/node
```

Вывод: `ok .../internal/node 1.208s`.

Проверки compile-time lab isolation прошли в стандартной и lab-tag сборках:

```text
GOMAXPROCS=1 GOMEMLIMIT=512MiB GOPROXY=off go test -p 1 -count=1 -run 'TestStandardBuildExposesNoLaboratoryRuntimeInterface|TestStandardBuildRejectsLaboratorySTUNFlag|TestStandardRuntimeRejectsLaboratorySTUNProvider' ./cmd/pornaul ./internal/config ./internal/node
GOMAXPROCS=1 GOMEMLIMIT=512MiB GOPROXY=off go test -p 1 -tags pornaul_lab -count=1 -run 'TestLaboratoryRuntimeRejectsObserverOutsideIsolatedHarness|TestLaboratorySTUNRequiresManualIsolatedObserver|TestLaboratoryCoreAllowsOnlyConfiguredManualObserver' ./cmd/pornaul ./internal/config ./internal/node
GOMAXPROCS=1 GOMEMLIMIT=512MiB GOPROXY=off go vet -p 1 ./internal/node
```

Все три команды завершились успешно. Linux amd64 и Windows amd64 CGO-disabled cross-builds `./cmd/pornaul` завершились успешно. Windows binary распознан как PE32+ x86-64; это не native Windows runtime evidence. Полный `go test ./...`, полный `go vet ./...` и физический Windows runtime не запускались: изменения локализованы в Recovery interface cache и покрыты component/race/isolation checks. Новых platform-specific файлов нет.

Точные cross-build команды:

```text
GOMAXPROCS=1 GOMEMLIMIT=600MiB GOPROXY=off GOTMPDIR=/var/tmp/prnl-nat24/gotmp CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -p 1 -o /var/tmp/prnl-nat24/build/pornaul-linux-amd64 ./cmd/pornaul
GOMAXPROCS=1 GOMEMLIMIT=600MiB GOPROXY=off GOTMPDIR=/var/tmp/prnl-nat24/gotmp CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -p 1 -o /var/tmp/prnl-nat24/build/pornaul-windows-amd64.exe ./cmd/pornaul
```

## Laboratory A/B

Использованы отдельные локальные `pornaul-lab` сборки, каждая из своего worktree, с seed `20261208`, одинаковым topology name и harness. Baseline commit `088723a3f56708a3aad3e4987ff3c8f1cebe56f9`, бинарный SHA-256 `4758237e472c1c44391e9a038cd75e52c2c07e5a59c338c565453fa643b456a7`; after code commit `9d7f1be`, SHA-256 `3ee9ceba3a239c9ae172f2914fa8bd987cffc2ba98e5e3a1389308e0fa8293fc`. Core процессы запускались только harness внутри task-owned rootless namespaces с временными profiles/identities. Preflight подтвердил `external_network_access=false`, `host_network_namespace_modified=false`; cleanup каждого запуска PASS.

| Топология, seed / experiment ID | NAT.2.3 baseline | NAT.2.4 after | Оценка |
|---|---|---|---|
| Public↔Public, `20261208` / `18a81b0c089886a0f4fe` | PASS; Direct QUIC; proof, Control, Ping, bidirectional Chat, cleanup PASS; 41/63 ms; dialers B,A | То же PASS; 37/52 ms; dialers B,A | Outcome/path совпали. Одна выборка не доказывает ускорение. |
| NAT↔Public, `20261208` / `53d7a893759a132414c0` | PASS; Direct QUIC; проверки и cleanup PASS; nftables/conntrack NAT **APPROXIMATED**; 43/53 ms; dialers A,A | То же PASS; 49/73 ms; dialers A,A | Outcome/path совпали; mapping/filtering не является точной моделью. |
| Public↔NAT, `20261208` / `958625c54a8f418ac968` | PASS; Direct QUIC; проверки и cleanup PASS; NAT **APPROXIMATED**; 48/67 ms; dialers B,B | То же PASS; 50/69 ms; dialers B,B | Outcome/path совпали. |
| Negative control `no-route`, `20261208` / `11af51878f5b00dea74e` | Topology status `NO_ROUTE`, Core `TIMEOUT`, cleanup PASS; route lookup `NO_ROUTE` | То же `NO_ROUTE` / Core `TIMEOUT`, cleanup PASS | Правильный контроль на уровне топологии; Core пока сообщает общий `v3_connectivity_timeout`, не typed `NO_ROUTE`. |

Успешные run имели `session_proof=PASS`, `control_ping=true`, `chat_bidirectional_acknowledged=true`, `path_classification=Direct`, `transport=QUIC`. Время — две короткие проверки pinned/unpinned из каждого запуска, не распределение времени и не измерение scheduler gain. Harness не сообщает фактический `attempt_count`, per-address dial events или полный выбранный endpoint. Временные profiles генерируют новые identities; Peer ID ordering изменился между baseline/after в NAT↔Public и Public↔NAT парах (`A_LT_B`/`B_LT_A`). Поэтому пары контролируют seed и topology, но не identity/order; это ограничивает причинное сравнение. Топология и elapsed times не подтверждают корректность выбора IPv6/TCP или независимого физического интерфейса.

### Лабораторные границы

- Core NAT experiments в этом harness используют IPv4 и QUIC. IPv6-only и dual-stack Core fixtures отсутствуют; существующие unit tests проверяют сохранение IPv6 и Happy-Eyeballs fallback, а не IPv6 лабораторное соединение.
- `topology-check --topology ipv6-unavailable --seed 20261208` завершился `VERIFIED`: оба endpoint namespace имели 0 global IPv6 addresses и 0 default IPv6 routes; `core_experiment=NOT_RUN`, cleanup PASS, внешний доступ отсутствовал. Это подтверждает только лабораторное отсутствие IPv6, не выбор Core. `topology-check --topology udp-unavailable --seed 20261208` вернул `UNSUPPORTED` (`unsupported_topology`), cleanup PASS: UDP-only blocking и TCP Core fallback fixture отсутствуют. `latency-loss` проверяет установку `tc`, но не даёт подтверждённого Core timing evidence.
- Coordinator/Relay fixture отдельно не запускался: на NAT.2.3 он был нестабилен, а NAT.2.4 не меняет Relay orchestration. Ветка Direct-to-Relay и сохранение существующего Relay проверены targeted Go regressions. Причина нестабильности остаётся обязательным вопросом NAT.2.5.
- На successful A/B run packet capture не запрашивался. Kernel NAPT остаётся приближением, не подтверждением точной mapping/filtering модели.
- Lab использует один seed на topology/checkpoint. Peer ID ordering не закреплён harness’ом, поэтому результаты показывают только наблюдённые исходы, не статистическое или причинное улучшение.

## Обязательные NAT.2.5 проверки

Сохранить без сокращения существующие требования:

- Warm-state Recovery с сохранённым authenticated Direct history и минимум двумя кандидатами; триггер обычного Recovery; A/B сравнение порядка реальных per-address попыток, выбранного endpoint, authenticated restoration path и monotonic recovery time.
- Cold control, stale evidence, network/socket generation changes, независимые повторы, delayed reverse connection, latency только при подтверждённой Core-модели, Direct/Relay и cleanup.
- Sanitized диагностика отдельно для PRNL candidate plan и фактических libp2p per-address dial events; фиксировать endpoint и transport, не меняя candidate set или policy.
- Диагностика нестабильности coordinator/Relay fixture и повтор только в согласованной NAT.2.5 матрице.
- IPv6-only/dual-stack, TCP/UDP availability и network-path-change Core scenarios, если harness получит поддерживаемые fixtures; сравнение накопленных NAT.2 изменений с эквивалентным baseline.

NAT.2.5 и NAT.3 не начинались. Не выполнялись WAN, SSH, внешние probes, merge, push или release. Пользовательские profiles/identities и Data Plane checkpoints не затрагивались. Физический Windows runtime — **NOT RUN**.

## Graphify

Graphify использован первым для архитектурной навигации; выводы перепроверены исходниками и тестами. `python3 -B scripts/graphify_project.py --check`, `build`, `--freshness` и HTML parser validation прошли. Graphify 0.9.53: 305 inputs, 4,524 nodes, 12,075 edges, 215 communities; freshness CURRENT; `graph.html` 5,095,726 bytes. Сгенерированные Graphify artifacts остаются local/ignored и не являются runtime dependency.
