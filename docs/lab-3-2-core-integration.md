# LAB.3.2 — Core Integration & Verified NAT Experiments

## Результат

LAB.3.2 завершён на локальной ветке `feature/lab-3-1-advanced-nat-lab`, основанной на принятом LAB.3.1 checkpoint `da3de67b57dc86025495cb2ac6c3e7462cb62659`. Production connectivity strategy, протоколы, зависимости, Data Plane и политика Relay не менялись. Добавлена compile-tagged лабораторная интеграция и автоматизация; её итоговый локальный checkpoint указан в `HANDOFF.md` и финальном сообщении.

PRNL Core действительно прошёл через изолированные Linux NAT fixtures. Сценарии NAT↔Public в обеих ориентациях, Double NAT и двух-router cascade завершились Direct QUIC. NAT↔NAT без Relay/DCUtR завершился bounded timeout. Отдельная трёх-Core NAT↔NAT fixture завершилась через QUIC Relay; tracer зарегистрировал DCUtR failure, Direct upgrade не произошёл, а Relay path и обе reservations сохранились.

Это отдельные seeded-прогоны, а не статистическая выборка. nftables masquerade/conntrack подтверждает реальную передачу пакетов и наблюдаемый внешний mapping, но не позволяет независимо задавать точные mapping/filtering модели. Поэтому Linux NAT поведение в матрице имеет статус **APPROXIMATED**.

## Архитектура и изоляция

- Подготовлена отдельная сборка `pornaul-lab` с Go build tag `pornaul_lab`; бинарник размещается в игнорируемом `lab/artifacts/`. Используется общий Connectivity Core, без его копии или форка.
- Lab-only параметр задаёт единственный локальный STUN observer из изолированной IX (`8.8.8.0/24:3478`). Он доступен только при явном ручном запросе, с marker лабораторной namespace и parent namespace inode, отличным от текущего.
- Существующая команда `stun external` посылает настоящий RFC 5389 Binding request через уже используемый Core shared QUIC UDP socket. Observer отвечает фактически увиденным source address/port. Core сохраняет штатные `observed-unverified`, socket ID/generation и network generation. Никакой candidate не внедрялся и не объявлялся доказанно достижимым.
- Стандартная provider catalog не изменялась. Lab build блокирует custom/external catalog providers; harness отклоняет external provider overrides, auto STUN, стандартный бинарник с observer и STUN-команду без observer mapping до запуска CLI. Новый unrestricted IPC не добавлялся.
- Стандартная сборка не показывает `-lab-local-stun-provider` в help и отклоняет этот флаг; regression tests проверяют также запрет программной конфигурации lab provider в default build. Lab provider selection отделён compile-time build tag.
- `lab/core_launcher.py` запускает только harness-owned процессы в присвоенных namespaces. Использованы временные профили, identities и IPC endpoints; данные и результаты ограничены по размеру. Трёх-Core режим ограничен тремя PRNL процессами. Внешних STUN/WAN/SSH/gateway/scan probes намеренно не запускалось.
- Coordinator создаётся в изолированном public IX. Участники используют поддерживаемый `-bootstrap-peer`, а Relay включается штатным `-relay-mode enabled`; Invite/Accept выполняется текущим production Automation CLI/IPC Interactive v3. Новая production strategy или IPC-команда не создавалась.

## Экспериментальный build и идентификаторы

- PRNL source commit: `64a758afffe5eced8e4b4f65592973d765289535`.
- Core experiments used `pornaul-lab` SHA-256 `82dd833385d0718db9ecf7274e14a5ab170c8a8388f10cf695f520f7ece3bd15`, built from that source commit.
- Final ignored Linux lab artifact was rebuilt after the cross-platform compile guard change; SHA-256 `09232db57803561db0f384cb42f75e6776537c4859096320d9d408ae907f8530`. Linux experiment behavior code is unchanged; the final Go edit narrows the lab implementation to Linux and adds fail-closed non-Linux tagged stubs.
- Seed: `20261208` для Core topology runs.
- Платформа: Arch Linux x86_64, только полностью изолированные user/network namespaces и virtual IX.
- Каждый NAT experiment выполнялся с двумя свежими профилями; Relay fixture — с тремя. Результаты JSONL в `/var/tmp` были task-owned и не добавлялись в Git.

## Core experiment matrix

| Топология | Mapping / filtering | Результат Core | Transport и проверка |
|---|---|---|---|
| Public↔Public | Без NAT; локальные observers включены только явно | **PASS**, pinned/unpinned | Direct QUIC; proof, Control, двусторонний Ping/Chat и cleanup PASS; 42/62 ms |
| NAT↔Public | nftables/conntrack, **APPROXIMATED** | **PASS**, pinned/unpinned | Direct QUIC; все проверки приложения и cleanup PASS; 44/59 ms |
| Public↔NAT | nftables/conntrack, **APPROXIMATED** | **PASS**, pinned/unpinned | Direct QUIC; все проверки приложения и cleanup PASS; 42/60 ms |
| NAT↔NAT, coordinator/Relay/DCUtR выключены | Две независимые nftables/conntrack NAPT, **APPROXIMATED** | **TIMEOUT** | Оба shared-socket STUN mappings наблюдены; authenticated session и application checks не состоялись в 40-секундном лимите. Причина классифицирована как `unknown`; это не доказательство дефекта алгоритма |
| Double NAT ↔ Public | Два последовательных nftables/conntrack layers, **APPROXIMATED** | **PASS**, pinned/unpinned | Direct QUIC; proof, Control, Ping, Chat и cleanup PASS; 45/62 ms |
| Cascaded NAT ↔ Public | Два последовательно соединённых router namespaces, **APPROXIMATED**; не shared-address CGNAT | **PASS**, pinned/unpinned | Direct QUIC; proof, Control, Ping, Chat и cleanup PASS; 43/64 ms |
| NAT↔NAT, public coordinator + Relay | Kernel mapping/filtering **APPROXIMATED** | **PASS** | Три Core; два authenticated bootstrap connection и две Relay v2 reservations; Interactive v3 по QUIC Relay, session proof, Control, Ping, двусторонний Chat, cleanup PASS; 40.772 s |
| Negative control | Route удалён в namespace `peer-a`; lookup подтверждает `NO_ROUTE` | Топология **NO_ROUTE**, Core **TIMEOUT** | Core не вернул typed `NO_ROUTE`; authenticated session и приложения не запускались; cleanup PASS |

Для каждого успешного Direct прогона harness проверял ожидаемую аутентифицированную удалённую identity, proof, реальный connection path/transport, Control sync, Ping в обе стороны, Chat acknowledgement/hash и остановку обоих Core. В Relay fixture проверялись аналогичные факты по Relay path и lifecycle третьего Core. Raw Peer ID, multiaddress, invite/accept token и credential в структурированные результаты не записывались.

### Coordinator, Relay, peer-assisted и DCUtR

В трёх-Core fixture оба NAT участника подключились к одному временному изолированному coordinator. Coordinator объявил Bootstrap и Relay роли; участники получили libp2p Relay v2 reservations. Обычный подписанный Interactive v3 Invite содержал три candidate: один `identify`, два `relay-reservation`; адреса были отредактированы до подсчёта источников. `peer-assisted` candidate count равнялся нулю — этот запуск не подтверждает peer-assisted introduction.

DCUtR был разрешён. Local tracer/peer evidence зафиксировал outcome `dcutr-failed` с категорией `dcutr_failed`; direct path не возник. Оба участника сохранили активную QUIC Relay связь и Relay reservations после неудачи. Это подтверждает Relay fallback при этой topology. Kernel NAT здесь остаётся approximation; не делается вывод, что все APDF-подобные NAT поведут себя так же.

`Peer-Assisted Candidate Exchange` остаётся **NOT_RUN** как изолированный сценарий. Наличие coordinator и Relay само по себе не доказывает обмен peer-assisted candidate: фактический Invite содержал Identify и Relay источники, но не peer-assisted.

## Packet-level эмуляция и пределы топологий

LAB.3.1 UDP emulator по отдельным datagram vectors подтвердил Endpoint-Independent, Address-Dependent и Address-and-Port-Dependent Mapping; Endpoint-Independent, Address-Dependent и Address-and-Port-Dependent Filtering; port allocation; bounded mapping lifetime; hairpin enabled/disabled; concurrency limits и worker shutdown. Эти проверки не маршрутизируют PRNL Core пакеты и не используются для присвоения NAT модели Core экспериментам.

Точные сочетания `EIM + EIF`, `EIM + APDF`, `APDM + APDF` и их комбинации с несколькими NAT layers поэтому остаются **UNSUPPORTED** для прозрачного Core NAT test. В текущем Linux backend доступны nftables/conntrack stateful NAPT fixtures, а не независимое управление endpoint mapping и filtering tuple rules.

Также **UNSUPPORTED**: shared-address CGNAT и конкуренция абонентов, асимметричные направления, UDP unavailable с TCP fallback, kernel hairpin и точное поведение короткого mapping lifetime. `tc netem`, IPv6-off и port-mapping-disabled проверялись как отдельные setup/policy assertions; для них Core connectivity claims не сделаны.

## Защита от запрещённых операций

Regression tests проверяют, что:

- production provider catalog не меняется lab observer;
- external/custom STUN адреса отклоняются;
- `stun external` разрешён лабораторной сборке только при наличии observer в проверенной namespace map;
- default build не принимает lab flag или программный lab provider;
- map ограничен числом записей, размером, правами файла и адресами IX/private listener;
- observer-отчёт проверяет реальный mapped endpoint и поколение shared socket, но фиксирует его как неподтверждённое наблюдение;
- candidate metadata summary выдаёт только count/source/transport/family, не адреса и Peer ID, и не влияет на решение Core.

## Проверки

- `python3 -B -m unittest lab.test_lab scripts.test_research_harness` — **PASS**, 46 tests, 1 expected skip.
- `git diff --check` — **PASS**.
- Earlier in the task, `GOMAXPROCS=1 GOMEMLIMIT=1400MiB go test -p 1 ./internal/config ./internal/node ./cmd/pornaul` — **PASS**; after the final tag refinement, `go test -p 1 -run 'TestStandardBuild' ./internal/config ./internal/node ./cmd/pornaul` — **PASS** and `go test -p 1 -tags=pornaul_lab -run 'TestLaboratory|TestStandardBuild' ./internal/config ./internal/node ./cmd/pornaul` — **PASS**. Both used `GOMAXPROCS=1 GOMEMLIMIT=1400MiB GOPROXY=off`.
- `GOMAXPROCS=1 GOMEMLIMIT=1400MiB GOPROXY=off go vet -p 1 ./internal/config ./internal/node ./cmd/pornaul` — **PASS**; the same command with `-tags=pornaul_lab` — **PASS**.
- Cross-builds: Linux amd64 standard — **PASS**; Windows amd64 CGO-disabled standard — **PASS**; Windows amd64 CGO-disabled `pornaul_lab` — **PASS**. Non-Linux lab-tag runtime fails closed with “Linux isolated namespace backend required”; its binary is compile evidence only, not runtime evidence.
- Первоначальный Windows cross-build с `pornaul_lab` обнаружил отсутствующую non-Linux реализацию build hook. Добавлены только build-tagged fail-closed stubs; повторные Windows standard и lab builds прошли.
- Стандартный бинарник не содержал lab help marker и отклонял lab flag; lab binary принимал observer только внутри isolated namespace harness.
- `python3 -B -m lab.cli preflight`, `calibrate`, topology checks и Core experiment matrix — выполнены локально; все использованные namespaces, временные профили и Core процессы очищены. Emulator calibration: 9 packet-vector tests **PASS**.
- Физический Windows runtime: **NOT RUN**. Внешние сети и внешние STUN providers намеренно не зондировались.

## Graphify

- Graphify использован для cross-component навигации; перед чтением implementation graph был записан как stale после локальных source edits, поэтому выводы проверялись по исходникам и тестам.
- После завершения изменений `python3 -B scripts/graphify_project.py --check`, `build` и `--freshness` — **PASS**; freshness **CURRENT** по 297 допустимым входам.
- Собран граф: 4,389 nodes, 11,803 edges, 203 communities, 6,041,627-byte JSON. `graphify-out/graph.html` — 4,953,072 bytes; локальный HTML parser — **PASS**.
- Итог отчёта: `Graphify used: YES`; `Graphify update: PASS`; `Graph freshness: CURRENT`.

## Обязательное раскрытие инцидента

При составлении одной regression shell-команды стандартный `pornaul` был кратковременно запущен вне изолированной namespace с параметрами manual external STUN. Команда `stun external` не выполнялась; процесс был немедленно остановлен. Тем не менее общий Core мог выполнять иную автоматическую сетевую активность, поэтому её отсутствие нельзя уверенно подтвердить. Во время запуска появились repository-local `data/identity.key`, lock-файл и network registry. Ключ не читался и не печатался; файлы намеренно сохранены, не удалялись и не будут изменяться. Этот запуск не относится к лабораторным экспериментам и не учитывается как сетевой результат.

Предыдущие шесть запрещённых ручных `stun external` вызовов подробно остаются в [историческом LAB.3.1 отчёте](lab-3-1-advanced-nat-lab.md). В LAB.3.2 lab harness external provider guard проверен regression tests.

## Границы checkpoint

Никакие Data Plane checkpoints не изменялись. NAT.2 и LAB.4 не начинались. Не выполнялись merge, push, release или изменения системных сетевых настроек. Выводы относятся только к локальным seeded fixtures и не оценивают WAN или физические NAT устройства. Connectivity Core не объявляется production-ready или production-release.
