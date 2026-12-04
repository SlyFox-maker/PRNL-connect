# План ручной WAN-валидации Connectivity Core

План подготовлен, эксперименты не проводились. Он не разрешает SSH, удалённые изменения или сетевые настройки. Выполнять отдельным согласованным заданием после выбора одинакового checkpoint и получения согласия владельцев тестовых машин.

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
