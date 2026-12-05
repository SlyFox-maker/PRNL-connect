# План ручной WAN-валидации Connectivity Core

План подготовлен, эксперименты в рамках этого плана не проводились. Он не разрешает SSH, удалённые изменения или сетевые настройки. Выполнять отдельным согласованным заданием после выбора одного итогового checkpoint и получения согласия владельцев тестовых машин. Сборки Arch, Windows и Ubuntu должны быть привязаны к одному и тому же `git rev-parse HEAD`; кросс-сборка не заменяет запуск на физической Windows.

## 1. Топология и матрица

Узлы:

- **A:** Arch Linux, Mexico.
- **W:** Windows, Mexico.
- **R:** PRNL Ubuntu, Russia.

Каждая строка — отдельный сценарий с чистыми временными profiles и без активного старого соединения между ожидаемыми участниками. Все узлы должны использовать одинаковый source checkpoint и сопоставимую конфигурацию. Не использовать VPS2 как скрытого участника, если он не указан отдельным сценарием.

| ID | Initiator → Responder | Workflow |
|---|---|---|
| A-01 | Arch → PRNL | обычный Connect |
| A-02 | PRNL → Arch | обычный Connect |
| A-03 | Arch → PRNL | Interactive Invite v2 |
| A-04 | PRNL → Arch | Interactive Invite v2 |
| A-05 | Arch → PRNL | Interactive Invite v3 |
| A-06 | PRNL → Arch | Interactive Invite v3 |
| W-01 | Windows → PRNL | обычный Connect |
| W-02 | PRNL → Windows | обычный Connect |
| W-03 | Windows → PRNL | Interactive Invite v2 |
| W-04 | PRNL → Windows | Interactive Invite v2 |
| W-05 | Windows → PRNL | Interactive Invite v3 |
| W-06 | PRNL → Windows | Interactive Invite v3 |

## 2. До каждого сценария

1. Записать commit, app build/version, OS build, transport/security configuration и profile label. Не записывать secret path, приватный ключ или token в общий отчёт.
2. Убедиться, что профили одноразовые/изолированные и не содержат Registry или observations от ранее подключённых peer. Проверить фактический Peer ID участников по локальному status.
3. Закрыть прошлый тест штатным Automation CLI `daemon stop`; убедиться, что IPC endpoint/identity lock освобождены. Не останавливать посторонний процесс.
4. Подтвердить отсутствие текущих connections между проверяемой парой; сохранить sanitized baseline diagnostics обеих сторон.
5. Зафиксировать доступные transports/listeners, Reachability (включая `unknown`), candidate source/freshness/network generation, relay policy/reservation и mapping policy. Не трактовать listener, Identify, STUN observation или mapping как inbound proof.
6. Применять приглашение целиком через production CLI file/stdin интерфейс. Не использовать PTY/clipboard/manual URI chunking как automation path.

## 3. Выполнение и критерии результата

Для обычного Connect или выбранной версии Interactive Invite:

1. Зафиксировать сторону, которая начала действие, время начала и сколько ручных обменов потребовалось.
2. Для v2 отдельно записать момент Accept/Confirm и Candidate Update. При истёкшем candidate не увеличивать TTL и не повторять старую подпись; создать свежее наблюдение в штатном workflow.
3. Для v3 отдельно зафиксировать explicit responder identity confirmation, user consent, session ID/transcript reference (без secret payload), sequenced updates и proof result каждой доступной стороны.
4. После успешного connect сравнить expected Peer ID с authenticated remote Peer ID и зафиксировать фактическую активную connection path, transport и security ID только если runtime API его сообщает.
5. Выполнить Control state synchronization, Ping A→B и B→A, Chat A→B и B→A. Для Chat проверить application ACK, не называя его read receipt.
6. Проверить Recovery после контролируемого разрыва или рестарта только отдельным заранее утверждённым сценарием. Не лишать узлы всех entry paths одновременно без отдельного бюджетированного плана.
7. Завершить процессы через daemon stop и проверить освобождение profile lock/IPC resources.

**PASS** только если указанные для строки действия завершились с authenticated expected Peer ID и фактическим наблюдаемым путём. Invite acceptance, candidate observation или connection к посреднику не считаются соединением initiator↔responder. **FAIL** при подтверждённом отклонении/ошибке workflow; **INCONCLUSIVE** при неполной/неоднозначной диагностике, скрытом старом соединении или несовпадающих builds.

## 4. Что собирать

Для каждой стороны сохранять sanitized JSON:

- Scenario ID, checkpoint, OS/архитектура, роль initiator/responder, Invite version.
- Candidate source: local listener, Identify, peer-assisted, PRNL STUN, External STUN, mapping, saved registry; generation, socket generation, receipt/age/expiry и причина фильтрации.
- Соединение: authenticated remote ID совпадает с ожидаемым; Direct/Relayed; реальный multiaddress только в приватном исследовательском приложении; transport и family; установленное security protocol только при подтверждённом runtime поле.
- Timing: connect latency, Ping RTT в обе стороны, Control sync result, Chat ACK.
- Interactive: session stage, manual handoffs, update sequence, update acceptance, proof initiated/received, cancellation result.
- Recovery: reconnect trigger, попытка/класс ошибки, backoff/next attempt, результат, изменившийся network generation.
- Счётчики External STUN запросов по provider-group и время прекращения fallback; secret/token/raw Invite и Peer ID не класть в широко доступные логи.
- Port Mapping/AutoNAT/Relay состояния отдельно; политика не меняется между направленными сценариями без фиксации.

Не приписывать победивший адрес конкретному candidate, если libp2p diagnostics не подтверждают такой endpoint. При одновременном dial может быть известен только набор кандидатов и установленный endpoint.

## 5. Отдельный Windows checklist

- Запуск без обязательного ручного профиля, существующий profile restore и штатное завершение.
- Owner-only Named Pipe, корректное взаимодействие Automation CLI с уже запущенным Core и освобождение pipe/identity lock.
- TCP и QUIC listener state, IPv4/IPv6 candidates, активный socket generation, отсутствие права администратора.
- Windows Defender/Firewall остаются нетронуты; любые блокировки фиксируются как наблюдение, настройки не меняются.
- Console/TUI: Enter/стрелки/Escape, resize, UTF-8/Unicode fallback, file/stdin полный Invite без обрезания.
- В каждом Invite scenario сохранять JSON обеих сторон; никакой вывод cross-build не считать runtime result.
- Sleep/resume, смену сети и долгий reconnect вынести в отдельные сценарии после базовой матрицы; проверить generation change, адреса, candidate freshness и Recovery.

## 6. Последующие автономные сценарии

После базовой матрицы запланировать отдельно, ограниченным числом попыток:

- длительные idle sessions и periodic snapshots;
- локальный интерфейс/адрес меняется, старые candidates становятся stale;
- кратковременная потеря direct connection при наличии разрешённого relay/fallback;
- перезапуск инициатора и responder по очереди;
- кратковременная недоступность всех известных peer hints и возврат одного ранее известного entry point;
- Windows suspend/resume без изменения системного времени;
- контроль worker/goroutine/heap/FD trends относительно baseline.

Время наблюдения, число retries, пределы ресурсов и критерий остановки должны быть установлены отдельным WAN test plan. Не запускать бесконечные циклы и не объявлять отсутствие утечки только по одному конечному снимку.

## 7. Итоговая таблица

Для всех сценариев заполнить шаблон, не подменяя пропуски предположениями:

| Scenario | Result | Commit/build | Authenticated expected Peer ID | Actual path/transport | Control | Ping both ways | Chat both ways | Invite proof/update | Recovery | Diagnostics attached | Notes |
|---|---|---|---|---|---|---|---|---|---|---|---|
| A-01…W-06 | NOT RUN | — | — | — | — | — | — | — | — | — | План, не результат |

## 8. Воспроизводимые команды для ручного прогона

Команды ниже используют production Automation CLI и профильный IPC. Сначала один раз создайте изолированные исследовательские профили через Startup Wizard; не указывайте существующие пользовательские профили. Примеры обозначают профили `arch-lab`, `windows-lab` и `ubuntu-lab`. Запишите итоговый commit и соберите/получите каждый бинарник именно из него. Не переносите профили или identity между машинами.

### 8.1 Сборка и запуск

Arch Linux и PRNL Ubuntu используют один Linux amd64 бинарник, собранный из выбранного checkpoint. Создайте уникальный приватный каталог исследования, чтобы не перезаписать старый бинарник и не оставить token-файлы в общем temp:

```sh
umask 077
TEST_DIR="$(mktemp -d "$HOME/prnl-wan-test.XXXXXX")"
```

Перед сборкой проверьте свободное место, RAM, swap, tmpfs и используйте постоянные Go caches по `AGENTS.md`. На Arch:

```sh
git rev-parse HEAD
go build -buildvcs=false -o "$TEST_DIR/pornaul-wan-checkpoint" ./cmd/pornaul
"$TEST_DIR/pornaul-wan-checkpoint"
```

На Linux-участнике после проверки его `git rev-parse HEAD` и контрольной суммы соответствующего бинарника запустите обычный Startup Wizard тем же task-owned бинарником, если профиль ещё не создан. На Windows используйте EXE, собранный из того же commit, запустите его без аргументов для Startup Wizard и проверьте отображённую версию/commit отдельно.

После создания/выбора профиля откройте отдельный терминал на каждой машине и запустите Core в переднем плане:

```sh
"$TEST_DIR/pornaul-wan-checkpoint" daemon start --profile arch-lab
```

Для Ubuntu замените имя профиля на `ubuntu-lab`. Для Windows PowerShell:

```powershell
.\pornaul.exe daemon start --profile windows-lab
```

`daemon start` занимает этот терминал до остановки; не запускайте второй Core для того же профиля. В другом терминале подтвердите готовность и запишите baseline:

```sh
"$TEST_DIR/pornaul-wan-checkpoint" status --profile arch-lab --json
"$TEST_DIR/pornaul-wan-checkpoint" connections --profile arch-lab --json
"$TEST_DIR/pornaul-wan-checkpoint" diagnostics --profile arch-lab --json
```

Для PowerShell используйте `& .\pornaul.exe status --profile windows-lab --json` и аналогично для остальных команд. Перед каждым экспериментом убедитесь по `status`/`connections`, что тестируемая пара ещё не соединена; дождитесь инициализации сетевого monitor и активных listeners. Адреса/Peer ID в локальных diagnostics являются чувствительными данными: сохраняйте исходный JSON только в приватной папке исследования, а перед отправкой отчёта редактируйте адреса, Peer ID, домашние пути и другие идентификаторы. Никогда не сохраняйте Invite/Accept/Confirm/Update URI в diagnostics или общий отчёт.

Настройте параметры каждого профиля одинаково через Startup/Settings до старта Core и явно запишите фактические значения. Для изоляции direct-пути выключите Relay и Port Mapping; российские External STUN providers запретите. Внешний STUN либо отключите, либо задайте одинаковую разрешённую политику на обоих узлах и запишите request counter. Не меняйте firewall, роутер, системные маршруты или службы. Для проверок, где нужен relay fallback, используйте отдельную строку матрицы и заранее укажите контролируемый Relay.

### 8.2 Обычный Connect в обоих направлениях

Обычный Connect проверяет сохранённый/импортированный peer hint. Участник должен уже знать Peer ID и пригодный адрес целевого участника по штатному Startup Invite, network configuration или сохранённому Registry. Не интерпретируйте получение такого hint как доказательство reachability. Для Arch → Ubuntu:

```sh
"$TEST_DIR/pornaul-wan-checkpoint" connect <UBUNTU_PEER_ID> --profile arch-lab --timeout 90s --json
"$TEST_DIR/pornaul-wan-checkpoint" wait peer-connected <UBUNTU_PEER_ID> --profile arch-lab --timeout 90s --json
"$TEST_DIR/pornaul-wan-checkpoint" ping <UBUNTU_PEER_ID> --profile arch-lab --json
"$TEST_DIR/pornaul-wan-checkpoint" connections --profile arch-lab --json
```

Затем выполните обратный Connect с Ubuntu к `<ARCH_PEER_ID>` теми же командами и `--profile ubuntu-lab`. Для Windows используйте те же аргументы через `& .\pornaul.exe`. Если peer hint не получен штатным приглашением или сохранённым Registry, отметьте обычный Connect как `NOT RUN`; не подставляйте выдуманный или локально недоступный адрес.

### 8.3 Interactive Invite v2 — два обмена и условное обновление

Выполняйте шаги в обратном направлении, меняя роли инициатора и ответчика и имена файлов. Файл с токеном передавайте только адресату по выбранному пользователем out-of-band каналу. На узле инициатора создайте Invite:

```sh
"$TEST_DIR/pornaul-wan-checkpoint" --profile arch-lab invite create v2 --output "$TEST_DIR/a-to-r-v2-invite.txt" --json
```

На ответчике импортируйте и явно примите Invite:

```sh
"$TEST_DIR/pornaul-wan-checkpoint" --profile ubuntu-lab invite accept --input "$TEST_DIR/a-to-r-v2-invite.txt" --output "$TEST_DIR/a-to-r-v2-accept.txt" --json
```

Верните полный Accept инициатору. Инициатор импортирует его и начинает ограниченные connectivity checks:

```sh
"$TEST_DIR/pornaul-wan-checkpoint" --profile arch-lab invite connect --input "$TEST_DIR/a-to-r-v2-accept.txt" --timeout 90s --output "$TEST_DIR/a-to-r-v2-update.txt" --json
"$TEST_DIR/pornaul-wan-checkpoint" --profile arch-lab session status --json
```

Если был сгенерирован подписанный Candidate Update, передайте созданный файл ответчику и примените его (импорт запускает штатные ограниченные checks):

```sh
"$TEST_DIR/pornaul-wan-checkpoint" --profile ubuntu-lab invite update --input "$TEST_DIR/a-to-r-v2-update.txt" --json
"$TEST_DIR/pornaul-wan-checkpoint" --profile ubuntu-lab session status --json
```

Путь `--output` создаётся эксклюзивно и не перезаписывает файл; при отсутствии токена файл может не появиться. Если штатный ответ сообщает, что update не создавался, не передавайте пустой или старый файл. Не изменяйте исходный URI и не продлевайте его TTL. После сессии проверьте `connections`, `ping` и `diagnostics` обеих сторон. Для направления Ubuntu → Arch замените профили/Peer ID и используйте новые имена файлов.

### 8.4 Interactive Invite v3 — оба направления

Узнайте точный Peer ID адресата из его локального `status --json`; создайте v3 Invite с pinning этого ожидаемого ID. На Arch:

```sh
"$TEST_DIR/pornaul-wan-checkpoint" --profile arch-lab invite create v3 <UBUNTU_PEER_ID> --output "$TEST_DIR/a-to-r-v3-invite.txt" --json
```

На Ubuntu импортируйте Invite и явно примите его; запишите session ID из структурированного ответа:

```sh
"$TEST_DIR/pornaul-wan-checkpoint" --profile ubuntu-lab invite import v3 --input "$TEST_DIR/a-to-r-v3-invite.txt" --json
"$TEST_DIR/pornaul-wan-checkpoint" --profile ubuntu-lab invite accept v3 <SESSION_ID> --timeout 90s --output "$TEST_DIR/a-to-r-v3-accept.txt" --json
```

Передайте Accept инициатору. На Arch:

```sh
"$TEST_DIR/pornaul-wan-checkpoint" --profile arch-lab invite import-accept v3 --input "$TEST_DIR/a-to-r-v3-accept.txt" --timeout 90s --json
"$TEST_DIR/pornaul-wan-checkpoint" --profile arch-lab session status v3 --json
```

При создании неприкреплённого Invite (без ожидаемого Peer ID) после импорта Accept сначала сравните показанный responder ID с адресатом, затем выполните точное явное подтверждение:

```sh
"$TEST_DIR/pornaul-wan-checkpoint" --profile arch-lab invite confirm-responder v3 <SESSION_ID> <EXACT_UBUNTU_PEER_ID> --timeout 90s --json
```

Candidate Update v3 требует явного согласия получателя перед dial. Если статус на одной стороне требует свежего Update, на этой стороне создайте его и сохраните в новый файл; передайте адресату, импортируйте без запуска, затем отдельно одобрите на стороне-получателе:

```sh
"$TEST_DIR/pornaul-wan-checkpoint" --profile arch-lab invite update v3 create <SESSION_ID> --output "$TEST_DIR/a-to-r-v3-update.txt" --json
"$TEST_DIR/pornaul-wan-checkpoint" --profile ubuntu-lab invite update v3 import --input "$TEST_DIR/a-to-r-v3-update.txt" --json
"$TEST_DIR/pornaul-wan-checkpoint" --profile ubuntu-lab invite update v3 approve <SESSION_ID> --timeout 90s --json
```

Стороны и профили в командах следует поменять, если обновление создаёт Ubuntu. Отражайте каждый handoff и sequence в журнале. Для направления Ubuntu → Arch поменяйте узлы/файлы и создайте совершенно новую сессию. Не используйте приглашение повторно как доказательство свежести.

### 8.5 Завершение, diagnostics и критерии

Для каждой пары выполните `status`, `connections`, `diagnostics`, `events`, затем Ping в обоих направлениях. Зафиксируйте фактически сообщённый active endpoint/transport и connection type; если Snapshot не даёт поля — укажите `unknown`, не выводите их из candidate списка. Снимите после-тестовый STUN request counter и connection baseline.

Останавливайте только Core, запущенные для этого сценария:

```sh
"$TEST_DIR/pornaul-wan-checkpoint" daemon stop --profile arch-lab
"$TEST_DIR/pornaul-wan-checkpoint" daemon stop --profile ubuntu-lab
```

В PowerShell используйте `& .\pornaul.exe daemon stop --profile windows-lab`. Убедитесь через `daemon status` и проверку каталогов профиля, что IPC и identity lock освобождены; не удаляйте существующие профили и их данные. При неудаче сохраняйте полный текст локально, но в общем отчёте используйте безопасную категорию причины и редактируйте идентификаторы.

`PASS` требует подтверждённой аутентификации именно ожидаемого Peer ID, установленного connection path, Control synchronization и Ping в обе стороны. Direct/Relay, транспорт, IP family, latency и внешние STUN запросы фиксируются отдельно. Candidate, Invite acceptance, STUN observation, запуск dial или связь с посредником сами по себе не являются PASS для initiator↔responder. Неуспешный эксперимент не превращается в PASS после последующего соединения с третьим участником; указывайте `FAIL` или `INCONCLUSIVE` с причиной.

### 8.6 TUI invite workflow (unified connect)

This section describes the current local UX implementation, not a new WAN result. In an interactive terminal, open the command row with `:` and use `help invite`, `help connect`, or `help session` for current focused help. The TUI command `invite v3` creates a one-way signed invitation using the existing Advanced Invite v2 wire format; it is not the Interactive Invite v3 session protocol.

For a one-way invite, A enters `invite v3`, transfers one complete URI to B, and B enters `connect <URI>`. B reviews the full signer Peer ID and presses `Y`/Enter to authorize dialing or `Esc` to cancel. For an Interactive v3 session, A enters `invite interactive-v3 [EXACT_B_PEER_ID]`; B runs `connect <Invite-URI>`, reviews the full initiator ID, and presses `Y`/Enter to create the signed Accept. B transfers that Accept; A enters `connect <Accept-URI>`. A pinned session begins its bounded checks after validation; otherwise A reviews the exact full responder Peer ID and presses `Y`/Enter. No Session ID is required for this normal flow. This takes two token transfers while candidates remain fresh.

For compatibility flows, `connect <Interactive-v1-Invite-URI>` and `connect <Interactive-v2-Invite-URI>` first display an explicit signed-initiator review. Only `Y` creates the existing signed Accept; `Esc` declines without creating it. V1 then needs Invite → Accept → Confirm (three transfers); v2 needs Invite → Accept (two transfers). `connect <Accept-URI>` and `connect <Confirm-URI>` route to their existing legacy handlers. A Candidate Update can also be passed to `connect <URI>`; it is validated without dialing until the local review is approved.

The command paste handler permits a bounded final LF/CRLF and formatting whitespace only inside supported encoded URI components. It does not change decoded payload bytes or bypass existing version, signature, Peer ID, transcript, freshness, size, or replay validation. One token is accepted per paste; ordinary multiline commands and multiple tokens remain rejected. `invite import <path>` accepts a complete token file. Clipboard, model, and local integration tests do not establish physical clipboard, SSH client, Windows runtime, or WAN behavior. Keep complete tokens out of diagnostics and reports.
