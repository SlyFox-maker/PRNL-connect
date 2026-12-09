# NAT.2.2 — Адаптивное планирование попыток подключения

## Область и результат

Работа ведётся в локальной ветке `feature/nat-2-2-adaptive-connection-scheduling` от NAT.2.1 `5a7b9c12e7b7decc753920e3ed123267cca8425d`. Цель этапа — экономно планировать уже разрешённые PRNL подключения, не заменяя scheduler libp2p и не меняя протоколы.

Реализованы два узких улучшения:

1. Активный `Host.Connect` теперь отменяется, когда в тот же момент появляется аутентифицированное соединение с целевым Peer ID через другой путь. Результат считается успешным только после проверки connection state; inbound connection проходит обычную libp2p authentication. Это применяется к существующим PRNL Connect-вызовам, включая Interactive Invite, Recovery/manual policy, Coordination и Relay diagnostic.
2. Interactive Invite v3 прекращает повторять прямой план после штатного `swarm.ErrDialBackoff` libp2p. Ошибка сохраняется в существующей локальной evidence-модели; дополнительно испускается ограниченное событие `interactive-v3-direct-dial-backoff`. Уже зарезервированный бюджет Relay остаётся доступен.

Попытки, параллелизм, сроки и объём истории не увеличены; новый транспорт, wire field, зависимость, worker или Host не добавлены.

## Architecture audit

- libp2p `Host.Connect` и его swarm dial worker принимают полный `AddrInfo`, группируют и ранжируют адреса, применяют QUIC/TCP и IPv4/IPv6 priorities, relay delay, backoff и адресную конкуренцию. PRNL оставляет этот адресный scheduler libp2p.
- PRNL Interactive Invite v3 имеет один bounded worker на сессию, 60-секундное connectivity window, максимум шесть `Host.Connect` calls, ограниченный direct budget с зарезервированным Relay call, отдельный timeout на dial и отмену при завершении сессии/узла. Ранее результат проверялся только после возврата `Host.Connect`; теперь аутентифицированный путь может прекратить лишний активный dial.
- v3 передаёт direct candidates одним планом в `Host.Connect`; транспортный/family ranking остаётся в libp2p. Peer-specific доказательства NAT.1 не превращаются в новый порядок per-address попыток v3: NAT.2.1 использует их в Recovery, а существующий swarm ranker применяет ограниченное предпочтение недавним успешным адресам. Ни единичная ошибка, ни STUN claim не делают candidate недопустимым.
- v3 сохраняет проверенные `Source`/`Claim`, provenance и candidate freshness. NAT.2.2 не создаёт отдельную source-priority очередь для этих адресов: Host API не предоставляет PRNL peer-aware per-address scheduler, а его замена продублировала бы swarm policy. Поэтому эффект source-priority внутри v3 и соответствие внутреннего порядка фактическим dial событиям остаются непроверенными и требуют NAT.2.5 diagnostics.
- Recovery сохраняет NAT.2.1 ranking, backoff, fairness и Coordination fallback. Coordination уже сортирует coordinator/candidate priority, применяет общий deadline и пробует нормальный и simultaneous connect в пределах имеющегося бюджета.
- v2 уже прекращает бесполезный повтор при libp2p dial backoff; новый backoff stop закрывает обнаруженное отличие v3.

Не вводились собственная per-address гонка, второй scheduler, новые сетевые проверки, изменение source confidence, изменение Relay policy или candidate filtering. Точные попытки по каждому адресу пока не наблюдаемы через существующую Core diagnostics.

## Изменения планирования и гарантии

Отключение лишнего dial основано на событии `network.NotifyBundle.ConnectedF` для требуемого удалённого Peer ID и повторной проверке Connected/Limited state вокруг регистрации callback. Другие Peer ID не отменяют план. Контекст и notifier всегда освобождаются при завершении вызова.

Остановка v3 при `ErrDialBackoff` запрещает только повтор той же прямой серии, которую libp2p уже временно считает бесполезной. Временные ошибки других типов оставляют оставшиеся bounded direct attempts доступными. Если есть Relay candidate, один вызов по-прежнему зарезервирован; отмена/ошибка direct не отнимает его.

## Проверки кода

Выполнены на Linux в task-owned профилях/loopback:

- Targeted component tests: PASS. Выполненные команды:

```text
GOMAXPROCS=1 GOMEMLIMIT=600MiB go test -p 1 -count=1 -run 'TestInteractiveDialCancelsAfterAuthenticatedInboundConnection|TestInteractiveV3DirectRetryStopsOnLibp2pBackoff|TestInteractiveV3DirectBudgetFallsBackToRelay|TestInteractiveDirectFailureRetainsExistingRelayConnection|TestInteractiveV3AsymmetricGenesis' ./internal/node
GOMAXPROCS=1 GOMEMLIMIT=600MiB go test -p 1 -count=1 -timeout=3m -run 'Test(RecoveryAutomaticallyCoordinatesAfterDirectDialFailure|PeerAssistedGenesisUsesAuthenticatedCoordinator|PeerAssistedGenesisRetainsRelayFallback|RecoveryDefersCoordinationForLibp2pBackoffAndUDPBlackHole|RecoveryUsesAlternativeAndPersistsIdentity|DialConcurrencyIsBounded|InteractiveV3CancelStopsChecksWithoutRevivingSession|InteractiveSessionCancellationIsBounded)$' ./internal/node
```

- Targeted Race Detector: PASS.

```text
GOMAXPROCS=1 GOMEMLIMIT=600MiB go test -race -p 1 -count=1 -timeout=3m -run 'TestInteractiveDialCancelsAfterAuthenticatedInboundConnection|TestInteractiveV3CancelStopsChecksWithoutRevivingSession|TestRecoveryAutomaticallyCoordinatesAfterDirectDialFailure|TestDialConcurrencyIsBounded' ./internal/node
```
- Тесты создавали два реальных libp2p узла на loopback; handshake stub задерживал один локальный dial, пока второй путь не установил authenticated connection. Это проверяет cancellation path, не NAT traversal.
- `GOMAXPROCS=1 GOMEMLIMIT=512MiB GOPROXY=off go vet -p 1 ./internal/node`: PASS.
- Linux amd64 build: `GOMAXPROCS=1 GOMEMLIMIT=512MiB GOPROXY=off CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -p 1 -o /var/tmp/prnl-nat22-results/build/pornaul-check-linux-amd64 ./cmd/pornaul` — PASS.
- Windows amd64 cross-build: `GOMAXPROCS=1 GOMEMLIMIT=512MiB GOPROXY=off CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -p 1 -o /var/tmp/prnl-nat22-results/build/pornaul-check-windows-amd64.exe ./cmd/pornaul` — PASS. Physical Windows runtime: NOT RUN.

Полный `go test ./...` не запускался: изменён ограниченный node dial lifecycle, и затронутый компонент прошёл targeted tests, Race Detector, vet и обе cross-build цели. Физический Windows runtime не подтверждён.

## Laboratory A/B

Используются раздельные `pornaul-lab` сборки, одинаковый seed `20261208`, commit argument `5a7b9c12e7b7decc753920e3ed123267cca8425d`, одинаковые сценарии и изолированные временные профили. Baseline binary SHA-256 `02abfd1ad08398f0355f4ff83ec1c4d570ff0de1a66b5d62fcf7c74b8139f1b1`; NAT.2.2 working-tree binary SHA-256 `bd354d03a840675a1928f7296b2307abb68f346a2060f6784e0f9e4c03973cfe`.

| Топология | NAT.2.1 baseline | NAT.2.2 after | Замечания |
|---|---|---|---|
| Public ↔ Public | Direct QUIC PASS; proof/Control/Ping/Chat/cleanup PASS; dialers B,A; 51/54 ms | Direct QUIC PASS; те же проверки PASS; dialers B,A; 38/49 ms | Один парный запуск; разница времени не доказывает ускорение scheduler. |
| NAT → Public | Direct QUIC PASS; proof/Control/Ping/Chat/cleanup PASS; dialers A,A; 38/63 ms | Direct QUIC PASS; checks PASS; dialers A,A; 34/55 ms | Mapping/filtering приближены nftables/conntrack. |
| Public → NAT | Direct QUIC PASS; proof/Control/Ping/Chat/cleanup PASS; dialers B,B; 39/61 ms | Direct QUIC PASS; checks PASS; dialers B,B; 37/65 ms | Mapping/filtering приближены nftables/conntrack. |
| NAT ↔ NAT | TIMEOUT; cleanup PASS | TIMEOUT; cleanup PASS | Причина не установлена; per-address попытки недоступны. |
| Single NAT ↔ Double NAT (1↔2 layers) | TIMEOUT; cleanup PASS | TIMEOUT; cleanup PASS | Модель приближена; packet capture не выполнялся. |
| Double NAT ↔ Single NAT (2↔1 layers) | TIMEOUT; cleanup PASS | TIMEOUT; cleanup PASS | Модель приближена; packet capture не выполнялся. |
| Single↔Double NAT, port mapping side A | Direct QUIC PASS; proof/Control/Ping/Chat/cleanup PASS; mapping evidence PASS; dialers B,B; 35/62 ms | Direct QUIC PASS; checks and mapping PASS; dialers B,B; 39/58 ms | Перенаправление подтверждено только для task-owned router. |
| Single↔Double NAT, port mapping side B | Direct QUIC PASS; proof/Control/Ping/Chat/cleanup PASS; mapping evidence PASS; dialers A,A; 34/63 ms | Direct QUIC PASS; checks and mapping PASS; dialers A,A; 46/62 ms | На стороне B проверены оба router layers. |
| NAT ↔ NAT + local coordinator/Relay | TIMEOUT; cleanup PASS | TIMEOUT; cleanup PASS | Тот же верхнеуровневый failure fingerprint; LAB.3.2 ранее проходил. Причина не установлена. |
| Negative control `no-route` | Lab route lookup `NO_ROUTE`, Core `TIMEOUT`, итог topology `NO_ROUTE`; cleanup PASS | Lab route lookup `NO_ROUTE`, Core `TIMEOUT`, итог topology `NO_ROUTE`; cleanup PASS | Harness подтверждает отсутствие маршрута; Core пока не отдаёт типизированный `NO_ROUTE`. |

Каждый запуск — единичный результат с одним seed, не статистическая выборка. Harness показывает итоговых transport dialers, а `attempt_count` и фактический порядок внутренних per-address попыток недоступны (`UNAVAILABLE_FROM_CURRENT_CORE_DIAGNOSTICS`). Поэтому эти данные не измеряют candidate scheduling и подтверждают только связность в данных fixtures. Ресурсный gate несколько раз отклонял запуск до старта Core при памяти ниже 1 GiB; после восстановления ресурса вся выбранная парная матрица завершилась. Отказы gate классифицировались `UNSUPPORTED`, не как сетевой результат.

Coordinator/Relay fixture в baseline завершилась TIMEOUT. В ранее принятой истории LAB.3.2 аналогичная fixture проходила; отдельное исправление Relay не входит в NAT.2.2. Неудачный Direct path не считается доказательством потери Relay и не приписывается изменению NAT.2.2 без парного after evidence.

## Оставшиеся проверки и NAT.2.5

- Обязательная warm-state Recovery matrix остаётся открытой: сохранить authenticated Direct history и два кандидата, инициировать обычный Recovery, сравнить baseline/after порядок попыток, выбранный endpoint, восстановленный authenticated path и monotonic recovery time; включить cold control, stale evidence, generation changes, Relay fallback, независимые повторы и cleanup.
- Лаборатории пока не хватает безопасной трассировки scheduler plan против фактических libp2p per-address dial events и выбранного endpoint. Это добавить в NAT.2.5 как необходимую diagnostic capability, не меняющую решения и candidate set.
- Парная матрица не выявила изменения верхнеуровневого PASS/TIMEOUT/NO_ROUTE между binaries. Успешные сценарии сохранили тот же итоговый dialer. Время single-run различается в обе стороны; скрытый per-address order не позволяет связать эти различия с scheduler. Эти запуски не измеряют отдельно раннюю отмену конкурентного dial или остановку повторов по backoff.
- Подтверждённые изменения кода — раннее прекращение лишнего активного dial при authenticated альтернативном соединении и прекращение повторов v3 после native libp2p backoff. Измеренное улучшение scheduler не доказано.
- Физический Windows runtime, WAN/SSH/external probes и field tests не выполнялись. Lab остаётся приближённой; её PASS не подтверждает публичный интернет.
- Graphify: использован первым для архитектурной навигации; scoped update завершён. Статус итоговой freshness в checkpoint: CURRENT.
