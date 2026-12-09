# NAT.2.3 — Adaptive Connection Timing

## Область и checkpoint

Работа выполнена в worktree `/home/sly/PRNL Connect-nat23` на ветке `feature/nat-2-3-adaptive-connection-timing`, от NAT.2.2 `c5d82088a57ec6cb32c21400ace2e8720addc486`. Изменения кода зафиксированы локальным commit `d424ed767bbf2709535cbff87568229f8ec32cdf`; итоговый локальный checkpoint включает код, отчёт и документацию. Сгенерированный Graphify output остаётся локальным ignored artifact. Merge, push, release и работа после NAT.2.3 не выполнялись.

Изменён только ограниченный Interactive Invite v3 timing path и его тесты. Не менялись production connectivity policy, wire format, зависимости, transport, Data Plane, Recovery worker, общий session deadline, attempt budget, candidate TTL, consent, freshness или authentication.

## Architecture audit

- **Interactive Invite v3:** connectivity checks ограничены существующим окном 60 секунд. Session lifetime ограничен существующим локальным монотонным expiry (до 90 минут); manual action и candidate TTL остаются самостоятельными пределами. Ранее check context мог начинаться без учёта уже прошедшего времени session. Теперь время checks ограничено меньшим из оставшегося session lifetime и прежнего 60-секундного окна.
- **Dial и попытки:** каждый Interactive v3 dial сохраняет 7-секундный timeout. Общее число `Host.Connect` и разделение direct/Relay уже ограничены. При доступном Relay-кандидате одна попытка и полный dial timeout остаются резервом Relay. libp2p продолжает владеть адресным и transport scheduler.
- **Обратное подключение:** существующий responder после outbound check budget остаётся в состоянии ожидания входящего authenticated соединения в рамках прежней session lifetime. Новое ограниченное ожидание применяется только между оставшимися direct attempts: оно досрочно завершается при authenticated соединении именно с целевым Peer ID. Другие peers его не будят. Ожидание не удерживает dial semaphore и не создаёт worker на каждого candidate.
- **Recovery и Coordination:** их backoff, cancellation, deadlines, simultaneous connection и lifecycle остаются без изменений. Эта работа не добавляет второй scheduler и не копирует тайминги libp2p.
- **RTT evidence:** NAT.1 предоставляет RTT активного соседа, но наблюдение не привязано одновременно к конкретному endpoint/path и удалённому кандидату после disconnect; запись исчезает вместе с live-neighbor state. Поэтому свежего authenticated RTT, применимого к disconnected dial path, нет. Код не подменяет его глобальным или stale RTT и не запускает дополнительные probes. Сохраняется прежний ограниченный retry delay как fallback для Cold Genesis.
- **Clock:** решение об оставшемся времени опирается на локальный monotonic elapsed time. Wall-clock корректировки не продлевают check/session; повторные события и candidate refresh не продлевают исходный deadline.
- Новых диагностических событий, пользовательского diagnostics export, wire messages или IPC hooks не добавлено.

## Изменения timing

1. `interactiveV3CheckWindow` возвращает не более прежних 60 секунд и не более остатка anchored monotonic session expiry. Если expiry уже прошёл, checks не стартуют.
2. Для каждой прямой попытки рассчитывается оставшееся прямое окно. Из него сначала сохраняется полный dial timeout для каждой оставшейся direct attempt; при доступном Relay также сохраняется его полный timeout. Только остаток делится между оставшимися retry waits. Каждый wait не длиннее прежнего backoff. Когда свободного времени нет, следующий допустимый шаг начинается без дополнительной паузы.
3. Между attempts ожидание завершается по таймеру, отмене/deadline или `ConnectedF` для целевого Peer ID. Callback регистрируется с повторной проверкой connected state после регистрации, чтобы закрыть гонку. Завершение всегда останавливает timer/notifier.
4. Перед следующей попыткой код ещё раз проверяет authenticated connectedness и не инициирует ненужный dial, если обратное соединение уже установилось.

Это перераспределяет только время внутри существующего check window. Код не увеличивает общее время сессии, число attempts, время жизни Invite/Accept/Candidate Update или параллелизм. Успешный путь может закончить ожидание раньше; недоступный peer всё ещё расходует исходные ограниченные budgets.

## Проверки кода

Linux targeted component tests прошли:

```text
GOMAXPROCS=1 GOMEMLIMIT=600MiB GOPROXY=off go test -p 1 -count=1 -timeout=4m -run 'TestInteractive(SessionLocalExpiryIgnoresWallClockJumps|LocalDeadlineCannotExceedVersionLifetime|CandidateMonotonicTTLCannotBeRenewedByResigningOldObservation|NetworkGenerationInvalidatesPendingSession|V3NetworkGenerationInvalidatesLocalCandidateSnapshot|DirectFailureRetainsExistingRelayConnection|V3CancelStopsChecksWithoutRevivingSession|CheckCancelsRecoveryDialForSamePeer|V3CheckWindowIsCappedBySessionExpiry|V3LateAcceptAfterResponderDialBudget|V3DirectBudgetFallsBackToRelay|V3DirectRetryStopsOnLibp2pBackoff|WaitWakesForTargetAndDoesNotBlockOtherPeers|DialCancelsAfterAuthenticatedInboundConnection)|BoundedInteractiveRetryDelaySharesRemainingDirectBudget' ./internal/node
```

Проверены быстрый authenticated путь, отсутствие RTT fallback, deadline/session cap, monotonic clock jumps, stale candidate TTL, network generation invalidation, late authenticated reverse connection, cancellation, native libp2p backoff и Relay budget/preservation. Loopback test создаёт три узла: authenticated соединение с посторонним peer не завершает wait, целевой authenticated peer завершает, cancellation тоже освобождает wait. Он не имитирует NAT или задержку WAN.

Targeted Race Detector прошёл:

```text
GOMAXPROCS=1 GOMEMLIMIT=512MiB GOPROXY=off go test -race -p 1 -count=1 -timeout=4m -run 'TestInteractiveWaitWakesForTargetAndDoesNotBlockOtherPeers|TestInteractiveV3CancelStopsChecksWithoutRevivingSession|TestInteractiveDialCancelsAfterAuthenticatedInboundConnection' ./internal/node
```

Дополнительно прошли:

```text
GOMAXPROCS=1 GOMEMLIMIT=512MiB GOPROXY=off go vet -p 1 ./internal/node
GOMAXPROCS=1 GOMEMLIMIT=512MiB GOPROXY=off CGO_ENABLED=0 GOOS=linux GOARCH=amd64 GOTMPDIR=/var/tmp/prnl-nat23/after/gotmp go build -p 1 -o /var/tmp/prnl-nat23/finalbuild/pornaul-check-linux-amd64 ./cmd/pornaul
GOMAXPROCS=1 GOMEMLIMIT=512MiB GOPROXY=off CGO_ENABLED=0 GOOS=windows GOARCH=amd64 GOTMPDIR=/var/tmp/prnl-nat23/after/gotmp go build -p 1 -o /var/tmp/prnl-nat23/finalbuild/pornaul-check-windows-amd64.exe ./cmd/pornaul
```

Полный `go test ./...` и физический Windows runtime не запускались: изменение локализовано в Interactive v3 timing path и покрыто targeted lifecycle/Race тестами; Windows доказан только cross-compilation. Новых платформенных файлов нет.

## Laboratory A/B

Использованы две изолированные сборки `pornaul-lab`, один seed `20261208`, одинаковые топологии и прежний `connect-timeout`; baseline `c5d82088a57ec6cb32c21400ace2e8720addc486`, SHA-256 `f595a341e205419e9d207dd930fd13410c71fa9114cecc4a489f9319a21c5ebc`; after `d424ed767bbf2709535cbff87568229f8ec32cdf`, SHA-256 `d661032d482b0762805d13f299cf45087cd858982474a644e03131101e054df8`. Реальные Core процессы запускались только harness внутри task-owned namespaces с временными profiles/identities. Для каждого запущенного fixture cleanup прошёл.

Для каждого из перечисленных сценариев выполнялась команда `python3 -B -m lab.cli run` из указанного worktree, с локальным `lab/artifacts/pornaul-lab`, `--seed 20261208` и task-owned JSONL результатом. Baseline выполнялся из `/home/sly/PRNL Connect-nat22` с `--commit c5d82088a57ec6cb32c21400ace2e8720addc486`; after — из текущего worktree с `--commit d424ed767bbf2709535cbff87568229f8ec32cdf`:

```text
--topology public-public
--topology nat-public
--topology nat-nat
--topology nat-nat-single-double-portmap-a
--topology nat-nat --coordinator-relay
--topology latency-loss --delay-ms 100 --loss-percent 0
--topology no-route
```

Результаты сохранялись в `/var/tmp/prnl-nat23/results/{baseline,after}/{public-public,nat-public,nat-nat,nat-nat-portmap-a,nat-nat-relay,latency-100ms,no-route}.jsonl`. Для `latency-loss` harness вернул `results_written:false` / `UNSUPPORTED`; этот запуск не создал Core result.

| Сценарий | NAT.2.2 baseline | NAT.2.3 after | Интерпретация |
|---|---|---|---|
| Public ↔ Public | Direct QUIC PASS; session proof, Control, Ping, Chat, cleanup PASS; 43/49 ms | Те же проверки PASS; 45/64 ms | Исход и путь совпали; единичные времена не показывают ускорение. |
| NAT ↔ Public | Direct QUIC PASS; proof/Control/Ping/Chat/cleanup PASS; 37/51 ms | Те же проверки PASS; 43/64 ms | nftables/conntrack mapping/filtering приближены. |
| NAT ↔ NAT | TIMEOUT; proof не установлен; cleanup PASS | То же TIMEOUT; cleanup PASS | Условия модели приближены; причина не устанавливается по доступной телеметрии. |
| Single NAT ↔ Double NAT, UDP port forward на стороне A | Direct QUIC PASS; proof/Control/Ping/Chat/cleanup PASS; 45/64 ms | Те же проверки PASS; 46/62 ms | Лабораторное перенаправление подтверждено; mapping/filtering приближены. |
| NAT ↔ NAT с локальным coordinator/Relay (3 Core) | TIMEOUT; Relay enabled; cleanup PASS | То же TIMEOUT; cleanup PASS | Совпадает с нестабильным fixture из предыдущего checkpoint; не классифицируется как регрессия NAT.2.3. LAB.3.2 ранее проходил. |
| 100 ms `latency-loss`, loss 0% | `UNSUPPORTED`, Core NOT RUN | `UNSUPPORTED`, Core NOT RUN | Topology setup VERIFIED, но harness отказывается делать Core performance inference для этой модели; это не сетевой результат. |
| Negative control `no-route` | Итог `NO_ROUTE`, Core surfaced `TIMEOUT`, route lookup `NO_ROUTE`; cleanup PASS | То же; cleanup PASS | Контроль остаётся корректным на уровне topology/backend; Core пока выдаёт общий timeout. |

Измерения успешных запусков составляют один парный seed на сценарий и не являются статистической выборкой. Успешные сценарии завершились до retry wait, поэтому они подтверждают отсутствие верхнеуровневого регресса, но не timing gain. Для timeout сценариев harness не сообщает authenticated time-to-connection, фактические per-address attempts или выбранный endpoint. Транспорт в успешных случаях — QUIC. DCUtR не был частью этих сценариев.

Независимо калиброванного packet-loss Core fixture, поддерживаемого delayed-reverse Core сценария и валидированного latency Core режима в текущей лаборатории нет. Existing loopback integration и `TestInteractiveV3LateAcceptAfterResponderDialBudget` проверяют ожидание authenticated reverse connection локально, но не воспроизводят WAN timing.

Coordinator/Relay fixture запущен парно. Обе версии завершились TIMEOUT с cleanup PASS и одинаковыми failure codes; это сохраняет открытый вопрос нестабильности, не доказывает потерю Relay path и не обосновывает отдельное исправление Relay в NAT.2.3. Targeted тесты отдельно подтверждают сохранение имеющегося Relay fallback после direct failure.

## Ограничения и обязательные NAT.2.5 проверки

- **Warm-state Recovery matrix** остаётся обязательной: сохранённый authenticated Direct path, не менее двух candidates, обычный Recovery, сравнение baseline/after фактического порядка попыток, выбранного endpoint, authenticated restoration path и monotonic recovery time; добавить cold control, stale evidence, generation changes, независимые повторы, Relay fallback и cleanup.
- Harness не показывает фактические per-address dial events или выбранный адрес. Нужна санитизированная трассировка отдельно для PRNL plan и фактических действий libp2p; диагностика должна быть read-only и не менять candidate set/policy.
- Добавить поддерживаемый delayed-reverse Core fixture и timing-повтор с реальной задержкой только после подтверждения модели. Текущий `latency-loss` Core run — `UNSUPPORTED`; не выдавать topology check за PRNL experiment.
- Сохранить диагностику нестабильности coordinator/Relay fixture и повторить его только в рамках согласованной NAT.2.5 матрицы. Симметричный TIMEOUT этого запуска не приписан NAT.2.3.
- Проверки не оценивают полевое оборудование, Windows runtime или публичный интернет. WAN, SSH, внешние probes, field tests и пользовательские profiles/identities не использовались.
- NAT.2.4 и NAT.2.5 не начинались. Data Plane не менялся. Merge, push и release не выполнялись.

## Graphify

- Graphify использован первым для архитектурной навигации; production выводы перепроверены в исходниках и тестах.
- `python3 -B scripts/graphify_project.py --check`, `build` и `--freshness`: PASS; Graphify 0.9.53, 304 inputs, 4,508 nodes, 12,052 edges, 207 communities, freshness CURRENT.
- `graphify-out/graph.html` прошёл Python `HTMLParser`; размер 5,078,892 bytes. Generated Graphify artifacts remain ignored/local.
- Graphify output остаётся локальным development artifact и не является runtime dependency.
