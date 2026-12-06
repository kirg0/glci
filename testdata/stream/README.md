# Эталоны потока `--output json`

Здесь лежат эталоны **потока событий `glci.v1`** целиком (SPEC §16.1): «совместимость проверяется
golden-тестом на поток целиком». Это не эталоны GitLab — поток принадлежит самому `glci`, и
подписи версии инстанса у эталона нет. Состав пайплайна в этих кейсах закреплён таблицами фаз
(`testdata/list`, `testdata/needs`, `testdata/jobrules`); здесь закреплена проволочная форма:
оболочка `schema,event,ts,data`, порядок событий, какие события команда вправе печатать и в какой
поток вывода.

## Раскладка

```
testdata/stream/
  cases.yaml        строки кейсов cli/: вход, команда, код, куда идёт поток, все события error
  cli/<case>.ndjson поток команды через дерево cobra (internal/cli/stream_test.go)
  app/<case>.ndjson поток проверок на уровне app (internal/app/stream_test.go)
```

Перед сравнением тест нормализует то, что зависит от машины: `ts` → `2026-07-27T10:00:00Z`
(остаётся строкой RFC 3339, исходное значение обязано разобраться), `duration_ms` → `0`,
`version` в `run_started` → `VERSION`. `config_hash` не нормализуется: байты входа зафиксированы.

## Как перегенерировать

```
go test ./internal/cli -run TestJSONStreamMatchesTheGolden -update
go test ./internal/cli -run TestCheckBriefStreamMatchesTheGolden -update
go test ./internal/app -run TestCheckStreamMatchesTheGolden -update
go test -tags docker ./internal/cli -run TestRunStreamMatchesTheGolden -update
```

Перегенерация — не способ починить красный тест. Схема после публикации 0.1 растёт только
добавлением полей (SPEC §16.1): дифф, который убирает поле или меняет порядок событий, — изменение
контракта, а не эталона.

Каталог не нормализуется git'ом (`.gitattributes`, `testdata/** -text`). CRLF и BOM живут во входах
`cases.yaml` экранами строки в двойных кавычках (`\r\n`, `\uFEFF`), а тест до прогона сверяет байты
входа с полями `bom`/`crlf` строки.

## Кейсы

| Кейс | Что держит |
|---|---|
| `cli/lint_ok` | успешный `lint`: `run_started`, `pipeline_finished` с `success`/0, между ними ничего; `pipeline_resolved` у `lint` нет (Ф1–Ф8, SPEC §4.6) |
| `cli/lint_blocking` | блокирующая диагностика Ф8 — событие `error` с `code` и `pos` на ключе джобы, вердикт `failed`/2 в `pipeline_finished` |
| `cli/lint_crlf` | хвост 156: CRLF-файл резолвится, `cfg.crlf` — событие `error`, вердикт не меняет |
| `cli/lint_bom` | хвост 156: файл с BOM резолвится, `cfg.bom` — событие `error`, вердикт не меняет |
| `cli/lint_bom_crlf` | хвост 156: обе заметки одного файла в одном потоке, в закреплённом порядке |
| `cli/list_ok` | `pipeline_resolved` со всеми вариантами полезной нагрузки: `rule_decision` трёх видов, исключённый экземпляр с `included: false`, мост, `needs` пустой и непустой, `allow_failure_exit_codes` у одной джобы и отсутствующий у прочих |
| `cli/list_not_created` | `workflow:rules` не создали пайплайн: `created: false`, `stages` и `jobs` — `[]`, код 0 |
| `cli/list_blocking` | блокирующая диагностика убирает `pipeline_resolved`, на его месте `error` и код 2; контрольный прогон — `cli/list_ok` |
| `cli/dump_merged` | поток `dump` целиком в stderr, в stdout — только YAML-документ (SPEC §4.2.1, ADR-0124) |
| `cli/dump_merged_blocking` | блокирующая диагностика Ф4 останавливает резолв: поток в stderr с `failed`/2, документа в stdout нет |
| `cli/dump_merged_unparsed` | конфиг не разобрался: stdout пуст, поток в stderr всё равно открыт `run_started` и закрыт `pipeline_finished` |
| `cli/tree_ok` | `tree`: `pipeline_resolved` до проверок, затем `checks_planned`, по `check_result` на каждую проверку группы B и на `job.excluded`, `job.needs.excluded`, `pipe.empty`, `checks_finished`; провал `job.excluded` на `info` оставляет `success`/0 |
| `cli/tree_needs_excluded` | `needs` на исключённую джобу — ошибка резолва: `pipeline_resolved` нет, проверки идут, код 2 старше 4 блокирующего провала `job.needs.excluded` (SPEC §4.3) |
| `cli/tree_unparsed` | конфиг не разобрался: проверки группы B идут, `cfg.yaml` провален, зависимые пропущены, `failed`/2 |
| `cli/tree_not_created` | `workflow:rules` не создали пайплайн: `created: false`, `pipe.empty` провален на `block`, `failed`/4 |
| `cli/tree_all_excluded` | `workflow` пропускает пайплайн, правила исключают все джобы: `pipeline_resolved` с `created: true` и исключённой джобой, `pipe.empty` провален на `block`, `failed`/4; контраст — `cli/tree_not_created` |
| `cli/run_two_stages` | проекция потока `run --output json` в stdout через контейнер (тег `docker`, `--concurrency 1`): без `checks_planned`, `check_result`, `checks_finished` — их текст зависит от машины (диск, порт прокси, путь рантайма, HEAD); две стадии, по тройке `job_started`/`job_log`/`job_finished` на джобу; masked-секрет печатается в stdout и в stderr контейнера и приходит в `job_log` как `[MASKED]` с `stream` `output` (один маскирующий writer на оба потока); строки `cases.yaml` нет — кейс гоняет `internal/cli/stream_run_docker_test.go`, форму закреплённого файла держит `TestRunStreamGoldenHoldsTheJobEventContract` без докера (ADR-0323 D8) |
| `cli/check_brief` | `check --output json-brief` в stdout: без `pipeline_resolved`, `checks_planned` и `check_result` со статусами `pass` и `skip`; остаются `run_started`, два провала (`var.undefined`, `job.excluded`), `checks_finished` с `unverified[]` (`not_implemented`, `user_skipped`, `offline`) и `pipeline_finished`; строки `cases.yaml` нет — кейс гоняет `internal/cli/jsonbrief_golden_nodocker_test.go` (без тега `docker`: с ним порядок `unverified[]` другой, реализованные проверки среды идут иначе), флаги `--offline` и `--skip-checks env.ci` убирают из счётчиков то, что зависит от машины |
| `app/checks_group_b` | поток проверок группы B за резолвом: `checks_planned` до первой `check_result`, по строке на каждую проверку плана, `skip`/`not_implemented` у ненаписанных, `skip`/`user_skipped` у отключённой, `fixes` — `[]`, `checks_finished` последним; `pipeline_finished` печатает `internal/cli`, в этом потоке его нет |
