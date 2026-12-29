# Эталоны резолвера: сверяется снимок после Ф5, до Ф6

Сверяется снимок после Ф5, до Ф6 — дерево после `include` + `extends` + `!reference`, а следом
за ними, на самом шве, **инъекция edge-стадий**. Шагов, стало быть, четыре, а не три: четвёртый —
последний шаг серверного `Ci::Config#build_config`, который ни один путь `ci/lint` не отключает,
поэтому его результат стоит в `merged_yaml` и обязан стоять в снимке; фазой этот шаг не
становится и номера не получает (SPEC §9.5, §9.6,
[ADR-0125](../../docs/adr/0125-inektsiya-edge-stadiy-vosproizvoditsya-rezolverom.md)).
Снимок печатает `glci dump --form merged`, и только он сопоставляется с `merged_yaml` из
ответа `POST /projects/:id/ci/lint`.

Форма Ф8 (`dump --form typed`) с `merged_yaml` не сверяется **никогда**: в ней `default:` роздан
по джобам, глобальный `variables:` разлит, `stage:` проставлен, полиморфные формы приведены — а в
`merged_yaml` ничего этого нет по построению, и сравнение с ним превратило бы `report/canon.go` в
обратную развёртку Ф6/Ф7 (SPEC §9, §18.1.3, [ADR-0016](../../docs/adr/0016-tochka-pariteta.md)).
У формы Ф8 свои потребители: люди, `--output json`, `--explain`, эталон состава.

Отсюда простое правило чтения этого каталога: всё, что здесь лежит, описывает **Ф1–Ф5 плюс шаг
на шве**. Ф6–Ф8 внешнего эталона не имеют и покрываются собственными табличными тестами; состав
джоб под
профилем (Ф9–Ф12) живёт в `testdata/jobs/` и снимается оракулом уровня 2 (SPEC §18.1.2,
[ADR-0017](../../docs/adr/0017-orakul-urovnya-2.md)).

## Раскладка кейса

```
testdata/resolve/<case>/
  input/                 вход кейса: .gitlab-ci.yml и всё, что он подключает
  expected.yml           merged_yaml из ответа lint (режим simulated)
  oracle.json            оба сырых ответа lint + версия инстанса, на которой они сняты
  oracle-errors.json     errors[]/warnings[] обоих режимов, разделённые по режиму
```

| Файл | Что внутри | Кто пишет |
|---|---|---|
| `input/` | конфиг кейса целиком: точка входа `.gitlab-ci.yml` и всё, что она подключает | человек |
| `expected.yml` | `merged_yaml` как есть, без правок | **оракул** |
| `oracle.json` | ответы **обоих** режимов (`static` и `simulated`, см. ниже) и подпись: версия инстанса, дата снятия, `ref` | **оракул** |
| `oracle-errors.json` | `errors[]` и `warnings[]` тех же ответов, **разделённые по режиму**: тест обязан знать, ругается GitLab на конфиг или на пару «конфиг + профиль» | **оракул** |

**Три нижних файла руками не пишутся и не правятся** (SPEC §18.1). Эталон, написанный руками,
доказывает, что код делает задуманное автором, а не то, что делает GitLab
([ADR-0046](../../docs/adr/0046-orakul-do-pervoy-fazy.md)); придуманный эталон хуже
отсутствующего, потому что замораживает ошибку. Кейс, для которого эталон ещё не снят, заводится
с одним `input/`, помечается `TODO: oracle` в таблице ниже, и тест на нём даёт явный `t.Skip`, а
не сравнение с сочинённым файлом.

Расходится эталон с ожиданием — вопрос к кейсу или к целевой версии, а не к файлу: правится
`input/`, оракул перегоняется, `expected.yml` приезжает новым.

## Откуда берутся эталоны

Источник один — **закреплённый self-hosted `gitlab/gitlab-ce:<точный тег>` в Docker**, не
gitlab.com ([ADR-0061](../../docs/adr/0061-instans-orakula.md)): SaaS обновляется ежемесячно, и
после каждого апгрейда все эталоны уходят в `t.Skip`, роняя метрику паритета без единой правки
кода. Порядок подъёма инстанса, выпуска токена и заполнения `tools/oracle/.env`
([ADR-0074](../../docs/adr/0074-koordinaty-orakula-ne-v-local-yml.md)) —
[docs/oracle-setup.md](../../docs/oracle-setup.md).

Кейсы физически лежат в служебном проекте: `include:local` резолвится lint'ом относительно
репозитория на указанном `ref`, а не относительно переданного `content`. Раскладка там — **один
каталог на кейс в одной служебной ветке `oracle`**, `/cases/<name>/…`
([ADR-0018](../../docs/adr/0018-raskladka-keysov-orakula.md)): добавление кейса — один коммит, а
не push тридцать пятой ветки. Имя `<case>` здесь и имя каталога в ветке `oracle` совпадают.

**Отсюда форма пути в `include: local:` внутри кейса — `cases/<case>/<файл>.yml`, а не
`<файл>.yml`.** Локальные пути lint резолвит от **корня репозитория** оракула (SPEC §9.3.1), а не
от каталога кейса; путь, написанный относительно каталога, молча не найдётся, и эталон приедет
не про то. Точка входа каждого кейса называется `.gitlab-ci.yml`, подключаемые файлы лежат рядом
в том же `input/`.

**`ref` действует у lint только вместе с `dry_run: true`** — снято с инстанса
([ADR-0075](../../docs/adr/0075-ref-u-ci-lint-deystvuet-tolko-pri-dry-run.md)): при
`dry_run: false` он отбрасывается, и `include:local` резолвится от дефолтной ветки, которой кейсы
не содержат. Поэтому оракул шлёт на кейс **два запроса**:

- **static** — `{"content": …}`, без `ref` и `dry_run`: его `errors[]`/`warnings[]` — диагностика
  уровня конфига (`Scope=Resolve`, §5.9);
- **simulated** — `{"content": …, "ref": "oracle", "dry_run": true}`: отсюда `merged_yaml` для
  `expected.yml` и профильные вердикты (`Scope=Profile`), которых статический режим не даёт вовсе.

`merged_yaml` у обоих режимов совпадает байт в байт; утилита сверяет это при каждом прогоне и
падает на расхождении, поэтому точка паритета остаётся там же, где была (SPEC §18.1.1).

Каждый эталон подписан версией инстанса. Тест сравнивает подпись с версией закреплённого инстанса
оракула — `gitlabver.OracleInstance()`, — и при расхождении **пропускает кейс явным `t.Skip`** с
обеими версиями в тексте, а не сверяет молча
([ADR-0021](../../docs/adr/0021-tselevaya-versiya-gitlab.md),
[ADR-0082](../../docs/adr/0082-geyt-primenimosti-po-versii-instansa.md)). С **целевой** версией
(`gitlabver.LatestKnown()`) подпись не сверяется: эталон снимается только на закреплённом
инстансе, поэтому такая сверка помечала бы неприменимым каждый эталон. Число пропущенных входит в
метрику паритета `N/M кейсов, K расхождений`, которая печатается числом.

## Байты

`.gitattributes` держит `testdata/** -text`: git не нормализует здесь ничего ни при `add`, ни при
`checkout`. Это условие работы, а не гигиена — разработка идёт на Windows, а проект тестирует
CRLF и BOM (`cfg.crlf`, `cfg.bom`, SPEC §9.1), и нормализация заставила бы эти кейсы врать в обе
стороны.

Отсюда правила для файлов этого каталога:

- `expected.yml`, `oracle.json`, `oracle-errors.json` кладутся **байт в байт** так, как их отдал
  инстанс: без переоткрытия в редакторе, без дописанного перевода строки в конце, без
  перекодировки;
- кейсы, предмет которых — сами байты (CRLF, BOM, смешанные окончания строк), собираются
  осознанно, а не «как получилось в редакторе»; BOM — это три байта `EF BB BF` в начале файла;
- перед коммитом кейса с CRLF или BOM полезно убедиться, что в индекс попало ровно то же:
  `git check-attr text -- testdata/resolve/<case>/input/.gitlab-ci.yml` отвечает `text: unset`,
  а `git show :<путь> | cmp - <путь>` молчит.

## Каноникализация

Сравнение — семантическое, а не текстовое: даже на границе Ф5 побайтовое дало бы шум от порядка
ключей, стиля скаляров и развёрнутых якорей. Обе стороны прогоняются через **один и тот же**
`internal/report/canon.go` (SPEC §18.1.3):

1. разбор в дерево, отбрасывание комментариев и якорей;
2. сортировка ключей мап; **порядок последовательностей сохраняется** — он значим;
3. приведение скаляров к строкам (`true` и `"true"` у GitLab неразличимы в переменных);
4. отбрасывание ключей по короткому явному списку исключений (`include` после слияния, `spec`
   после Ф3b) — с комментарием, не молча.

Нормализации полиморфных форм здесь **нет**: на границе Ф5 обе стороны хранят их одинаково
сырыми (`image: golang` остаётся строкой), а приведение живёт в `resolve/typed.go`. Расхождение
печатается как построчный diff каноничных форм с указанием пути (`jobs.build.script[1]`).

Рост списка исключений из пункта 4 — сигнал, что точка сравнения уехала, а не способ погасить
красный паритет. Расхождение чинится резолвером или кейсом; `canon.go` не расширяется ради
зелёного (CONTRIBUTING).

## Паритетные кейсы

Состояние каждого кейса стоит в колонке «Состояние» таблицы ниже, а не в этом абзаце: фраза,
пересчитывающая снятые эталоны, протухает в день, когда заводится кейс, и покраснеть не может.
Правило прежнее: кейс без `expected.yml` помечается `TODO: oracle`, и тест на нём даёт
`t.Skip` (SPEC §18.1, ADR-0046). Колонку сверяет с диском `TestEveryResolveCaseIsListed` — во всех
трёх таблицах этого файла и в обе стороны: у кейса с `oracle.json` ячейка обязана называть версию
его подписи и не нести `TODO`, у кейса без каталога — нести `TODO` (это плановый кейс, а не
протухшая строка). Отобраны те, что
**отвечают на вопросы** к архитектуре резолвера, а не демонстрируют её; каждое пересечение ключей
в кейсе построено так, чтобы по `merged_yaml` был виден единственный победитель.

| Кейс | Что выясняет | Состояние |
|---|---|---|
| `include.layout` | действует ли `ref: oracle` у lint: `include:local` на файл, которого в дефолтной ветке нет | эталон снят (GitLab 18.11.9); `ref` работает только с `dry_run: true` ([ADR-0075](../../docs/adr/0075-ref-u-ci-lint-deystvuet-tolko-pri-dry-run.md)) |
| `include.merge` | кто побеждает у двух include и корневого файла: порядок include, замена последовательностей (`stages`), deep merge джобы по ключу (SPEC §9.3.1, §9.3.2) | эталон снят (GitLab 18.11.9) |
| `stages.include_vs_root` | что делает корневой `stages:` с объявленным во включённом файле — вытесняет целиком или как-то смешивается, и отделима ли замена последовательности от замены документа (SPEC §9.3.2, [ADR-0030](../../docs/adr/0030-semantika-sliyaniya-include.md)) | эталон снят (GitLab 18.11.9); **вытесняет целиком** — `stages` в `merged_yaml` это `[.pre, build, deploy, .post]`, стадии `only-in-include` в нём нет. При этом джоба `lib-job`, которую корень не упоминает, доезжает нетронутой, а у `shared-job` корень переопределяет только `image`: `stage` и `script` приходят из включённого файла |
| `include.dupe-limit` | дедуплицируется ли счётчик `ci_max_includes`: один файл, включённый 151 раз одной и той же записью (SPEC §9.3.1 обещает множество по тройке «параметры + проект + sha», исходник `context.rb` @ `v18.11.0-ee` показывает `Array` без проверки на дубликат) | эталон снят (GitLab 18.11.9); **не дедуплицируется** — `Maximum of 150 nested includes are allowed!` в обоих режимах. SPEC §9.3.1 и §23 п.6 на этом месте неверны |
| `include.dupe-limit-ok` | где именно проходит граница `ci_max_includes` и считается ли корневой документ: тот же файл, включённый ровно 150 раз | эталон снят (GitLab 18.11.9); **проходит** — значит счётчик равен числу записей `include`, сравнение включающее (`count <= max`), корневой документ в него не входит. Пара с `include.dupe-limit` фиксирует правило с обеих сторон границы |
| `extends.reference` | взаимодействие `extends` и `!reference` (Ф4/Ф5): наследование от скрытой базы, `!reference` внутри последовательности остаётся вложенным, `!reference` целым значением | эталон снят (GitLab 18.11.9) |
| `extends.nesting-open` | асимметрия границы `extends` (SPEC §23 п.17, [ADR-0119](../../docs/adr/0119-glubina-extends-schitaetsya-po-tsepochke.md)): цепочка из 12 узлов (`n0` extends `n1`, …, `n10` extends `n11`), у `n11` ключа `extends:` нет | эталон снят (GitLab 18.11.9); **valid: true** — двенадцатый узел без собственного `extends:` проходит, гейт `extensible?` до проверки глубины не доходит |
| `extends.nesting-empty` | тот же граф из 12 узлов, но у `n11` стоит `extends: []` | эталон снят (GitLab 18.11.9); **valid: false**, `` errors: ["n11: nesting too deep in `extends`"] `` в обоих режимах, `merged_yaml: null` — пустой `extends:` делает узел `extensible?` наравне с непустым, и гейт срабатывает на самом `n11`. Пара с `extends.nesting-open` — тот же граф, отличающийся одним ключом, — и есть замер самой асимметрии; каждая из двух границ прощупана с обеих сторон отдельной парой (`nesting-open` / `nesting-open-13` и `nesting-empty-11` / `nesting-empty`) |
| `extends.nesting-open-13` | отвергающая сторона потолка «12 узлов при открытом хвосте»: тот же граф `extends.nesting-open`, но на 13 узлов — `n0` extends `n1`, …, `n11` extends `n12`, у `n12` ключа `extends:` нет | эталон снят (GitLab 18.11.9); **valid: false**, `` errors: ["n11: nesting too deep in `extends`"] `` в обоих режимах, `merged_yaml: null` — назван `n11`, а не `n12`: `n11` сам объявляет `extends:` и стоит на позиции 11 (`ancestors.count == 11 > MAX_NESTING_LEVELS == 10`), `n12` не `extensible?` и до проверки глубины не доходит. Пара с `extends.nesting-open` фиксирует потолок «12 узлов» с обеих сторон границы |
| `extends.nesting-empty-11` | принимающая сторона потолка «11 узлов при `extends: []`»: тот же граф `extends.nesting-empty`, но на 11 узлов — `n0` extends `n1`, …, `n9` extends `n10`, у `n10` стоит `extends: []` | эталон снят (GitLab 18.11.9); **valid: true** — `n10` `extensible?`, но стоит на позиции 10, а сравнение строгое: `ancestors.count == 10 > MAX_NESTING_LEVELS == 10` ложно. Пара с `extends.nesting-empty` фиксирует потолок «11 при `extends: []`» с обеих сторон границы |
| `hidden.jobs` | остаются ли скрытые джобы (`.job`) в `merged_yaml` (SPEC §23 п.5) — обе, и та, на которую ссылаются, и ничья | эталон снят (GitLab 18.11.9); обе выживают |
| `extends.deep-merge` | deep merge мап (`variables`, `cache`) через три уровня `job` → `.mid` → `.base`: ключи с разных уровней складываются, на общем ключе побеждает ближний (SPEC §9.4) | эталон снят (GitLab 18.11.9) |
| `extends.array-replace` | последовательности (`script`, `rules`, `tags`) потомка вытесняют родительские целиком, а не склеиваются (SPEC §9.4) | эталон снят (GitLab 18.11.9) |
| `extends.multi-order` | `extends: [.a, .b]` против `[.b, .a]`: кто побеждает на общих `image`, `variables`, `script`, и что собственный ключ джобы сильнее обоих (SPEC §9.4) | эталон снят (GitLab 18.11.9) |
| `extends.chain` | цепочка `job` → `.a` → `.b` → `.c`: ближний уровень побеждает, ключи нижних уровней доезжают (SPEC §9.4) | эталон снят (GitLab 18.11.9) |
| `extends.include-parent` | родитель, объявленный во включённом файле (`include: local`) | эталон снят (GitLab 18.11.9) |
| `extends.visible-parent` | `extends` от обычной (видимой) джобы: родитель остаётся в `merged_yaml` нетронутым (SPEC §9.4) | эталон снят (GitLab 18.11.9) |
| `extends.null-child` | `key: null` у потомка поверх ключа родителя, на верхнем уровне и внутри `variables` | эталон снят (GitLab 18.11.9) |
| `extends.no-defaults` | `extends` не тянет `default:` в `merged_yaml`: он остаётся только на верхнем уровне (SPEC §9.4, §9.6) | эталон снят (GitLab 18.11.9) |
| `extends.cycle` | цикл `a` → `b` → `c` → `a` (SPEC §9.4) | эталон снят (GitLab 18.11.9); **valid: false**, `` errors: ["a: circular dependency detected in `extends`"] `` в обоих режимах, `merged_yaml: null` |
| `extends.unknown-parent` | `extends` на несуществующую джобу рядом с существующей (SPEC §9.4) | эталон снят (GitLab 18.11.9); **valid: false**, `` errors: ["job: unknown keys in `extends` (.missing)"] `` в обоих режимах, `merged_yaml: null` |
| `reference.script-nested` | `!reference` на `script`, внутри которого сам `!reference`, и в `before_script`: вложенные последовательности не сплющиваются на Ф5 (SPEC §9.5, [ADR-0121](../../docs/adr/0121-referens-vkladyvaet-a-ne-uploshchaet.md)) | эталон снят (GitLab 18.11.9) |
| `reference.map-variables` | `!reference` целым значением на мапу (`variables`) и на последовательность (`tags`) (SPEC §9.5) | эталон снят (GitLab 18.11.9) |
| `reference.include-target` | цель `!reference` во включённом файле: скрытая джоба и ключи `variables` (SPEC §9.5) | эталон снят (GitLab 18.11.9) |
| `reference.chain` | цель `!reference` сама содержит `!reference`, три звена (SPEC §9.5) | эталон снят (GitLab 18.11.9) |
| `reference.extends-target` | `!reference` на ключ, который у цели появился только через `extends` (SPEC §9.5, порядок Ф4 → Ф5) | эталон снят (GitLab 18.11.9) |
| `reference.rules` | `!reference` внутри `rules:` элементом последовательности (SPEC §9.5) | эталон снят (GitLab 18.11.9); `merged_yaml` есть в обоих режимах, simulated добавляет ошибку пайплайна `The resulting pipeline would have been empty` (правила не пропускают ни одной джобы), конфиг валиден |
| `reference.missing` | `!reference` на ключ, которого у цели нет: `could not be found` (SPEC §9.5) | эталон снят (GitLab 18.11.9); **valid: false**, `` errors: ["!reference [\".snippets\", \"before_script\"] could not be found"] `` в обоих режимах, `merged_yaml: null` |
| `reference.depth-12` | цепочка из двенадцати вложенных `!reference`: у фазы нет предела вложенности (SPEC §9.5, [ADR-0122](../../docs/adr/0122-u-referensa-net-predela-vlozhennosti.md)) | эталон снят (GitLab 18.11.9); `merged_yaml` есть в обоих режимах, фаза вложенность не ограничивает; ошибка уровня валидации `jobs:job:script config should be a string or a nested array of strings up to 10 levels deep` в обоих режимах — предел живёт в схеме `script`, а не в `!reference` |
| `include.rules-predefined` | какие predefined-переменные видит `include:rules:if` у `ci/lint`: `CI_SERVER`, `CI_PIPELINE_SOURCE`, `GITLAB_CI`, `CI_DEFAULT_BRANCH` и литерал (SPEC §9.3.2, [ADR-0346](../../docs/adr/0346-include-rules-vychislyaetsya-v-f3-do-glob-i-razvorota-peremennyh-puti.md) D1) | эталон снят (GitLab 18.11.9); `CI_SERVER` и `CI_PIPELINE_SOURCE == "api"` ложны, остальные истинны; исключённый include остаётся записью в `include:` merged_yaml |
| `include.rules-predefined-git` | те же условия по переменным, которые glci берёт из git: `CI_PROJECT_NAME`, `CI_COMMIT_REF_NAME`, `CI_COMMIT_BRANCH`, `CI_COMMIT_SHA`, `CI_PROJECT_PATH`, `CI_SERVER_HOST` | эталон снят (GitLab 18.11.9); все семь истинны (`ref: oracle` из dry_run); harness сверки не git-репозиторий, поэтому glci их не знает — расхождение harness, а не резолвера |
| `include.rules-if-true` | `if` истинно (`$GITLAB_CI == "true"`): файл включён, его джоба в `merged_yaml`, `include:` из корня уходит (D1, D7) | эталон снят (GitLab 18.11.9) |
| `include.rules-if-false-missing` | `if` ложно и файл **не существует**: ошибки о файле нет, include не читается (D1) | эталон снят (GitLab 18.11.9); valid, `include:` с `rules` остаётся в `merged_yaml` как есть |
| `include.rules-first-wins` | несколько правил: побеждает первое совпавшее (`when: never` раньше `always`), правило без условий совпадает (D2) | эталон снят (GitLab 18.11.9) |
| `include.rules-when` | `when: never` и `always` при совпавшем `if`, отсутствие `when`, правило без условий с `when: never` (D2) | эталон снят (GitLab 18.11.9); `never` исключает, `always` и отсутствие `when` включают |
| `include.rules-when-on-success` | `when: on_success` в правиле include (D2, D6) | эталон снят (GitLab 18.11.9); **valid: false**, `` errors: ["include:rule when unknown value: on_success"] `` в обоих режимах, `merged_yaml: null` |
| `include.rules-none-match` | ни одно правило не совпало (D2) | эталон снят (GitLab 18.11.9); include исключён |
| `include.rules-exists` | `exists` — файл есть / файла нет, пути от корня репозитория оракула (D4) | эталон снят (GitLab 18.11.9); есть — включён, нет — исключён. В static файлов не читается вовсе (нет `ref`) |
| `include.rules-changes` | `changes` в dry_run без diff (D3) | эталон снят (GitLab 18.11.9); обе записи включены, и с совпадающим путём, и с несуществующим — без diff `changes` истинно |
| `include.rules-global-var` | видит ли `include:rules:if` глобальный `variables:` того же файла (хвост 511) | эталон снят (GitLab 18.11.9); **не видит** — `$FLAG == "on"` ложно, `$FLAG != "on"` истинно; `variables:` при этом доезжает до `merged_yaml` |
| `include.rules-nested` | `include:rules` во вложенном include: predefined-переменная, глобальная переменная корня, глобальная переменная включающего файла (хвост 511) | эталон снят (GitLab 18.11.9); во вложенном видна только predefined, переменные корня и включающего файла не видны |
| `include.rules-excluded-inputs` | исключённый include с `inputs`, которых его `spec` не принимает, и файл без `spec` вовсе (D1) | эталон снят (GitLab 18.11.9); `inputs` исключённого не проверяются, конфиг валиден |
| `include.rules-all-filtered` | все include отфильтрованы, у корня есть джоба (D7, хвосты 510, 515) | эталон снят (GitLab 18.11.9); конфиг валиден, **`include:` остаётся** в `merged_yaml` целиком, с `rules` |
| `include.rules-all-filtered-nojobs` | все include отфильтрованы и у корня нет джоб (D7, хвост 515) | эталон снят (GitLab 18.11.9); **ошибка конфига** `jobs config should contain at least one visible job` в обоих режимах, `merged_yaml` при этом есть и состоит из одного `include:` |
| `include.rules-err-scalar` | `rules:` — скаляр (D6, хвост 509) | эталон снят (GitLab 18.11.9); **valid: false**, `` errors: ["include:rules config should be an array"] `` |
| `include.rules-err-hash` | `rules:` — мапа вместо последовательности (D6, хвост 509) | эталон снят (GitLab 18.11.9); **valid: false**, `` errors: ["include:rules config should be an array"] `` |
| `include.rules-err-rule-scalar` | правило — скаляр (D6, хвост 509) | эталон снят (GitLab 18.11.9); **valid: false**, `` errors: ["include:rule config should be a hash"] `` |
| `include.rules-err-unknown-key` | правило с неизвестными ключами `foo`, `bar` (D6, хвост 509) | эталон снят (GitLab 18.11.9); **valid: false**, `` errors: ["include:rule config contains unknown keys: foo, bar"] `` |
| `include.rules-err-blank` | правило — пустая мапа (D6, хвост 509) | эталон снят (GitLab 18.11.9); **valid: false**, `` errors: ["include:rule config can't be blank"] `` |
| `include.rules-err-empty-array` | `rules: []` (D6) | эталон снят (GitLab 18.11.9); **valid: false**, `` errors: ["include:rules config can't be blank"] `` |
| `include.rules-err-bad-when` | `when: sometimes` (D6) | эталон снят (GitLab 18.11.9); **valid: false**, `` errors: ["include:rule when unknown value: sometimes"] `` |
| `include.rules-err-bad-if` | `if` с обрывком выражения (D6) | эталон снят (GitLab 18.11.9); **valid: false**, `` errors: ["include:rule if invalid expression syntax"] `` |
| `include.rules-err-two-in-rule` | несколько ошибок в одном правиле `include:rules`: порядок: `if: '$A =='`, `when: sometimes`, `foo: 1` в одном правиле | эталон снят (GitLab 18.11.9); **valid: false** |
| `include.rules-err-two-entries` | ошибки в двух записях `include`: порядок: первая запись с правилом `{foo: 1}`, вторая с `rules: x` | эталон снят (GitLab 18.11.9); **valid: false** |
| `include.rules-err-missing-file` | ошибка `include:rules` против отсутствующего файла: `local: nope.yml` с правилом `{foo: 1}`, файла нет | эталон снят (GitLab 18.11.9); **valid: false** |
| `trigger.rules-err-empty-array` | `rules: []` у `trigger:include` | `child` с `trigger:include: [{local: child.yml, rules: []}]`; в тексте адрес `jobs:child:trigger:include:include:rules` | эталон снят (GitLab 18.11.9); **valid: false** |
| `trigger.rules-err-blank-rule` | правило-пустая мапа у `trigger:include` | то же с `rules: [{}]` | эталон снят (GitLab 18.11.9); **valid: false** |
| `trigger.rules-err-rule-scalar` | правило-скаляр у `trigger:include` | то же с `rules: [x]`; текст `rules should be an array of hashes`, не `rule config should be a hash` | эталон снят (GitLab 18.11.9); **valid: false** |
| `stages.pre-post-default` | `stages:` не задан, джобы в `.pre` и `.post` (SPEC §9.5, [ADR-0125](../../docs/adr/0125-inektsiya-edge-stadiy-vosproizvoditsya-rezolverom.md)) | эталон снят (GitLab 18.11.9); `stages:` в `merged_yaml` **не появляется**, инъекции нет: джобы с `.pre`/`.post` остаются как есть |
| `stages.pre-post-explicit` | `stages:` явно содержит `.pre` первым и `.post` последним (ADR-0125) | эталон снят (GitLab 18.11.9); `stages` без изменений: `[.pre, build, .post]` |
| `stages.post-not-last` | `.post` объявлен в середине `stages:` (ADR-0125) | эталон снят (GitLab 18.11.9); **`.post` переезжает в конец, `.pre` встаёт первым**: `stages` в `merged_yaml` — `[.pre, build, deploy, .post]` |
| `stages.pre-not-first` | `.pre` объявлен в середине `stages:` (ADR-0125) | эталон снят (GitLab 18.11.9); **`.pre` переезжает в начало, `.post` дописывается в конец**: `stages` в `merged_yaml` — `[.pre, build, deploy, .post]` |
| `stages.pre-undeclared` | `stages:` задан без `.pre`/`.post`, джобы стоят на обеих (ADR-0125) | эталон снят (GitLab 18.11.9); `stages` в `merged_yaml` — `[.pre, build, .post]`: обе дописаны |
| `stages.edge-include-only` | `stages:` только во включённом файле, джоба `.pre` в корне (ADR-0125; рядом с `stages.include_vs_root`) | эталон снят (GitLab 18.11.9); `stages` из включённого файла обрамлены: `[.pre, build, test, .post]` |
| `stages.undeclared-parallel` | неизвестная стадия у джобы с `parallel: 2`: имя экземпляра в сообщении: `test` со `stage: nope` и `parallel: 2` | эталон снят (GitLab 18.11.9); **valid: false** |
| `stages.undeclared-empty-matrix` | неизвестная стадия у джобы с `parallel: {matrix: []}`: пустая матрица не даёт экземпляров | `job` со `stage: nope`, `parallel: {matrix: []}` и валидная джоба | эталон снят (GitLab 18.11.9); **принят в обоих режимах**, `merged_yaml` с `stage: nope` |
| `needs.same-stage` | принимается ли `needs` на джобу **той же** стадии и играет ли роль порядок джоб в файле (SPEC §13.1) — единственная часть правила порядка стадий, у которой есть версионная граница (`FeatNeedsSameStage`, since 14.2) | эталон снят (GitLab 18.11.9) |
| `spec.two_docs` | два документа: `spec:inputs` в первом, джобы во втором — телом становится **последний** (SPEC §9.1) | эталон снят (GitLab 18.11.9) |
| `spec.no_header` | первый документ **без** `spec:`: заголовка нет, телом становится **первый** документ, второй теряется молча — и конфиг остаётся валидным | эталон снят (GitLab 18.11.9); тело — первый документ |
| `spec.three_docs` | три документа **без** ведущего `---`: заголовок + тело = последний, средний теряется | эталон снят (GitLab 18.11.9); тело — третий документ |
| `spec.three_docs_leading` | тот же файл **с** ведущим `---`: закрывает §23 п.10 — телом становится **второй** документ, а третий не разбирается вовсе | эталон снят (GitLab 18.11.9); тело — второй документ, потеря молчаливая |
| `spec.regex_unanchored` | незаякоренный `regex` у входа: принимает ли инстанс значение `verylowest` при `regex: (low\|high)` — то есть матчит ли `UntrustedRegexp` подстроку (SPEC §9.3.6, [ADR-0045](../../docs/adr/0045-neskalyarnye-inputs-iz-cli.md)) | эталон снят (GitLab 18.11.9); принимает, `valid=true`, ноль ошибок — подстрока, а не полное совпадение |
| `spec.rules_conditional_default` | доживает ли до `merged_yaml` условный `default`, выбранный `rules:` у `spec:input`: ходовое «заголовок каноникализация выбрасывает, значит `rules` паритет не задевают» — проверка, а не рассуждение. Один и тот же `comp.yml` подключён **дважды**, с `inputs: {mode: prod}` и `{mode: dev}`; у входа `size` нет ни `default`, ни `options` — только `rules` с двумя `if` на `$[[ inputs.mode ]]` (SPEC §9.3.6) | эталон снят (GitLab 18.11.9); **доживает** — `job-prod` с `echo "big"` и `job-dev` с `echo "small"` стоят в `merged_yaml` рядом, литералов `$[[ inputs.* ]]` не осталось ни в имени джобы, ни в теле скрипта. Заголовок при этом действительно выброшен: значение попадает в тело интерполяцией на Ф3c, и расхождение видно ровно на границе Ф5/Ф6. Попутно снято: двойное подключение одного файла с разными `include:inputs` инстанс принимает, `includes[]` даёт два элемента с одним `location` и разным `extra.inputs.mode`. **Резолвер на этом кейсе с эталоном расходится** — сегодня это единственное расхождение паритета: условие правила написано на языке выражений `rules:if`, вычислять его нечем, и в теле остаётся литерал `$[[ inputs.size ]]`. Кейс занесён в `knownDivergences()` в `tools/corpus/parity_test.go`: он **по-прежнему считается в число расхождений**, но не держит сборку красной, а переставший расходиться кейс роняет тест сам. Закрывается чекбоксом `rules/eval` в [ROADMAP](../../ROADMAP.md) |
| `spec.number_default_5_0` | как инстанс печатает в `merged_yaml` вход `type: number` с `default: 5.0`, подставленный через `$[[ inputs.n ]]` (хвост 232, [ADR-0117](../../docs/adr/0117-znachenie-vkhoda-koersitsya-na-vykhode-f3b.md)) | эталон снят (GitLab 18.11.9); `echo 5.0` — дробная часть сохраняется |
| `spec.number_default_5_5` | то же для `default: 5.5` | эталон снят (GitLab 18.11.9); `echo 5.5` |
| `spec.number_explicit_5_0` | то же для значения, переданного явно: `include:inputs: {n: 5.0}` в `.gitlab-ci.yml`, у входа в `comp.yml` только `type: number` | эталон снят (GitLab 18.11.9); `echo 5.0` |
| `spec.err_decl_boolean_options` | дословный серверный текст `cfg.spec`: `options:` у входа `type: boolean` (SPEC §9.3.6). Компонент `comp.yml` подключён из корня; так у всех `spec.err_*` | эталон снят (GitLab 18.11.9); simulated — `` `a` input: Options can only be used with string and number inputs ``; static отвечает «Local file … does not exist!» (без `ref` подключённый файл не виден), так у всех `spec.err_*` |
| `spec.err_decl_number_default_not_option` | `default: 3` вне `options: [1, 2]` у входа `type: number` | эталон снят (GitLab 18.11.9); simulated — `` `a` input: `3` cannot be used because it is not in the list of the allowed options `` (у `number` — «the allowed», у `string` — без артикля) |
| `spec.err_decl_number_value_5_0` | значение `5.0` из `include:inputs` против `options: [1]` у входа `type: number`: в какой форме сервер печатает число | эталон снят (GitLab 18.11.9); simulated — `` `a` input: `5.0` cannot be used because it is not in the list of the allowed options `` |
| `spec.err_decl_options_null` | `options: null` рядом с `default` — ошибка или «опций нет» | эталон снят (GitLab 18.11.9); **не ошибка** — `valid: true`, `expected.yml` есть |
| `spec.err_decl_options_scalar` | `options: foo` (скаляр) у объявления входа при `default: foo` | эталон снят (GitLab 18.11.9); simulated — `` header:spec:inputs:a input options should be an array `` (префикс формы `header:spec:inputs:a`, не `` `a` input: ``) |
| `spec.err_decl_regex_null_boolean` | `type: boolean`, `regex: null`, `default: true` | эталон снят (GitLab 18.11.9); simulated — `` `a` input: RegEx validation can only be used with string inputs `` |
| `spec.err_decl_regex_null_number` | `type: number`, `regex: null`, `default: 1` | эталон снят (GitLab 18.11.9); simulated — `` `a` input: RegEx validation can only be used with string inputs `` |
| `spec.err_decl_regex_null_string` | `type: string`, `regex: null`, `default: x` | эталон снят (GitLab 18.11.9); simulated — `Undefined error (<id>)`: внутренняя ошибка сервера с id запроса, текст недетерминирован |
| `spec.err_decl_string_default_not_option` | `default: c` вне `options: [a, b]` у строкового входа | эталон снят (GitLab 18.11.9); simulated — `` `a` input: `c` cannot be used because it is not in the list of allowed options `` |
| `spec.err_rule_cycle` | правила двух входов читают друг друга (ADR-0112) | эталон снят (GitLab 18.11.9); **не ошибка** — `valid: true`, `expected.yml` есть; glci остаётся строже и отвечает `cfg.spec` (SPEC §9.1) |
| `spec.err_rule_default_int_option_str` | `default: 1` (целое) против `options: ["1"]` у правила строкового входа: сравнение сырое или через `to_s` | эталон снят (GitLab 18.11.9); **сырое** — simulated `` `a` input: default '1' must be one of the options `` |
| `spec.err_rule_default_not_option` | `default: z` вне `options: [x, y]` у правила | эталон снят (GitLab 18.11.9); simulated — `` `a` input: default 'z' must be one of the options `` |
| `spec.err_rule_empty_map` | правило `{}` | эталон снят (GitLab 18.11.9); simulated — `` `a` input: can't be blank ``, и ничего больше об этом правиле |
| `spec.err_rule_number_5_0` | `default: 5.0` и `options: [5.0]` у правила входа `type: number` | эталон снят (GitLab 18.11.9); **не ошибка** — `valid: true`, `expected.yml` есть |
| `spec.err_rule_options_nodefault` | правило с `options:` и без `default:` | эталон снят (GitLab 18.11.9); simulated — `` `a` input: rule must define 'options' with at least one value and a 'default' `` |
| `spec.err_rule_options_scalar` | `options: foo` (скаляр) у правила при `default: foo` | эталон снят (GitLab 18.11.9); simulated — `` `a` input: options should be an array ``, единственная ошибка: `default` против не-списка не сверяется |
| `spec.err_rule_undef_second` | второе правило читает необъявленный вход `zz`, первое срабатывает (ADR-0112) | эталон снят (GitLab 18.11.9); **не ошибка** — `valid: true`, `expected.yml` есть; glci строже и отвечает `cfg.spec` |
| `spec.err_rule_undef_second_eval` | то же, но `include:inputs` даёт `m: w`, первое правило не срабатывает и вычисляется второе — с необъявленным входом | эталон снят (GitLab 18.11.9); **не ошибка** — `valid: true`, `expected.yml` есть: необъявленный вход читается как `nil` |
| `spec.err_rule_undef_single` | единственное правило читает необъявленный вход `zz` | эталон снят (GitLab 18.11.9); **не ошибка** — `valid: true`, `expected.yml` есть; glci строже и отвечает `cfg.spec` |
| `spec.err_rules_and_options` | `options:` и `rules:` у одного входа | эталон снят (GitLab 18.11.9); simulated — `header:spec:inputs:a config these keys cannot be used together: options, rules` — путь, а не `` `a` input: `` |
| `dupes.last_wins` | дубль ключа: имя джобы и `stage:` внутри джобы, повторённые дважды (SPEC §9.1, [ADR-0066](../../docs/adr/0066-dubli-klyuchey-posledniy-vyigryvaet.md)) | эталон снят (GitLab 18.11.9); `valid=true`, выигрывает последнее вхождение |
| `anchors.merge_seq` | `<<: [*a, *b]`, где оба источника объявляют `stage:` и `image:`: кто побеждает внутри одной последовательности (SPEC §9.2) | эталон снят (GitLab 18.11.9); выигрывает **левый** источник |
| `anchors.merge_twice` | два `<<` в одном маппинге на общий ключ: применяются ли оба и кто сильнее (SPEC §9.2) | эталон снят (GitLab 18.11.9); применяются **оба**, выигрывает **правый** |
| `anchors.merge_after_key` | `<<`, стоящий **после** собственного ключа маппинга: побеждает ли позиция или «свой ключ» (SPEC §9.2) | эталон снят (GitLab 18.11.9); выигрывает `<<`, то есть решает позиция |
| `include.glob-self` | выбрасывается ли из раскрытия `local:`-глоба файл, который сам этот глоб выполняет, когда совпадение приходит не с первого (корневого), а со вложенного уровня (SPEC §9.3.1) | эталон снят (GitLab 18.11.9); **выбрасывается** — в `includes[]` раскрытие глоба внутри `a.yml` даёт `.gitlab-ci.yml` и `b.yml`, но не сам `a.yml`. Механизм — не правило «без включающего файла», а фильтр глоба против `expandset`, где `a.yml` уже лежит ([ADR-0219](../../docs/adr/0219-include-local-net-detektora-tsikla-expandset-s-dublyami.md) D2). Второе вхождение `a.yml` в списке приходит не из его собственного глоба, а из `cases/include.glob-self/.gitlab-ci.yml`: `tools/oracle` заливает входной файл кейса в тот же каталог, глоб `*.yml` его матчит, а он включает `a.yml` буквальным путём. Кейс попутно показывает, что копия входного файла в каталоге кейса — часть раскладки, а не фон |
| `include.glob-self-explicit` | `a.yml` включает глоб, совпадающий с ним самим, **и** себя явным путём ([ADR-0219](../../docs/adr/0219-include-local-net-detektora-tsikla-expandset-s-dublyami.md) D1/D2) | эталон снят (GitLab 18.11.9); simulated — `Maximum of 150 nested includes are allowed!`, `merged_yaml` нет: глоб свой файл отбрасывает фильтром `expandset`, явный путь не фильтруется и раскрывается заново до лимита |
| `include.self` | `a.yml` включает себя явным путём (ADR-0219 D3): «includes itself», лимит или принятие | эталон снят (GitLab 18.11.9); simulated — `Maximum of 150 nested includes are allowed!`, `merged_yaml` нет; детектора самовключения нет |
| `include.remote` | `include: remote` по HTTP: инстанс качает файл с сервера хоста (`host.docker.internal:18080`, раздаёт `input/` кейса), glci читает ту же копию стратегией `local_file` из `glci-config.yml` кейса | эталон снят (GitLab 18.11.9); `valid: true`; на инстансе включён `allow_local_requests_from_web_hooks_and_services`, сервер на время снятия поднимается руками ([хвост 475](../../docs/tails.md)) |
| `include.project` | `include: project`: самовключение `root/glci-oracle`, `ref: oracle`, `file: /cases/include.project/included.yml`; glci — `local_file` на ту же копию | эталон снят (GitLab 18.11.9); `valid: true`, второй проект не нужен ([хвост 487](../../docs/tails.md)) |
| `include.template` | `include: template: Jobs/Test.gitlab-ci.yml`; копия — байты файла из `lib/gitlab/ci/templates` самого контейнера оракула (`docker cp`), glci читает её `local_file` | эталон снят (GitLab 18.11.9); `valid: true` ([хвост 495](../../docs/tails.md)) |
| `include.component` | `include: component` с `inputs:` и `spec:inputs` в теле: проект `root/glci-oracle-component`, тег `1.0.0`, файл `templates/hello.yml`; glci — `local_file` на копию и `gitlab.url` кейса для адреса по FQDN | эталон снят (GitLab 18.11.9); `valid: true`, проект не из каталога принят; адрес с `localhost:8929` принят, без порта — «the component path is not supported» ([хвост 506](../../docs/tails.md)) |
| `include.cycle-ab` | явный цикл `a.yml → b.yml → a.yml` (ADR-0219 D3 (i)): текст и момент ошибки | эталон снят (GitLab 18.11.9); simulated — `Maximum of 150 nested includes are allowed!`, `merged_yaml` нет; детектора цикла нет, рекурсию режет `ci_max_includes` |
| `include.explicit-glob` | явный `a.yml`, затем глоб на `a.yml` и `b.yml` в одном списке корня (ADR-0219 D1) | эталон снят (GitLab 18.11.9); `valid: true`; соседи по списку фильтру глоба невидимы — глоб раскрыт до добавления записей уровня в `expandset` |
| `include.glob-explicit` | тот же вопрос в обратном порядке: сначала глоб, потом явный путь к файлу, с которым глоб совпадает (ADR-0219 D1) | эталон снят (GitLab 18.11.9); `valid: true`, `merged_yaml` совпадает с `include.explicit-glob` |
| `include.root-glob` | глоб корня, совпадающий с самим `.gitlab-ci.yml`, когда корень пришёл как `content` (ADR-0219 D3 (ii)); пара к `push.include-root-glob` в `testdata/jobs` | эталон снят (GitLab 18.11.9); `valid: true`; копия корня включается один раз как обычный файл, её глоб уже ничего нового не находит |
| `include.glob-empty` | паттерн `local:`, не давший ни одного файла (SPEC §9.3.1 утверждает: ошибка `inc.local`) | эталон снят (GitLab 18.11.9); **не ошибка** — `valid:true`, `errors:[]`, `includes:[]`, а `include:` остаётся в `merged_yaml` нетронутым, как будто раскрытия не было вовсе; расхождение со SPEC доложено лиду отдельно, `canon.go` не тронут |
| `include.glob-star` | достаёт ли одиночная звезда (`f/*.yml`) файлы из подкаталогов совпавшего каталога (SPEC §9.3.1) | эталон снят (GitLab 18.11.9); **не достаёт** — `merged_yaml` содержит только `job-fa` из `f/a.yml`, `job-fsb` из вложенного `f/s/b.yml` отсутствует |
| `include.glob-dstar` | то же для двойной звезды без слэша (`f/**.yml`) | эталон снят (GitLab 18.11.9); **достаёт** — и `job-fa`, и `job-fsb` в `merged_yaml` |
| `include.glob-dstar-slash` | то же для двойной звезды со слэшем (`f/**/*.yml`) — наивное чтение требует хотя бы один промежуточный каталог, значит предсказывает только `job-fsb` | эталон снят (GitLab 18.11.9); **тоже достаёт оба** — группа `(.*?/)?`, которой GitLab переводит `**/` в regex, необязательна, и `job-fa` попадает в `merged_yaml` наравне с `job-fsb`; тот же охват, что у `f/**.yml`. SPEC §9.3.1 этим фактом уже исправлен — третья форма больше не описана как «только подкаталоги» |
| `include.glob-order` | порядок раскрытия `local:`-глоба трёх файлов с общим ключом `conflict` (`cases/include.glob-order/**.yml` на `a.yml`, `b.yml`, `z/a.yml`) | эталон снят (GitLab 18.11.9); `includes[]` даёт порядок лексикографически по полному пути от корня кейса — `.gitlab-ci.yml` → `a.yml` → `b.yml` → `z/a.yml` — и выигрывает **последний**, `z/a.yml`; тот же глоб матчит и входной `.gitlab-ci.yml`, добавляя четвёртый файл и второй, идентичный `root-job` в слияние — в отличие от `include.glob-self`, где self-match происходит у вложенного файла, уже лежащего в `expandset`, и фильтр его отбрасывает, здесь глоб выполняет сам корневой документ, а корня в `expandset` нет, и на 18.11.9 он себя **не исключает** ([ADR-0219](../../docs/adr/0219-include-local-net-detektora-tsikla-expandset-s-dublyami.md)); на `conflict`, за которым это дело заведено, лишний `root-job` не сказывается |
| `include.glob-pair-ab` | тот же вопрос попарно, без `z/a.yml`: `a.yml` против `b.yml` | эталон снят (GitLab 18.11.9); выигрывает `b.yml` |
| `include.glob-pair-az` | тот же вопрос попарно, без `b.yml`: `a.yml` против `z/a.yml` — пара, где глубина и алфавит расходятся | эталон снят (GitLab 18.11.9); выигрывает `z/a.yml` — глубина не важнее алфавитного порядка полного пути |
| `include.glob-pair-bz` | тот же вопрос попарно, без `a.yml`: `b.yml` против `z/a.yml` | эталон снят (GitLab 18.11.9); выигрывает `z/a.yml` |
| `include.glob-brace` | метасимвол `{a,b}` у `local:` — bash-style brace expansion или экранирование и буквальное совпадение (SPEC §9.3.1, ADR-0107)? Цель `{a,b}.yml` без единого `*` разделяет две гипотезы: подключение обоих файлов значило бы expansion, ошибка о несуществующем файле — литерал | эталон снят (GitLab 18.11.9); **литерал** — ошибка «Local file `cases/include.glob-brace/{a,b}.yml` does not exist!» одинаково в обоих режимах (файла с таким буквальным именем нет ни на одной ветке); `merged_yaml` нет ни у одного, `expected.yml` не пишется |
| `inc.form-project-nofile` | `include:project` без `file:` | эталон снят (GitLab 18.11.9); отказ `include:include config must specify the file where to fetch the config from`, обе стороны, [ADR-0211](../../docs/adr/0211-inc-local-inc-form-inc-inputs-proverki-i-teksty-servera.md) |
| `inc.form-component-noat` | `include:component` без `@` версии | эталон снят (GitLab 18.11.9); ``Component '…' - the component path is not supported``, обе стороны, [ADR-0211](../../docs/adr/0211-inc-local-inc-form-inc-inputs-proverki-i-teksty-servera.md) |
| `inc.form-remote-ftp` | `include:remote` со схемой `ftp://` | эталон снят (GitLab 18.11.9); ``Remote file `…` does not have a valid address!``, обе стороны, [ADR-0211](../../docs/adr/0211-inc-local-inc-form-inc-inputs-proverki-i-teksty-servera.md) |
| `inc.form-remote-noscheme` | `include:remote` без схемы (`example.com/a.yml`) | эталон снят (GitLab 18.11.9); тот же отказ «does not have a valid address», обе стороны, [ADR-0211](../../docs/adr/0211-inc-local-inc-form-inc-inputs-proverki-i-teksty-servera.md) |
| `inc.local-dotyml` | `local:` с файлом `.yml` — есть ли расширение у basename без имени | эталон снят (GitLab 18.11.9); ``Included file `…` does not have YAML extension!``, обе стороны, [ADR-0211](../../docs/adr/0211-inc-local-inc-form-inc-inputs-proverki-i-teksty-servera.md) |
| `inc.local-txt` | `local:` с расширением `.txt` | эталон снят (GitLab 18.11.9); отказ по расширению, обе стороны, [ADR-0211](../../docs/adr/0211-inc-local-inc-form-inc-inputs-proverki-i-teksty-servera.md) |
| `inc.local-seq` | `local: [a]` — последовательность вместо строки | эталон снят (GitLab 18.11.9); отказ по расширению с текстом ``["a"]``; glci говорит `inc.form` — принятое расхождение ID, хвост 256, [ADR-0211](../../docs/adr/0211-inc-local-inc-form-inc-inputs-proverki-i-teksty-servera.md) |
| `inc.local-dotdot` | `local: ../x.yml` — нормализует ли сервер выход за корень | эталон снят (GitLab 18.11.9); не нормализует: ``Local file `../x.yml` does not exist!``; glci говорит «escapes», хвост 257, [ADR-0211](../../docs/adr/0211-inc-local-inc-form-inc-inputs-proverki-i-teksty-servera.md) |
| `inc.local-dotdot-mid` | `local: a/../b.yml` — нормализация середины пути | эталон снят (GitLab 18.11.9); дословно «does not exist», без нормализации; glci нормализует, хвост 257, [ADR-0211](../../docs/adr/0211-inc-local-inc-form-inc-inputs-proverki-i-teksty-servera.md) |
| `inc.inputs-nospec` | `inputs:` у файла без заголовка `spec:` | эталон снят (GitLab 18.11.9); simulated — ``Given inputs not defined in the `spec` section…``, static — «does not exist» ([ADR-0075](../../docs/adr/0075-ref-u-ci-lint-deystvuet-tolko-pri-dry-run.md)), [ADR-0211](../../docs/adr/0211-inc-local-inc-form-inc-inputs-proverki-i-teksty-servera.md) |
| `interp.array_scalar` | вход `type: array`, подставленный вместо скаляра: становится ли узел-строка узлом-последовательностью, и что происходит с тем же входом внутри более длинной строки (SPEC §9.3.5) | эталон снят (GitLab 18.11.9); **становится** — `script` и `tags` приезжают последовательностями `[make build, make test]`, а `image: alpine:$[[ inputs.tag ]]` склеивается в `alpine:v1` |
| `interp.string_context` | не-строка внутри более длинной строки: отвергает GitLab или стрингифицирует, и в какой форме (SPEC §9.3.5 обещала отказ для `array` и `boolean`) | эталон снят (GitLab 18.11.9); **стрингифицирует** — `run ["a", "b"] now`, `flag is true`, `count is 5`, `empty is []`. Кейс закрывает сразу два вопроса: форму рендера ([ADR-0115](../../docs/adr/0115-nestroka-vnutri-dlinnoy-stroki-stringifitsiruetsya.md)) и коерсинг значения — `parallel: 5` приезжает **числом** при `type: number` с `default: '5'` ([ADR-0117](../../docs/adr/0117-znachenie-vkhoda-koersitsya-na-vykhode-f3b.md)) |
| `interp.unclosed` | незакрытая `$[[` и пустой блок `$[[  ]]`: ошибка парсинга или молча оставленный литерал (SPEC §9.3.5 обещала ошибку) | эталон снят (GitLab 18.11.9); **литерал** — `valid: true`, `$[[ inputs.a` и `[$[[  ]]]` доезжают до `merged_yaml` как есть, а закрытый блок рядом подставляется ([ADR-0116](../../docs/adr/0116-nezakrytyy-blok-ostayotsya-literalom.md)) |
| `interp.functions` | функции интерполяции на границах: `truncate` за концом строки, `posix_escape`, цепочка из трёх, и имя джобы как интерполированный ключ мапы (SPEC §9.3.5) | эталон снят (GitLab 18.11.9); ключ подставляется (`myjob:`), `truncate(1, 99)` на `abc` даёт `bc`, `truncate(99, 2)` — пустую строку, `posix_escape` превращает `a b;c$d` в экранированное для оболочки, а цепочка из трёх функций считается слева направо (GitLab 18.11.9) |
| `interp.split` | `split('sep')` как второй путь смены типа узла: строка режется в последовательность (SPEC §9.3.5) | **TODO: oracle** — функция появилась в GitLab 19.2, закреплённый инстанс 18.11.9 отвечает на неё `no function matching`, то есть ответом не той версии; кейс заведён одним `input/` и пропускается до инстанса 19.2 (SPEC §18.1, [ADR-0046](../../docs/adr/0046-orakul-do-pervoy-fazy.md), [ADR-0118](../../docs/adr/0118-gejt-versii-funktsii-sostavom-reestra.md)) |
| `include.dollar-dollar` | `$$X` в `include:local`, `X` не определена: какой из трёх файлов подключился — `inc/$.yml` (`$` и пустое значение `X`), `inc/$$X.yml` (путь как написан) или `inc/$X.yml` (`$$` свёрнуто в один знак); различает имя джобы в `merged_yaml` | эталон снят (GitLab 18.11.9); подключился **`inc/$.yml`** — `$$X` с неопределённой `X` даёт `$` и пустое значение, в `merged_yaml` джоба `job-one-dollar-bare`; статический прогон без `dry_run` отвечает `Local file ... inc/$.yml does not exist!`, поэтому эталон — ответ симуляции |
| `bool.keys-no` | ложная половина булевых литералов YAML 1.1 у значений ключей булевого типа (SPEC §23 п.25): `no`/`No`/`NO`/`off`/`Off`/`OFF` в `interruptible`, `allow_failure`, `artifacts:public`, `artifacts:untracked`, `cache:unprotect`, `inherit:default`, `inherit:variables`, `variables:expand`, `rules:allow_failure`, `needs:artifacts`, `needs:optional` | эталон снят (GitLab 18.11.9); **сворачиваются в `false`** — все написания приезжают в `merged_yaml` голым `false`, регистр не важен; `valid: true`, ноль ошибок и ноль предупреждений, то есть сервер не считает написание `no` даже поводом для замечания |
| `bool.keys-yes` | те же места для истинной половины: `yes`/`Yes`/`YES`/`on`/`On`/`ON` | эталон снят (GitLab 18.11.9); **сворачиваются в `true`**, `valid: true`, диагностики нет вовсе. Пара с `bool.keys-no` показывает, что резолюция — свойство литерала, а не ключа, и что обе половины ведут себя одинаково |
| `bool.variables` | значения `variables:` — единственное место, где значение заведомо не обязано быть булевым: плоские `no`/`yes`/`on`/`off` во всех регистрах рядом с закавыченными `"no"`/`'on'`, настоящими `false`/`true` и одиночными `n`/`y`; плюс `variables:` внутри джобы | эталон снят (GitLab 18.11.9); плоские — `false`/`true`, закавыченные остаются строками `'no'`/`'on'`, **одиночные `n` и `y` булевыми не являются** и приезжают строками `"n"`/`"y"`. Один символ кавычки решает, как и в `neg.quoted-no`; `valid: true` |
| `bool.strkey` | тот же литерал у ключей, чей тип — **строка**: `stage`, `image`, `environment:name`, а также элементом последовательностей `stages` и `tags` | эталон снят (GitLab 18.11.9); **сворачивается всё равно** — в `merged_yaml` стоят голые `false`/`true`, в том числе элементом `stages` и `tags`. Значит резолюция происходит в загрузчике YAML, до всякого знания о типе ключа, а несоответствие типу сервер ловит отдельно и позже: `stages config should be an array of strings…`, `jobs:job:stage config should be a string`, `jobs:job:image name should be a string` |
| `bool.trigger` | `trigger:forward:yaml_variables` и `trigger:forward:pipeline_variables` — булевы ключи на два уровня глубже джобы | эталон снят (GitLab 18.11.9); `false`/`true`, `valid: true` — глубина вложенности на резолюцию не влияет |
| `bool.mapkey-job` | тот же литерал **ключом маппинга**: имена джоб `no:` и `On:` | эталон снят (GitLab 18.11.9); ключ приезжает **закавыченной строкой** `'false':`/`'true':`, а не голым булевым — то есть в позиции ключа резолюция происходит, но результат печатается строкой. Сервер при этом отвечает `jobs:job name can't be blank` в обоих режимах и добавляет `jobs:job name should be a symbol`, `jobs:true name should be a symbol` в статическом |
| `bool.mapkey-var` | то же для имён переменных: `no:` и `On:` внутри `variables:` | эталон снят (GitLab 18.11.9); `'false':`/`'true':`, ошибка `variables:simple variable key must be an alphanumeric string`. Пара с `bool.mapkey-job` показывает, что правило про ключ маппинга общее, а не про имена джоб |

Три попарных кейса вместе с `include.glob-order` дают один и тот же порядок с трёх независимых
сторон: `a.yml` < `b.yml` < `z/a.yml`. Рабочая гипотеза «лексикографически по полному пути»
(упомянутая как непроверенная в разделе «Следующий пункт» CLAUDE.md на момент, когда эти кейсы
заводились) подтверждена, а не выбрана произвольно.

`include.layout` снимался первым — до того, как раскладка зацементирована в трёх десятках кейсов.
Ответ: раскладка служебной ветки верна, но `ref` работает только в паре с `dry_run: true`, из-за
чего запросов на кейс стало два ([ADR-0075](../../docs/adr/0075-ref-u-ci-lint-deystvuet-tolko-pri-dry-run.md)).
Отвечала на это ручная проба в `cases/probe/` служебной ветки; кейс `include.layout` в `testdata/`
заведён отдельно, и его `expected.yml` снят тем же прогоном.

**Блокер, из-за которого семь glob-кейсов раньше не снимались, снят.** `local:`-паттерн ломал
защиту `sameTree` в `tools/oracle` (ADR-0016): статический режим (без `ref`) резолвит `include` от
**дефолтной** ветки служебного проекта, где файлов кейса нет вовсе, и в отличие от буквального пути
(`include.layout`, `include.glob-self`), где недостающий файл даёт явную ошибку «Local file … does
not exist!» и `merged_yaml: null` (сравнение пропускается по построению, ADR-0075), паттерн с
нулевым совпадением ошибки не даёт — `valid: true`, `errors: []`, `includes: []`,
`include:` остаётся в `merged_yaml` нетронутым (снято на `include.glob-empty` выше). Оба ответа при
этом валидны, но резолвили разные файлы, и старый `sameTree` сравнивал их как если бы дерево должно
было совпасть, отказываясь сохранить эталон. Правка сузила гейт: `sameTree` теперь сверяет списки
`location` из `includes[]` обоих режимов **как есть** — `slices.Equal`, без сортировки и без
дедупликации, порядок и число повторов значимы (ADR-0106) — и пропускает сравнение деревьев (а не
весь кейс), когда списки не совпадают, то есть режимы читали разные файлы. Расхождение здесь
объясняется тем, *что* было прочитано, а не тем, что делает `dry_run` с уже прочитанным. Причина
пропуска попадает в отчёт прогона строкой
`tree comparison skipped: …`, а не проглатывается молча. Семь кейсов — `include.glob-star`,
`include.glob-dstar`, `include.glob-dstar-slash`, `include.glob-order`, `include.glob-pair-ab`,
`include.glob-pair-az`, `include.glob-pair-bz` — сняты этим прогоном и стоят в таблице выше.

### Полный список паритетных кейсов

В этом списке все кейсы — паритетные (сравнение с `merged_yaml` на границе Ф5/Ф6).
Те, что уже в таблице выше, помечены `(снят)`; остальные ждут эталона. Список неполон в одну
сторону и это не ошибка: кейс, заведённый сразу со своим эталоном, в план не попадает — плану
нечего про него планировать, и он живёт только в таблицах выше.
Кейс без `expected.yml` — `TODO: oracle` и `t.Skip` на нём обязателен (SPEC §18.1, ADR-0046).

| № | Кейс | Что проверяет | Состояние |
|---|---|---|---|
| 1 | `include.layout` | `include:local` на `ref: oracle` | (снят, 18.11.9) |
| 2 | `include.merge` | порядок include, stages замена, deep merge джоб по ключу (SPEC §9.3.1, §9.3.2) | (снят, 18.11.9) |
| 3 | `extends.reference` | `extends` + `!reference` (Ф4/Ф5) | (снят, 18.11.9) |
| 4 | `hidden.jobs` | скрытые джобы в `merged_yaml` (SPEC §23 п.5) | (снят, 18.11.9) |
| 5 | `extends.merge_key` | merge key `&` вместе с `extends`: якорь в include, extends подхватывает | TODO |
| 6 | `extends.hidden_parent` | скрытая джоба-родитель из include: `.base: extends: .hidden` | TODO |
| 7 | `stages.include_vs_root` | `stages:` из include против корневого (замена целиком, корень вытесняет, SPEC §9.3) | (снят, 18.11.9) |
| 8 | `stages.empty_root` | пустой корневой `stages:` поверх `stages:` из include | TODO |
| 9 | `spec.two_docs` | `spec:` в двух YAML-документах: первый — `spec:inputs`, второй — джобы | (снят, 18.11.9) |
| 10 | `spec.inputs_array` | `$[[ inputs.x ]]` типа `array` меняет структуру дерева (SPEC §9.3.6) | TODO |
| 11 | `include.local_relative` | `include: local:` с относительным путём, файл рядом с точкой входа | TODO |
| 12 | `include.template_gitlab` | `include: template: gitlab-ci.yml` — стандартный шаблон | TODO |
| 13 | `include.template_project` | `include: template: project:` — шаблон из другого проекта | TODO |
| 14 | `include.component` | `include: component:` (FeatIncludeComponent, since 16.3) | (снят, 18.11.9) |
| 15 | `include.raw` | `include: raw:` — инлайн-строка YAML внутри include | TODO |
| 16 | `include.file` | `include: file:` — один файл, не `.gitlab-ci.yml` | TODO |
| 17 | `include.project_file` | `include: project:file:` — файл из другого проекта | TODO |
| 18 | `include.rule` | `include: rule:` — include по условию `if` | TODO |
| 19 | `include.local_multiple` | три+ `include: local:` на один файл: глубина merge | TODO |
| 20 | `extends.self_reference` | джоба extends сама себя: `extends: .this` | TODO |
| 21 | `extends.deep_chain` | цепочка extends: `.c` → `.b` → `.a` — три уровня | TODO |
| 22 | `extends.with_script` | extends + `script:` override vs append | TODO |
| 23 | `extends.image_override` | extends + `image:` строка vs mapping | TODO |
| 24 | `extends.artifacts` | extends + `artifacts:` merge стратегия | TODO |
| 25 | `extends.services` | extends + `services:` добавление vs замена | TODO |
| 26 | `extends.variables` | extends + `variables:` merge dict | TODO |
| 27 | `extends.rules` | extends + `rules:` sequence merge | TODO |
| 28 | `extends.needs` | extends + `needs:` sequence merge | TODO |
| 29 | `extends.inherit` | `inherit:` ключей в extends (since 15.10) | TODO |
| 30 | `include.local_crlf` | `include: local:` + файл с CRLF | TODO |
| 31 | `include.local_bom` | `include: local:` + файл с BOM | TODO |
| 32 | `include.local_nested` | вложенный include: файл из include тоже делает `include: local:` | TODO |
| 33 | `include.local_cycle` | цикл в include: A → B → A (ловится диагностикой) | TODO |
| 34 | `include.local_max` | >50 includes (лимит `ci_max_includes`, SPEC §9.3.1) | TODO |
| 35 | `include.local_size` | большой YAML > `ci_max_total_yaml_size_bytes` | TODO |
| 36 | `anchors.merge_seq` | `<<: [*a, *b]`, где `*a` и `*b` объявляют один ключ: кто побеждает | (снят, 18.11.9) |
| 37 | `anchors.merge_twice` | два `<<` в одном маппинге на общий ключ: оба ли применяются и кто сильнее | (снят, 18.11.9) |
| 38 | `anchors.merge_after_key` | `<<` после собственного ключа маппинга: решает позиция или «свой ключ» | (снят, 18.11.9) |
| 39 | `extends.nesting-open` | асимметрия границы `extends` (SPEC §23 п.17): цепочка из 12 узлов, `n11` без `extends:` | (снят, 18.11.9) |
| 40 | `extends.nesting-empty` | тот же граф из 12 узлов, `n11` с `extends: []` | (снят, 18.11.9) |
| 41 | `extends.nesting-open-13` | отвергающая сторона потолка «12 узлов, открытый хвост»: тот же граф на 13 узлов, `n12` без `extends:` | (снят, 18.11.9) |
| 42 | `extends.nesting-empty-11` | принимающая сторона потолка «11 узлов при `extends: []`»: тот же граф на 11 узлов, `n10` с `extends: []` | (снят, 18.11.9) |
| 43 | `empty.comment` | пустой пайплайн через строку-комментарий, `# nothing` (SPEC §23 п.19) | (снят, 18.11.9) |
| 44 | `empty.divider` | пустой пайплайн через голый `---` без тела | (снят, 18.11.9) |
| 45 | `empty.mapping` | пустой пайплайн через `{}` | (снят, 18.11.9) |
| 46 | `empty.null` | пустой пайплайн через корневой скаляр `null` | (снят, 18.11.9) |
| 47 | `empty.tilde` | пустой пайплайн через корневой скаляр `~` | (снят, 18.11.9) |
| 48 | `empty.false` | пустой пайплайн через корневой скаляр `false` | (снят, 18.11.9) |
| 49 | `empty.sequence` | пустой пайплайн через пустую последовательность `[]` | (снят, 18.11.9) |
| 50 | `empty.string` | пустой пайплайн через пустую строку `''` | (снят, 18.11.9) |
| 51 | `empty.leading-doc` | комментарий-документ перед настоящим телом, `# c\n---\njob:\n  script: x`: валиден, контрольная точка «не всё, что похоже на пустоту, пусто» | (снят, 18.11.9) |
| 52 | `spec.trailing-blank` | `spec:` без ведущего `---`: не заголовок документа (ADR-0134), а обычный корневой ключ job-shaped, второй документ пуст | (снят, 18.11.9) |
| 53 | `empty.two-blank` | два пустых документа подряд, `---\n---\n` | (снят, 18.11.9) |
| 54 | `empty.no` | пустой пайплайн через корневой `no` — булев литерал YAML 1.1, который Psych решает как `false` | (снят, 18.11.9) |
| 55 | `empty.off` | то же для `off` | (снят, 18.11.9) |
| 56 | `bool.keys-no` | ложная половина булевых литералов YAML 1.1 (`no`/`off` во всех регистрах) у значений ключей булевого типа (SPEC §23 п.25) | (снят, 18.11.9) |
| 57 | `bool.keys-yes` | истинная половина (`yes`/`on`) в тех же девяти местах | (снят, 18.11.9) |
| 58 | `bool.variables` | значения `variables:`: плоские против закавыченных, настоящие `false`/`true` и одиночные `y`/`n` рядом | (снят, 18.11.9) |
| 59 | `bool.strkey` | тот же литерал у ключей **строкового** типа и элементом последовательности (`stages`, `tags`) | (снят, 18.11.9) |
| 60 | `bool.trigger` | `trigger:forward:*` — булевы ключи на два уровня глубже джобы | (снят, 18.11.9) |
| 61 | `bool.mapkey-job` | тот же литерал **ключом маппинга**: имена джоб `no:` и `On:` | (снят, 18.11.9) |
| 62 | `bool.mapkey-var` | то же для имён переменных внутри `variables:` | (снят, 18.11.9) |

`empty.no` и `empty.off` — контроль того, что YAML 1.1 булевы литералы (`no`/`off`, не только
`false`) на корне документа получают тот же вердикт и то же дерево `--- {}\n`, что и `empty.false`:
Psych решает их как `false` до того, как документ дойдёт до проверки «есть ли джобы».

Кейсы 56–62 отвечают на SPEC §23 п.25 — расхождение YAML 1.1 / YAML 1.2 у булевых литералов — и
закрывают его целиком. Правило, снятое инстансом, состоит из трёх частей, и ни одна из них не
выводится из остальных. **Первая:** Psych резолвит **plain** скаляр — `yes|true|on` в `true`,
`no|false|off` в `false`, регистр не важен (`nO`, `Off`, `YES` в кейсах 56 и 57 приезжают наравне с
`no` и `yes`); закавыченный скаляр остаётся строкой (`"no"`, `'on'` в 58 — та же граница, что у
`neg.quoted-no`), а одиночные `y` и `n` булевыми **не являются**: это замерено, а не выведено из
регулярного выражения. **Вторая:** резолюция не зависит от того, куда литерал попал. Значение ключа
булевого типа (56, 57), значение ключа **строкового** типа (59), значение переменной (58), элемент
последовательности (59: `stages`, `tags`) и значение на два уровня глубже джобы (60) сворачиваются
одинаково — в голые `false`/`true`. То есть это работа загрузчика YAML, происходящая до всякого
знания о типе ключа: сервер потом ругается на тип (`stages config should be an array of strings`,
`jobs:job:image name should be a string`), но в `merged_yaml` уже стоит булево. **Третья:** в
позиции **ключа маппинга** тот же литерал печатается не булевым, а закавыченной строкой —
`'false':`, `'true':` (61 для имени джобы, 62 для имени переменной). Пара 61/62 нужна именно затем,
чтобы правило не было прочитано как «про имена джоб»: оно про ключ маппинга.

`bool.strkey`, `bool.mapkey-job` и `bool.mapkey-var` инстанс считает невалидными, но в таблице
негативных кейсов их нет: у них есть `merged_yaml`, и сравнивается дерево. Отказ у них сверяется так
же, как у негативных кейсов (раздел «Негативные кейсы»): `merged_yaml` сверку ошибок не отменяет.

Кейсы 43–50 отвечают на SPEC §23 п.19 — трактовку пустого `.gitlab-ci.yml` — восемью разными
формами «пустоты» на корне документа. Инстанс сводит все восемь к одному дереву,
`merged_yaml: "--- {}\n"`, и одному вердикту `"jobs config should contain at least one visible
job"`: комментарий, голый `---`, `{}`, `null`, `~`, `false`, `[]` и `''` для него неразличимы.
Единственное исключение внутри восьмёрки было бы у файла нулевой длины — но он в этот список не
входит: пустой `content` меняет поведение самого запроса `ci/lint`, а не только семантику YAML
(см. ниже). `empty.leading-doc` и `spec.trailing-blank` — контрольные точки по соседству, а не про
пустоту тела: первый показывает, что комментарий-документ перед настоящим не трогает результат;
второй — что `spec:` вне позиции заголовка (без ведущего `---`) читается как обычный ключ верхнего
уровня, job-shaped, и получает свою отдельную ошибку `"jobs spec config should implement the
script:, run:, or trigger: keyword"` вместе с `"no visible job"`. `empty.two-blank` — два пустых
документа подряд, ответ инстанса тот же, что у одного.

Файл нулевой длины (`content: ""`) в этот корпус не заведён: `static`-режим отвечает отдельным
вердиктом `"Please provide content of .gitlab-ci.yml"`, а `simulated` (`ref` + `dry_run: true`)
при пустом `content` подставляет вместо него настоящий `.gitlab-ci.yml` ветки `oracle` — отвечает
не про пустоту, а про содержимое служебной ветки, и сравнение вышло бы не с тем деревом. Решение
лида: это не паритетный кейс уровня 1, а тест уровня приложения плюс дословная цитата вердикта
в ADR.

Кейсы 36–38 сняты одним прогоном и закрывают приоритет `<<` целиком. Ответ инстанса — правило
одно и оно позиционное: записи маппинга применяются в порядке документа, `<<` вносит ключи своих
источников на своём месте, и **побеждает последняя запись**. Отсюда три следствия, каждое со
своим кейсом: внутри `<<: [*a, *b]` сильнее **левый** источник (36), из двух `<<` одного маппинга
сильнее **правый** и применяются **оба** (37), а `<<` после собственного ключа этот ключ
**затирает** (38). Так работает Psych, которым парсит GitLab: `revive_hash` делает `hash.merge!`
на каждый `<<`, а последовательность сначала сливает в отдельный хеш через `val.reverse_each`.
Два из трёх правил не совпадают с декодером `goccy/go-yaml`, которым пользуется этот репозиторий
(он отдаёт последовательность правому источнику и всегда предпочитает собственный ключ), поэтому
делегировать библиотеке нельзя, а разница видна только там, где источники объявляют общий ключ.

Кейсы 39–42 сняты четырьмя прогонами и закрывают потолок глубины `extends` целиком: две пары, по
паре на границу (SPEC §9.4, §23 п.17,
[ADR-0119](../../docs/adr/0119-glubina-extends-schitaetsya-po-tsepochke.md)). Пара из одного
столбца доказывала бы ноль — она проходит и при прочтении «двенадцатый узел всегда ошибка», и при
серверном «двенадцатый узел, только если сам объявляет `extends:`»; асимметрию видно лишь при
сравнении пар. Ответ инстанса: хвост без ключа `extends:` принимается двенадцатью узлами (39) и
отвергается тринадцатью (41), хвост с `extends: []` — одиннадцатью (42) против двенадцати (40).
Оба отказа несут при `merged_yaml: null` одну и ту же единственную ошибку —
``n11: nesting too deep in `extends` ``, — и на цепочке из 13 узлов назван **`n11`, а не последний
`n12`**: `n11` сам объявляет `extends:` и стоит на позиции 11, а `n12` не `extensible?` и до
сравнения с `MAX_NESTING_LEVELS` не доходит. То есть замером подтверждён и узел диагностики, а не
только вердикт. Само число 10 (`MAX_NESTING_LEVELS`) остаётся константой исходников и оракулом не
измеряется ни на одном инстансе. У отвергающих кейсов (40, 41) `expected.yml` нет и сравнивать
деревья не с чем: `TestParity` проверяет для них лишь согласованность самого эталона и текста
сообщения не сверяет — совпадение glci по узлу снято бинарём и табличным тестом
`TestExtendsCountsTheChainAndNotTheOrderOfDeclaration` в `internal/resolve/extends_test.go`.

`inherit: default: false` — **не паритетный кейс**: на границе Ф5/Ф6 `inherit` не применён ни одной
стороной, обе совпадут при любой реализации Ф6, кейс доказывает ноль; уходит в табличные тесты Ф6
в M1b.

## Негативные кейсы

Ответ на битый конфиг снимается тем же запросом, что и положительный, — цена нулевая. Тест
сверяет множество кейсов — glci обязан ругаться на те же входы и не ругаться на остальные, — а на
отвергнутом кейсе и саму ошибку `simulated`: glci сообщает её под ID, ожидаемым для кейса, и тем же
текстом, в сообщении или в подсказке. Тексты меняются между версиями GitLab, поэтому сверяется только
эталон той версии, на которую закреплён инстанс, и glci при сверке нацелен на неё же; у текста
сервера перед сравнением снимаются префикс `` `<файл>`: `` и конечная точка.

| Кейс | Что GitLab отвергает | Чем ломается | Состояние |
|---|---|---|---|
| `neg.jobname` | недопустимое имя джобы (`cfg.jobname`) | имя джобы в 260 символов при пределе 255 | эталон снят (GitLab 18.11.9) |
| `neg.rules-only` | смешение `rules` и `only`/`except` в одной джобе | `rules` и `only` у одной джобы | эталон снят (GitLab 18.11.9) |
| `neg.dependencies` | `dependencies` на джобу вне `needs` (`cfg.dependencies`) | `needs: [build]` + `dependencies: [other]`, обе джобы существуют | эталон снят (GitLab 18.11.9) |
| `neg.rules-if-literal` | числовой литерал в `rules:if` (SPEC §12.2) | `if: '$N == 5'` без кавычек вокруг `5` | эталон снят (GitLab 18.11.9) |
| `neg.needs-forward` | `needs` вперёд по стадиям (SPEC §23 п. 8, [ADR-0043](../../docs/adr/0043-needs-vperyod-po-stadiyam.md)) | джоба стадии `build` с `needs: [test]`, где `test` — стадия позже | эталон снят (GitLab 18.11.9) |
| `neg.needs-forward-optional` | тот же отказ при `optional: true`: `optional` не снимает нарушения порядка стадий (SPEC §5.4, §13.1, [ADR-0043](../../docs/adr/0043-needs-vperyod-po-stadiyam.md)) | то же, что в `neg.needs-forward`, но ссылка в длинной форме с `optional: true` | эталон снят (GitLab 18.11.9) |
| `neg.needs-two-jobs` | две джобы с неопределёнными `needs`: сколько ошибок и чья | `b`, затем `a` на одной стадии, `needs: [ghost1]` и `needs: [ghost2]` | эталон снят (GitLab 18.11.9) |
| `neg.needs-two-in-one` | в одной джобе неопределённый и вперёдсмотрящий `needs` | `build` с `needs: [ghost, test]`, `test` на стадии позже | эталон снят (GitLab 18.11.9) |
| `neg.needs-dup-and-undefined` | повтор в `needs` вместе с неопределённым | `needs: [x, x, ghost]`, `x` на ранней стадии | эталон снят (GitLab 18.11.9) |
| `neg.needs-forward-and-cycle` | `needs` вперёд по стадиям и самоцикл в одном конфиге | `build` с `needs: [test]`, `test` с `needs: [test]` | эталон снят (GitLab 18.11.9) |
| `neg.needs-parallel` | неопределённый `needs` у джобы с `parallel: 2`: имя экземпляра в сообщении | `test` с `parallel: 2` и `needs: [ghost]` | эталон снят (GitLab 18.11.9) |
| `neg.needs-matrix` | то же при `parallel:matrix` | `test` с `matrix: [{A: [x, y]}]` и `needs: [ghost]` | эталон снят (GitLab 18.11.9) |
| `neg.needs-rules-after-job` | `needs` джобы и `rules:needs` с неопределёнными целями: что идёт первым | `a` с `needs: [ghost1]` и `rules: [{when: always, needs: [ghost2]}]` | эталон снят (GitLab 18.11.9) |
| `neg.processor-stage-first` | неизвестная стадия и неопределённый `needs` в одной джобе: что идёт первым | `a` со `stage: nope` и `needs: [ghost]` | эталон снят (GitLab 18.11.9) |
| `neg.processor-dependencies-before-needs` | неопределённые `dependencies` и `rules:needs` в одной джобе: что идёт первым | `a` с `dependencies: [ghostd]` и `rules: [{when: always, needs: [ghostn]}]` | эталон снят (GitLab 18.11.9) |
| `neg.processor-order-include` | ошибка включённого файла против ошибки корня | `include: lib.yml` с джобой `z` (`needs: [ghostz]`), в корне после `include` джоба `a` (`needs: [ghosta]`); static не видит `include:local` и отвечает `Local file ... does not exist!` | эталон снят (GitLab 18.11.9) |
| `neg.rules-if-workflow` | обрывок выражения в `workflow:rules:if` | `workflow: {rules: [{if: '$A =='}]}` и обычная джоба | эталон снят (GitLab 18.11.9) |
| `neg.rules-if-trigger-include` | обрывок выражения в `rules:if` у `trigger:include` (адрес ошибки, хвост 18) | `child` с `trigger:include` из `child.yml` и `rules: [{if: '$A =='}]` | эталон снят (GitLab 18.11.9) |
| `neg.needs-target-undeclared-stage` | `needs` на джобу, чья стадия не объявлена | `a` на `build` с `needs: [b]`, `b` на `stage: nope` | эталон снят (GitLab 18.11.9) |
| `neg.dependencies-target-undeclared-stage` | `dependencies` на джобу, чья стадия не объявлена | `a` на `build` с `dependencies: [b]`, `b` на `stage: nope` | эталон снят (GitLab 18.11.9) |
| `neg.dependencies-forward` | порядок стадий у `dependencies:` **сам по себе**, без `needs` в джобе (`cfg.dependencies`, SPEC §5.4, §13.1) | джоба стадии `build` с `dependencies: [test]` и без `needs` вовсе, где `test` — стадия позже | эталон снят (GitLab 18.11.9) |
| `neg.needs-excluded` | `needs` на джобу, исключённую в этом пайплайне (`job.needs.excluded`) | цель `needs` отсечена своим `rules:if` по несуществующей ветке | эталон снят (GitLab 18.11.9, только simulated) |
| `neg.pipe-empty` | пайплайн, в котором не осталось ни одной джобы (`pipe.empty`) | `workflow:rules`, не совпавшие ни с чем | эталон снят (GitLab 18.11.9, только simulated) |
| `neg.scalar-root` | корневой документ — не мэппинг (`cfg.schema`) | скаляр `foo` на месте всего документа | эталон снят (GitLab 18.11.9) |
| `neg.true-root` | корневой документ — не мэппинг (`cfg.schema`) | голый `yes` (булево true) на месте всего документа | эталон снят (GitLab 18.11.9) |
| `neg.include-blank-false` | `include:local` на файл, чьё содержимое — `false` | `blank.yml` = `false` | эталон снят (GitLab 18.11.9, static и simulated разными текстами — см. ниже) |
| `neg.include-blank-comment` | то же, файл только с комментарием | `blank.yml` = `# nothing\n` | эталон снят (GitLab 18.11.9, static и simulated разными текстами) |
| `neg.include-blank-mapping` | то же, файл — пустой, но валидный мэппинг `{}` | `blank.yml` = `{}` | эталон снят (GitLab 18.11.9, static и simulated разными текстами) |
| `neg.include-whitespace` | то же, файл из одних пробельных байт | `blank.yml` = `\n\n` | эталон снят (GitLab 18.11.9, static и simulated разными текстами) |
| `neg.quoted-no` | корневой документ — не мэппинг (`cfg.schema`) | квотированный скаляр `'no'` на месте всего документа | эталон снят (GitLab 18.11.9) |
| `novisible.no-jobs` | конфиг, в котором нет ни одной джобы вообще (`cfg.jobs`, SPEC §23 п.24) | только `variables:` и `stages:`, ни одного ключа-джобы | эталон снят (GitLab 18.11.9); `merged_yaml` есть, оба режима отвечают одинаково |
| `novisible.hidden-only` | конфиг из одних скрытых джоб (`cfg.jobs`) | единственная `.hidden` со `script:` | эталон снят (GitLab 18.11.9); тот же текст, что и у `novisible.no-jobs` — «джоб нет вовсе» и «джобы есть, но все скрытые» не различаются |
| `novisible.hidden-workflow-false` | тот же конфиг под `workflow:rules`, не совпавшими ни с чем (`cfg.jobs`) | `.hidden` + `if: $CI_COMMIT_BRANCH == "this-branch-does-not-exist-glci-oracle"` | эталон снят (GitLab 18.11.9); вердикт не меняется — значит он структурный (Ф8), а не профильный (Ф10) |

`neg.include-blank-*` и `neg.include-whitespace` не укладываются даже в правило «static и simulated
согласны, только разными путём» из абзаца про ADR-0075: у обоих режимов здесь есть ошибка, но по
разным причинам и с разным текстом. `static` не видит `ref`, поэтому файла с точки зрения static
попросту нет — `` Local file `cases/<case>/blank.yml` does not exist! ``, обычная асимметрия
ADR-0075. `simulated` файл находит и читает, и тут ответ раскалывается на два разных текста:
для `false`, `# nothing\n` и `{}` — `` Included file `cases/<case>/blank.yml` does not have
valid YAML syntax! `` (включая `{}` — валидный YAML и валидный пустой мэппинг сам по себе,
что подтверждает: `include:local` требует от файла большего, чем «распарсился», требование не
снято этим корпусом дальше синтаксического текста ошибки); для одних пробельных байт (`\n\n`) —
другой, `` Local file `cases/<case>/blank.yml` is empty! ``. То есть `include:local` различает
«файл, который распарсился во что-то, что не годится содержимым файла для include» и «файл, в
котором вообще нет непробельных байт» — двумя разными сообщениями, ни одно из которых не совпадает
с вердиктом на тот же текст **на корне** (`empty.comment`/`empty.mapping`/`empty.false` и парная
восьмёрка выше, где то же содержимое, будучи корневым документом, даёт не ошибку `include`, а
`{}` + `no visible job`).

`neg.quoted-no` держит границу с `empty.no`/`empty.off` рядом: в одинарных кавычках `'no'` для
Psych — квотированный скаляр, не участвующий в резолюции булевых литералов YAML 1.1 (Psych
5.3.1), и остаётся строкой `"no"` — тем же классом, что и `foo` в `neg.scalar-root`, а не тем, что
голый `no`, который превращается в `false` и дальше в `{}`. Один символ кавычки решает, в какую из
двух групп попадает вход.

`neg.scalar-root` не укладывается в правило «валиден и ломает ровно одно» соседних строк: под
скаляром нет пайплайна, который мог бы быть валиден — оба режима отвечают `"Invalid configuration
format"` без `merged_yaml`, той же формой ответа, что и восемь кейсов `empty.*` из списка выше
отвечают `"no visible job"` **с** деревом. Разница в том, что YAML `null`/`~` (и пустой/скалярный
не-мэппинг вроде `false`, `[]`, `''`) сервер сначала превращает в пустой хеш и только потом
проверяет на отсутствие джоб, а настоящий непустой скаляр `foo` до этой проверки не доходит вовсе
и отвергается на шаге "это вообще мэппинг?". Строка держит эту границу, а не очередное нарушение
`cfg.*`-правила на валидном пайплайне.

Каждый негативный вход ломает **ровно одно** и в остальном валиден: иначе GitLab отвечает первой
попавшейся ошибкой, и эталон оказывается про другое. У `neg.jobname` взята длина имени: другой
половины («зарезервированное слово») у `cfg.jobname` нет — зарезервированный ключ корня не
становится джобой и отвергается как глобальный ключ, а не как имя
([ADR-0197](../../docs/adr/0197-cfg-jobname-proverki-imeni-a-ne-spisok-zarezervirovannyh.md)).
У `neg.pipe-empty` отсечение сделано именно через `workflow:rules`, потому что измеренный текст
вердикта («The pipeline did not run. Review the workflow:rules configuration for the pipeline.»)
приходит только от них; конфиг вообще без джоб дал бы другую ошибку — «should contain at least
one visible job».
Эту вторую ошибку держат `novisible.*`: три кейса на один вердикт `"jobs config should contain at
least one visible job"`, снятые ровно затем, чтобы отделить его от `pipe.empty`. `novisible.no-jobs`
и `novisible.hidden-only` показывают, что «джоб нет» и «все джобы скрытые» — один ответ, а не два;
`novisible.hidden-workflow-false` — что ответ не зависит от `workflow:rules` и приходит одинаковым
в обоих режимах, то есть принадлежит конфигу, а не паре «конфиг + профиль». Отсюда `Scope=Resolve`
у `cfg.jobs` и место диагностики — Ф8, а не Ф10. Четвёртый носитель того же текста — `empty.mapping`
и вся восьмёрка `empty.*` выше: пустой документ сводится к `{}`, а `{}` не объявляет ни одной
видимой джобы.
У `neg.needs-forward` эталон снят **в обоих режимах**, и это и есть ответ на §23 п. 8: вердикт
приходит одинаковым и в статическом запросе, и в симулированном (`ref: oracle`, `dry_run: true`),
то есть отказ принадлежит конфигу, а не паре «конфиг + профиль», и `Scope` строки остаётся
`Resolve` (SPEC §5.9). Соседний факт — что `optional: true` от этого отказа **не спасает** — в эту
фикстуру не входит намеренно: это утверждение о другом конфиге, и один эталон не может стоять за
двумя. У него своя фикстура, `neg.needs-forward-optional`, отличающаяся ровно длинной формой
ссылки; читаются они парой — одинаковый вердикт с обеих сторон и есть смысл слова «не спасает».
Третье утверждение того же абзаца SPEC §5.4/§13.1 — что порядок стадий действует у
`dependencies:` **без** `needs` в джобе — держит `neg.dependencies-forward`, где `needs` нет
вовсе: с `needs` в игру вошла бы вторая половина `cfg.dependencies` («цель присутствует в
`needs`»), у GitLab появился бы второй повод отказать, и эталон перестал бы называть первый.
Эту половину покрывает `neg.dependencies`, которая `needs` несёт именно поэтому.

Незаякоренный `regex` в `spec:inputs` в этот список **не входит**: GitLab его принимает
(SPEC §9.3.6), и кейс на него живёт среди положительных.

Все девять снимаются тем же lint'ом и тем же прогоном: `errors[]` приезжает в тех же двух ответах,
что и `merged_yaml`, поэтому цена негативного эталона нулевая (SPEC §18.1.1). Два последних кейса
при этом имеют `Scope=Profile` (SPEC §5.9): у glci ошибка есть не у конфига, а у пары «конфиг +
профиль», и она считается после Ф10 — а у GitLab их вердикт приходит **только от режима
`simulated`**, при `dry_run: false` он не снимается вовсе, поэтому они и лежат в
`oracle-errors.json` под своим режимом. Профильный **состав джоб** для них снимается оракулом
уровня 2 и лежит в `testdata/jobs/` ([ADR-0017](../../docs/adr/0017-orakul-urovnya-2.md)); здесь
хранится только то, на что ругнулся lint.

Тест сверяет **множество кейсов**, на которых ругаются обе стороны, а на каждом отвергнутом — ID и
текст ошибки `simulated` (раздел «Негативные кейсы»).

## Формы ключей, которые сервер отвергает

По кейсу на форму, в остальном конфиг валиден. Отказ сверяется по ID и тексту (`TestGlciComplainsWhereTheOracleDoes`); принятые формы — контроль.

| Кейс | Форма | Состояние |
|---|---|---|
| `form.artifacts-codequality-int` | `artifacts:reports:codequality: 1` | эталон снят (GitLab 18.11.9); принят в обоих режимах |
| `form.artifacts-coverage-report-scalar` | `artifacts:reports:coverage_report: x` | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах |
| `form.artifacts-dotenv-map` | `artifacts:reports:dotenv` мэппингом | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах |
| `form.artifacts-junit-int` | `artifacts:reports:junit: 1` | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах |
| `form.env-name-on` | `environment: {name: On}` | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах |
| `form.env-scalar-on` | `environment: On` | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах |
| `form.exists-int` | `rules:exists: 5`, неизвестная форма | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах |
| `form.exists-project-ref` | `exists: {project, ref, paths}`, допустимая форма (контроль) | эталон снят (GitLab 18.11.9); static принимает, simulated отвергает |
| `form.exists-ref-noproject` | `exists: {paths, ref}` без `project` | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах |
| `form.exists-string` | `rules:exists` строкой (`exists: Dockerfile`) | эталон снят (GitLab 18.11.9); принят в обоих режимах |
| `form.exists-unknown-child` | `exists` с неизвестным ребёнком `foo` | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах |
| `form.include-exists-ref-noproject` | `ref` без `project` под `include:rules` | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах |
| `form.retry-default-when-bogus` | то же под `default:` | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах |
| `form.retry-when-all` | `retry:when` со всеми допустимыми значениями 18.11.9 | эталон снят (GitLab 18.11.9); принят в обоих режимах |
| `form.retry-when-bogus` | `retry:when` скаляром с неизвестным значением | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах |
| `form.retry-when-list-bogus` | `retry:when` списком с неизвестным значением | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах |
| `form.rules-needs-pipeline` | `rules:needs` с `pipeline` | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах |
| `form.rules-needs-project` | `rules:needs` с `project`/`ref` | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах |
| `form.stage-no` | `stage: no` | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах |
| `form.stages-no` | `stages: [build, no]` | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах |
| `form.tags-yes` | `tags: [yes]` | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах |
| `form.variables-job-array` | `variables: {A: [x]}` у джобы | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах |
| `form.variables-root-array` | `variables: {A: [x]}` в корне | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах |
| `form.workflow-exists-ref-noproject` | `ref` без `project` под `workflow:rules` | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах |
| `form.tags-nested` | `tags: [[a]]` | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах |
| `form.artifacts-codequality-map` | `reports:codequality` мэппингом | эталон снят (GitLab 18.11.9); принят в обоих режимах; мэппинг в `merged_yaml` остаётся мэппингом |
| `form.artifacts-api-fuzzing-int` | `reports:api_fuzzing: 1` | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах |
| `form.rules-needs-bridge` | `rules:needs: [{pipeline}]` без `job` | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах |
| `form.exists-nopaths` | `exists: {project, ref}` без `paths` | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах |
| `form.exists-ref-only` | `exists: {ref}` без `paths` и `project` | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах |
| `form.variables-rules-array` | `rules:variables: {A: [x]}` | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах |
| `form.variables-services-array` | `services:variables: {A: [x]}` | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах |
| `form.norm-junit-string` | зонд: `reports:junit` строкой, что сервер кладёт в `merged_yaml` | эталон снят (GitLab 18.11.9); принят в обоих режимах; в `merged_yaml` скаляр свёрнут в список |
| `form.norm-reports-default` | зонд: `reports:junit` строкой под `default:` | эталон снят (GitLab 18.11.9); принят в обоих режимах; в `merged_yaml` скаляр свёрнут в список |
| `form.norm-retry-when-string` | зонд: `retry:when` строкой | эталон снят (GitLab 18.11.9); принят в обоих режимах; в `merged_yaml` скаляр свёрнут в список |
| `form.norm-retry-exit-codes` | зонд: `retry:exit_codes` скаляром | эталон снят (GitLab 18.11.9); принят в обоих режимах; в `merged_yaml` скаляр свёрнут в список |
| `form.norm-retry-default` | зонд: `retry:when` строкой под `default:` | эталон снят (GitLab 18.11.9); принят в обоих режимах; в `merged_yaml` скаляр свёрнут в список |
| `form.norm-extends` | зонд: `reports:junit` строкой в скрытой джобе под `extends` | эталон снят (GitLab 18.11.9); принят в обоих режимах; в `merged_yaml` скаляр свёрнут в список у джобы, скрытая `.t` не тронута |
| `form.norm-junit-null` | зонд: `reports: {junit: null, dotenv: a.env}` | эталон снят (GitLab 18.11.9); принят в обоих режимах; ключ `junit: null` исчезает, `dotenv` становится списком |
| `form.norm-retry-when-null` | зонд: `retry:when: null` | эталон снят (GitLab 18.11.9); принят в обоих режимах; `when:` остаётся null |
| `form.norm-retry-exit-codes-empty` | зонд: `retry:exit_codes: []` | эталон снят (GitLab 18.11.9); принят в обоих режимах; пустой список остаётся `[]` |
| `form.norm-anchor` | зонд: якорь `&r` с `junit: a.xml` и две джобы `reports: *r` | эталон снят (GitLab 18.11.9); принят в обоих режимах; обе джобы получают `junit: [a.xml]`, скрытый `.r` остаётся скаляром |
| `form.norm-allow-failure-exit-codes` | зонд: `allow_failure: {exit_codes: 1}` | эталон снят (GitLab 18.11.9); принят в обоих режимах; скаляр свёрнут в `[1]` |
| `form.norm-release-assets` | зонд: `release` с `assets:links` | эталон снят (GitLab 18.11.9); принят в обоих режимах; в `merged_yaml` ничего видимого не меняется |
| `form.coverage-regex` | зонд: `coverage` со слэшами и спецсимволами | эталон снят (GitLab 18.11.9); принят в обоих режимах; в `merged_yaml` `coverage` остаётся строкой `/Total: \d+\.\d+%/` |
| `form.pages-publish` | зонд: `pages:publish` у джобы `pages` и у иной джобы | эталон снят (GitLab 18.11.9); принят в обоих режимах; `publish: dist` у `pages` и `pages: {publish: out}` у `site` остаются как написаны |
| `form.needs-hash-empty` | `needs: {}` | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах |
| `form.needs-hash-pipeline` | `needs: {pipeline: other/project}` | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах |
| `form.needs-hash-unknown` | `needs: {foo: bar}` | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах |
| `form.needs-hash` | `needs` хешем `{job}`, с `artifacts: false` и `null`, у джобы и бриджа; хеш остаётся хешем в `merged_yaml` | эталон снят (GitLab 18.11.9); принят в обоих режимах |
| `form.needs-int` | `needs: 5` | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах |
| `form.needs-only-empty-hash` | джоба без `script` и `trigger`, только `needs: {}` | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах |
| `form.needs-only-hash` | джоба без `script` и `trigger`, только `needs: {job: build}` | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах |
| `form.needs-only-null` | джоба без `script` и `trigger`, только `needs: null` | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах |
| `form.needs-only-string` | джоба без `script` и `trigger`, только `needs: build` | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах |
| `form.needs-only-unknown` | джоба без `script` и `trigger`, только `needs: [{foo: bar}]` | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах |
| `form.needs-string` | `needs: build` | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах |
| `form.rules-needs-hash-empty` | `rules:needs: {}` | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах |
| `form.rules-needs-hash-pipeline` | `rules:needs: {pipeline: other/project}` | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах |
| `form.rules-needs-hash-unknown` | `rules:needs: {foo: bar}` | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах |
| `form.rules-needs-hash` | то же для `rules:needs`, и хеш в правиле поверх `needs` джобы списком | эталон снят (GitLab 18.11.9); принят в обоих режимах |
| `form.rules-needs-int` | `rules:needs: 5` | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах |
| `form.rules-needs-string` | `rules:needs: build` | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах |
| `form.trigger-strategy-array` | `trigger:strategy: [mirror]` | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах |
| `form.trigger-strategy-hash` | `trigger:strategy: {a: b}` | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах |
| `form.trigger-strategy-int` | `trigger:strategy: 5` | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах |
| `form.trigger-strategy-other` | `trigger:strategy: other` | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах |
| `form.trigger-strategy` | `trigger:strategy`: `mirror`, `depend`, `null`, контроль | эталон снят (GitLab 18.11.9); принят в обоих режимах |
| `form.workflow-rules-needs-empty-hash` | `workflow:rules:needs: {}` | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах |
| `form.workflow-rules-needs-hash` | `workflow:rules:needs: {job: build}` | эталон снят (GitLab 18.11.9); принят в обоих режимах |
| `form.workflow-rules-needs-list` | `workflow:rules:needs: [build]` | эталон снят (GitLab 18.11.9); принят в обоих режимах |
| `form.workflow-rules-needs-string` | `workflow:rules:needs: build` | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах |
| `form.workflow-rules-needs-unknown` | `workflow:rules:needs: [{foo: bar}]` | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах |
| `form.workflow-rules-needs-cross-dependency` | `workflow:rules:needs: [{pipeline: "$PARENT_PIPELINE_ID", job: build}]` | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах |
| `limits.needs-zero-bridge` | `ci_needs_size_limit: 0`, бридж с одним `needs` | эталон снят (GitLab 18.11.9); отвергнут только как пайплайн (simulated) |
| `limits.needs-zero-control` | `ci_needs_size_limit: 0`: `needs: []`, без `needs` и только `{pipeline, job}`, контроль | эталон снят (GitLab 18.11.9); принят в обоих режимах |
| `limits.needs-zero` | `ci_needs_size_limit: 0`, джоба с одним `needs` | эталон снят (GitLab 18.11.9); отвергнут только как пайплайн (simulated) |

## Взаимоисключения, пределы и бриджи

Отказ сверяется по ID и тексту (`TestGlciComplainsWhereTheOracleDoes`); принятые кейсы — контроль.

| Кейс | Форма | Состояние |
|---|---|---|
| `excl.run-before-script` | `before_script` и `run` в одной джобе | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах |
| `excl.run-after-script` | `run` и `after_script` в одной джобе | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах |
| `excl.run-default-before-script` | `default:before_script` и джоба с `run`, контроль | эталон снят (GitLab 18.11.9); принят в обоих режимах |
| `limit.trigger-include-3` | `trigger:include` из трёх записей, контроль | эталон снят (GitLab 18.11.9); принят в обоих режимах |
| `limit.trigger-include-4` | `trigger:include` из четырёх записей при пределе 3 | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах |
| `limit.workflow-name-256` | `workflow:name` в 256 символов при пределе 255 | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах |
| `limit.workflow-name-255-cyrillic` | `workflow:name` в 255 кириллических символов, контроль: предел считается в символах | эталон снят (GitLab 18.11.9); принят в обоих режимах |
| `limits.yaml-depth-100` | вложенность 100 при `max_yaml_depth` 100, контроль | эталон снят (GitLab 18.11.9); принят в обоих режимах |
| `limits.yaml-depth-101` | вложенность 101 при `max_yaml_depth` 100 | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах |
| `limits.yaml-depth-alias` | глубина 101 только через цепочку из ста алиасов | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах |
| `limits.yaml-depth-reference` | `!reference` на сотом уровне: лист, а не последовательность | эталон снят (GitLab 18.11.9); принят в обоих режимах |
| `limits.yaml-depth-include` | включаемый файл глубиной 101 | эталон снят (GitLab 18.11.9); отвергнут в simulated; static не видит включаемые файлы |
| `limits.yaml-parsed-bomb` | «миллиард смеха» 6×10 меньше килобайта при `max_yaml_size_bytes` по умолчанию | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах |
| `limits.yaml-parsed-wide` | 1900 коротких скаляров, 4000 байт при `max_yaml_size_bytes` 4096 | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах |
| `limits.yaml-size-root` | корень в 4097 байт при `max_yaml_size_bytes` 4096 | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах |
| `limits.yaml-size-root-edge` | корень ровно в 4096 байт, контроль | эталон снят (GitLab 18.11.9); принят в обоих режимах |
| `limits.yaml-size-include` | включаемый файл в 4097 байт | эталон снят (GitLab 18.11.9); отвергнут в simulated; static не видит включаемые файлы |
| `limits.yaml-size-spec` | заголовок `spec:` и тело по 2500 байт: меряются порознь | эталон снят (GitLab 18.11.9); принят в simulated; static не видит включаемые файлы |
| `limits.yaml-size-spec-body` | тело включаемого файла в 4097 байт при заголовке `spec:` под пределом | эталон снят (GitLab 18.11.9); отвергнут в simulated; static не видит включаемые файлы |
| `limits.yaml-size-crlf` | 4000 байт после нормализации CRLF, 4182 сырьём: сервер меряет сырьё | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах |
| `limits.total-siblings-edge` | три соседних include по 4200 байт при `ci_max_total_yaml_size_bytes` 120 | эталон снят (GitLab 18.11.9); принят в simulated; static не видит включаемые файлы |
| `limits.total-siblings-over` | четыре соседних include по 2000 байт при пределе 120 | эталон снят (GitLab 18.11.9); отвергнут в simulated (`Total size of combined CI/CD configuration is too big`); static не видит включаемые файлы |
| `limits.total-nested` | корень `[a, b]`, `a` включает `[c, d, e]`, файлы по 2000 байт | эталон снят (GitLab 18.11.9); принят в simulated; static не видит включаемые файлы |
| `limits.total-nested-over` | корень `[a]`, `a` включает `[b, c, d, e]`, файлы по 2000 байт | эталон снят (GitLab 18.11.9); отвергнут в simulated (`Total size of combined CI/CD configuration is too big`); static не видит включаемые файлы |
| `limits.total-root-excluded` | корень 6000 байт и три include по 2000 байт | эталон снят (GitLab 18.11.9); принят в simulated; static не видит включаемые файлы |
| `limits.total-dupe` | один файл в 2000 байт, записанный четыре раза | эталон снят (GitLab 18.11.9); отвергнут в simulated (`Total size of combined CI/CD configuration is too big`); static не видит включаемые файлы |
| `limits.total-glob` | `local` с glob на четыре файла по 2000 байт | эталон снят (GitLab 18.11.9); отвергнут в simulated (`Total size of combined CI/CD configuration is too big`); static принял |
| `bridge.parallel-number` | бридж с `parallel: 2` | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах; simulated теряет `<number>` в тексте |
| `bridge.parallel-matrix` | бридж с `parallel:matrix`, контроль | эталон снят (GitLab 18.11.9); принят в обоих режимах |
| `bridge.key-image` | бридж с `image` | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах; static добавляет вторую ошибку про `trigger` |
| `bridge.when-delayed` | бридж с `when: delayed` | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах; static добавляет вторую ошибку про `trigger` |
| `bridge.default-image` | бридж при `default:image`, контроль | эталон снят (GitLab 18.11.9); принят в обоих режимах |
| `bridge.keys-all` | бридж со всеми допустимыми ключами, контроль | эталон снят (GitLab 18.11.9); принят в обоих режимах |
| `empty.workflow-rules-null` | форма пустого или null-значения | эталон снят (GitLab 18.11.9); принят в обоих режимах |
| `empty.job-rules-null` | форма пустого или null-значения | эталон снят (GitLab 18.11.9); принят в обоих режимах |
| `empty.parallel-null` | форма пустого или null-значения | эталон снят (GitLab 18.11.9); принят в обоих режимах |
| `stages.null` | форма пустого или null-значения | эталон снят (GitLab 18.11.9); принят в обоих режимах |
| `stages.nested` | форма пустого или null-значения | эталон снят (GitLab 18.11.9); принят в обоих режимах |
| `stages.nested-depth-10` | форма пустого или null-значения | эталон снят (GitLab 18.11.9); принят в обоих режимах |
| `stages.nested-repeat` | форма пустого или null-значения | эталон снят (GitLab 18.11.9); принят в обоих режимах |
| `empty.workflow-rules-empty` | форма пустого или null-значения | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах |
| `empty.job-rules-empty` | форма пустого или null-значения | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах |
| `empty.parallel-hash` | форма пустого или null-значения | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах |
| `stages.empty-implicit` | форма пустого или null-значения | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах |
| `stages.empty-pre` | форма пустого или null-значения | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах |
| `stages.nested-depth-11` | форма пустого или null-значения | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах |
| `stages.nested-number` | форма пустого или null-значения | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах |
| `empty.job-rules-null-only` | форма пустого или null-значения | эталон снят (GitLab 18.11.9); отвергнут только как пайплайн (simulated) |
| `empty.parallel-matrix` | форма пустого или null-значения | эталон снят (GitLab 18.11.9); отвергнут только как пайплайн (simulated) |
| `empty.parallel-matrix-plain` | форма пустого или null-значения | эталон снят (GitLab 18.11.9); принят в обоих режимах |
| `empty.parallel-matrix-needs` | форма пустого или null-значения | эталон снят (GitLab 18.11.9); принят в обоих режимах |
| `empty.parallel-matrix-needs-parallel` | форма пустого или null-значения | эталон снят (GitLab 18.11.9); принят в обоих режимах |
| `stages.nested-pre` | форма пустого или null-значения | эталон снят (GitLab 18.11.9); принят в обоих режимах |
| `stages.empty-post` | форма пустого или null-значения | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах |
| `empty.job-rules-empty-only` | форма пустого или null-значения | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах |
| `empty.workflow-job-rules-empty` | форма пустого или null-значения | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах |
| `warn.double-pipelines` | предупреждение сервера о двойных пайплайнах | эталон снят (GitLab 18.11.9); принят в обоих режимах |
| `warn.double-pipelines-if` | предупреждение сервера о двойных пайплайнах | эталон снят (GitLab 18.11.9); принят в обоих режимах |
| `warn.double-pipelines-job-mixed` | предупреждение сервера о двойных пайплайнах | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах |
| `warn.double-pipelines-job-refused` | предупреждение сервера о двойных пайплайнах | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах |
| `warn.double-pipelines-limit` | предупреждение сервера о двойных пайплайнах | эталон снят (GitLab 18.11.9); принят в обоих режимах |
| `warn.double-pipelines-never` | предупреждение сервера о двойных пайплайнах | эталон снят (GitLab 18.11.9); отвергнут только как пайплайн (simulated) |
| `warn.double-pipelines-nulls` | предупреждение сервера о двойных пайплайнах | эталон снят (GitLab 18.11.9); принят в обоих режимах |
| `warn.double-pipelines-order-static` | предупреждение сервера о двойных пайплайнах | эталон снят (GitLab 18.11.9); принят в обоих режимах |
| `warn.double-pipelines-order` | предупреждение сервера о двойных пайплайнах | эталон снят (GitLab 18.11.9); принят как пайплайн (simulated); static отвергает отсутствующий include |
| `warn.double-pipelines-with-error` | предупреждение сервера о двойных пайплайнах | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах |
| `warn.double-pipelines-with-schema-error` | предупреждение сервера о двойных пайплайнах | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах |
| `warn.double-pipelines-workflow-include` | предупреждение сервера о двойных пайплайнах | эталон снят (GitLab 18.11.9); принят как пайплайн (simulated); static отвергает отсутствующий include |
| `warn.double-pipelines-workflow-norules` | предупреждение сервера о двойных пайплайнах | эталон снят (GitLab 18.11.9); принят в обоих режимах |
| `warn.double-pipelines-workflow-null` | предупреждение сервера о двойных пайплайнах | эталон снят (GitLab 18.11.9); принят в обоих режимах |
| `warn.double-pipelines-workflow` | предупреждение сервера о двойных пайплайнах | эталон снят (GitLab 18.11.9); принят в обоих режимах |
| `warn.double-pipelines-include-missing` | предупреждение сервера о двойных пайплайнах | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах |
| `warn.double-pipelines-needs-bridge` | предупреждение сервера о двойных пайплайнах | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах |
| `warn.double-pipelines-case` | предупреждение сервера о двойных пайплайнах | эталон снят (GitLab 18.11.9); принят в обоих режимах |
| `warn.double-pipelines-inherit` | предупреждение сервера о двойных пайплайнах | эталон снят (GitLab 18.11.9); отвергнут в обоих режимах |

## Кейсы `include` (эталон снят)

Ответ инстанса снят на GitLab 18.11.9; руками он не пишется.

| Кейс | Вопрос | Состояние |
|---|---|---|
| `include.budget-missing` | 151 записей `local:` на несуществующий файл: тратит ли отсутствующий файл позицию `ci_max_includes` | эталон снят (GitLab 18.11.9); `Maximum of 150 nested includes are allowed!`: отсутствующий файл тратит позицию `ci_max_includes`; glci совпадает |
| `include.budget-escape` | 151 записи `local: ../escape.yml`: тратит ли путь вне репозитория позицию | эталон снят (GitLab 18.11.9); `Maximum of 150 nested includes are allowed!`: путь вне репозитория тратит позицию; glci совпадает |
| `include.budget-badext` | 151 запись `local:` с расширением `.txt`: тратит ли запись с неверным расширением позицию | эталон снят (GitLab 18.11.9); `Maximum of 150 nested includes are allowed!`: запись с неверным расширением тратит позицию; glci совпадает |
| `include.budget-filtered` | 151 запись, отсеянная `rules:`, и один настоящий файл: тратит ли отсеянная запись позицию | эталон снят (GitLab 18.11.9); конфиг валиден: запись, отсеянная `rules:`, позицию не тратит; glci совпадает |
| `include.local-dotdot-exists` | `local: <case>/sub/../b.yml` при существующем `b.yml`: разрешает ли Gitaly сегмент `..` | эталон снят (GitLab 18.11.9); ``Local file `…/sub/../b.yml` does not exist!``: Gitaly сегмент `..` не разрешает, путь печатается как написан; glci молчит (нормализует путь и находит файл) |
| `include.local-dotdot-nodir` | `local: <case>/nosuchdir/../b.yml`, каталога нет: разрешает ли Gitaly `..` через несуществующий каталог | эталон снят (GitLab 18.11.9); ``Local file `…/nosuchdir/../b.yml` does not exist!``: то же при несуществующем каталоге; glci молчит |
| `include.local-dot-segment` | `local: <case>/./b.yml`: разрешает ли Gitaly сегмент `.` | эталон снят (GitLab 18.11.9); ``Local file `…/./b.yml` does not exist!``: сегмент `.` Gitaly не разрешает; glci молчит |
| `include.glob-dotdot` | `local: <case>/a/**/../*.yml`: чистит ли сервер `..` в шаблоне глоба | эталон снят (GitLab 18.11.9); конфиг валиден, `merged_yaml` без `job-x`: сервер `..` в шаблоне глоба не чистит и ничего не находит; glci чистит шаблон и подключает совпадение, расхождение паритета |
| `inc.local-dir` | `local:` на каталог с именем `dir.yml` | эталон снят (GitLab 18.11.9); ``Local file `…/dir.yml` is empty!``: каталог отдаётся пустым блобом; glci говорит «does not exist» |
| `inc.local-root-seq` | включённый файл — корневая последовательность | эталон снят (GitLab 18.11.9); ``…/seq.yml`: Invalid configuration format``; glci говорит `cfg.schema` «is not a mapping of keys» |
| `inc.local-root-scalar` | включённый файл — корневой скаляр | эталон снят (GitLab 18.11.9); ``…/scalar.yml`: Invalid configuration format``; glci говорит `cfg.schema` «is not a mapping of keys» |
| `inc.local-date` | дата в значении включённого файла: префикс места | снято на GitLab 18.11.9; ``…/part.yml`: Tried to load unspecified class: Date``; glci говорит тот же текст, место — в Hint |
| `inc.local-time` | дата со временем во включённом файле | снято на GitLab 18.11.9; ``…/part.yml`: Tried to load unspecified class: Time``; glci говорит тот же текст, место — в Hint |
| `inc.local-date-nested` | дата во вложенном включении: чьё место в префиксе | снято на GitLab 18.11.9; ``…/deep.yml`: Tried to load unspecified class: Date``: место самого файла с датой; glci говорит тот же текст, место — в Hint |
| `inc.project-date` | дата в файле из `include:project`: место в префиксе | снято на GitLab 18.11.9; ```cases/inc.project-date/part.yml`: Tried to load unspecified class: Date``: путь без имени проекта и без ведущей `/`; glci говорит тот же текст, место — в Hint |
| `inc.remote-date` | дата в файле из `include:remote`: место в префиксе | снято на GitLab 18.11.9; ``…/remote/part.yml`: Tried to load unspecified class: Date``: место — URL; glci говорит тот же текст, место — в Hint |
| `inc.local-tag-class` | тег `!ruby/regexp` во включённом файле | снято на GitLab 18.11.9; ``…/part.yml`: Tried to load unspecified class: Regexp``; glci говорит тот же текст, место — в Hint |
| `inc.local-bad-float` | `!!float foo` во включённом файле | снято на GitLab 18.11.9; ``…/part.yml`: Invalid YAML syntax``; glci говорит тот же текст, место — в Hint |
| `inc.local-root-yes` | включённый файл — голый `yes` | снято на GitLab 18.11.9; ``…/part.yml`: Invalid configuration format`` |
| `inc.local-root-no` | включённый файл — голый `no` | снято на GitLab 18.11.9; ``Included file `…/part.yml` does not have valid YAML syntax!``: ложный корень пуст, а не «не маппинг» |
| `inc.local-sequence-key` | последовательность ключом маппинга во включённом файле | снято на GitLab 18.11.9; конфиг валиден, ключ печатается `'["a", "b"]'`; glci отказывает на разборе |
| `inc.local-tagged-key` | `!!str no:` и `!!str true` во включённом файле | снято на GitLab 18.11.9; конфиг валиден: `'no': x`, `A: 'true'`; glci совпадает |
| `include.blank-invalid-utf8` | включённый файл с невалидным UTF-8: достижима ли ветка `blank?` | эталон снят (GitLab 18.11.9); ``…/bad.yml`: Invalid configuration format``: ветка `blank?` для невалидного UTF-8 не достигается, текст тот же, что у корневой последовательности; glci говорит `cfg.schema` «is not a mapping of keys» |
| `inc.project-ext-first` | `include:project` с `file: x.txt` в несуществующем проекте: что раньше, расширение или доступ | эталон снят (GitLab 18.11.9); ``Included file `ci/x.txt` does not have YAML extension!``: расширение проверяется раньше доступа к проекту; glci совпадает |
| `inc.project-notfound` | `include:project` на несуществующий проект | эталон снят (GitLab 18.11.9); ``Project `root/nosuch-project` not found or access denied! Make sure any includes in the pipeline configuration are correctly defined.``; glci совпадает |
| `inc.project-ref-missing` | `include:project` с несуществующим `ref` | эталон снят (GitLab 18.11.9); ``Project `root/glci-oracle` reference `no-such-ref` does not exist!``; glci совпадает |
| `inc.project-file-missing` | `include:project` с отсутствующим файлом в существующем ref | эталон снят (GitLab 18.11.9); ``Project `root/glci-oracle` file `…/nosuch.yml` does not exist!``; glci совпадает |
| `include.project-dot-segment` | `file: /<case>/./included.yml` у `include:project`: нормализуется ли `./` | эталон снят (GitLab 18.11.9); ``Project `root/glci-oracle` file `…/./included.yml` does not exist!``: `./` в `file` не нормализуется; glci отказывает раньше обращения к API (сегмент `.` в пути) |
| `include.project-upper-case` | `project: Root/Glci-Oracle`: понижает ли сервер регистр пути проекта | эталон снят (GitLab 18.11.9); конфиг валиден: сервер понижает регистр пути проекта (`Root/Glci-Oracle` найден); glci совпадает |
| `inc.project-tag-file-missing` | `include:project` на тег `1.0.0` проекта-компонента с отсутствующим файлом | эталон снят (GitLab 18.11.9); ``Project `root/glci-oracle-component` file `templates/nosuch.yml` does not exist!`` на теге `1.0.0`; glci совпадает |

## Кейсы `spec:inputs` и компонентов

Ответ инстанса снят на GitLab 18.11.9; руками он не пишется. Кейсы `spec.*` — режим simulated, ошибки с префиксом файла компонента.

| Кейс | Вопрос | Состояние |
|---|---|---|
| `spec.value-regex-mismatch` | значение `include:inputs` против `regex` входа | снято на GitLab 18.11.9; `` `a` input: provided value does not match required RegEx pattern ``; glci говорит иначе |
| `spec.value-not-number` | значение `abc` у входа `type: number` | снято на GitLab 18.11.9; `` `a` input: provided value is not a number ``; glci говорит иначе |
| `spec.value-number-string-5` | строка `"5"` у входа `type: number` | снято на GitLab 18.11.9; `valid: true`, `echo 5`: строка с числом принимается; glci совпадает |
| `spec.value-not-boolean` | значение `maybe` у входа `type: boolean` | снято на GitLab 18.11.9; `` `a` input: provided value is not a boolean ``; glci говорит иначе |
| `spec.value-boolean-string-true` | строка `"true"` у входа `type: boolean` | снято на GitLab 18.11.9; `valid: true`, `echo true`: строка принимается; glci совпадает |
| `spec.value-type-options-regex` | `default`, значение, `options` и `regex` у одного входа: порядок ошибок | снято на GitLab 18.11.9; три ошибки подряд: `default` против `regex`, значение вне `options`, значение против `regex`; glci добавляет свои диагностики |
| `spec.value-number-options-the` | значение вне `options` у `type: number`: артикль в тексте | снято на GitLab 18.11.9; `` `a` input: `3` cannot be used because it is not in the list of the allowed options `` (у `number` «the allowed»); glci совпадает по тексту |
| `spec.value-required-missing` | вход без `default`, значение не передано | снято на GitLab 18.11.9; `` `a` input: required value has not been provided ``; glci говорит иначе |
| `spec.value-empty-string-rules` | пустая строка значения у входа с `rules` | снято на GitLab 18.11.9; `valid: true`, `echo dflt`: пустая строка не считается переданным значением; glci совпадает |
| `spec.value-four-errors` | четыре неверных значения: сколько ошибок называет сервер | снято на GitLab 18.11.9; первые три (`first(3)`): `a`, `b`, `c`; glci называет все и по две диагностики на значение |
| `spec.value-unknown-arguments` | `include:inputs` с именами, которых нет в `spec` | снято на GitLab 18.11.9; `unknown input arguments: p, q`; glci совпадает по тексту |
| `spec.value-21-inputs` | 21 вход в `include:inputs` | снято на GitLab 18.11.9; `valid: true`: лимит 20 живёт на `POST /pipeline`, не на `include:inputs`; glci совпадает |
| `spec.dotted-name` | имя входа с точкой: `a.b` и `inputs.a.b` | снято на GitLab 18.11.9; ``unknown interpolation provided: `a` in `inputs.a.b` ``: адресуется `a`; glci совпадает |
| `spec.dotted-access-non-hash` | `inputs.a.b` при `a`, заданном строкой | снято на GitLab 18.11.9; ``unknown interpolation provided: `b` in `inputs.a.b` ``; glci совпадает |
| `spec.rule-forward-reference` | правило входа `a` читает вход `b`, объявленный ниже | снято на GitLab 18.11.9; `valid: true`, `echo q`: ссылка вперёд не ошибка, правило нижнего входа не видит; glci совпадает |
| `spec.rule-self-reference` | правило входа читает сам этот вход | снято на GitLab 18.11.9; `valid: true`, `echo q`: цикла сервер не видит; glci отвечает `cfg.spec` |
| `spec.rule-dollar-inputs-first` | `if: $inputs` в правиле первого входа: что лежит в хеше | снято на GitLab 18.11.9; `valid: true`, `echo falsy`: хеш пуст и ложен; glci совпадает |
| `spec.rule-dollar-inputs-passed` | `if: $inputs` при переданном значении позднего входа | снято на GitLab 18.11.9; `valid: true`, `echo truthy`; glci совпадает |
| `spec.rule-dollar-inputs-after-default` | `if: $inputs` после входа с `default` | снято на GitLab 18.11.9; `valid: true`, `echo truthy`; glci совпадает |
| `include.component-host-upper` | адрес компонента с хостом в верхнем регистре | снято на GitLab 18.11.9; ``Component 'LOCALHOST:8929/…/hello@1.0.0' - the component path is not supported``; glci совпадает |
| `include.component-path-upper` | путь проекта компонента в верхнем регистре | снято на GitLab 18.11.9; `valid: true`, подключён `echo hello`: путь регистр не различает; glci совпадает |
| `include.component-empty-ref` | `hello@` с пустой версией | снято на GitLab 18.11.9; ``Component '…/hello@' - content not found``; glci совпадает |
| `include.component-empty-body` | пустой файл компонента | снято на GitLab 18.11.9; ``Gitlab::Ci::Config::External::Processor::IncludeError``: сообщения нет, виден класс; glci говорит `content not found` |
| `include.component-missing-project` | компонент несуществующего проекта | снято на GitLab 18.11.9; ``Component '…/glci-oracle-no-such-project/hello@1.0.0' - content not found``; glci говорит про проект |
| `include.component-missing-name` | компонент с именем, которого нет в проекте | снято на GitLab 18.11.9; ``Component '…/nothing@1.0.0' - content not found``; glci совпадает |
| `include.component-missing-ref` | компонент с версией, которой нет | снято на GitLab 18.11.9; ``Component '…/hello@9.9.9' - content not found``; glci совпадает |
| `include.component-latest-non-catalog` | `@~latest` у проекта вне каталога | снято на GitLab 18.11.9; ``… The ~latest version reference is not supported for non-catalog resources. Use a tag, branch, or commit SHA instead.``; glci молчит |
| `include.component-partial-semver` | `@1` у проекта вне каталога | снято на GitLab 18.11.9; ``… The partial semantic version reference is not supported for non-catalog resources. Use a tag, branch, or commit SHA instead.``; glci молчит |
| `include.component-spec-include` | `spec:include` в теле компонента | снято на GitLab 18.11.9; ``Component `…/hello@1.0.0` cannot use `spec:include`. This keyword is not supported in components``; glci молчит |
| `include.component-inputs-nospec` | `inputs:` у компонента без `spec:` | снято на GitLab 18.11.9; ``…: Given inputs not defined in the `spec` section of the included configuration file``; glci совпадает |
| `include.component-flat-and-nested` | `templates/x.yml` и `templates/x/template.yml` в одном проекте | снято на GitLab 18.11.9; `valid: true`, победил плоский файл; glci совпадает |
| `include.component-not-mapping` | тело компонента — последовательность | снято на GitLab 18.11.9; ``…: Invalid configuration format``; glci совпадает |
| `include.component-tag-and-branch` | тег `v1` и ветка `v1` с разным содержимым | снято на GitLab 18.11.9; `valid: true`, подключён файл тега (`echo from-tag`): тег побеждает ветку, `api-answers.json` фиксирует ответы `files/raw`; glci совпадает |
| `include.component-realworld-1` | потребитель `fixtures/consumer-1.yml` настоящего компонента `build-and-deploy` | снято на GitLab 18.11.9; `valid: true`, `merged_yaml` 1323 байта; glci совпадает |
| `include.component-realworld-2` | потребитель `fixtures/consumer-2.yml` того же компонента | снято на GitLab 18.11.9; `valid: true`, `merged_yaml` 1324 байта; glci совпадает |
| `include.component-realworld-verbatim` | потребитель без правок: адрес `mygroup/myproject/build-and-deploy@latest` | снято на GitLab 18.11.9; ``Component 'mygroup/myproject/build-and-deploy@latest' - the component path is not supported``; glci совпадает |

## Как добавить кейс

1. Завести `testdata/resolve/<case>/input/` и тот же каталог в ветке `oracle` служебного проекта
   (`/cases/<case>/…`), одним коммитом.
2. Прогнать `task oracle` (или `go run ./tools/oracle -case <case>`) — он положит рядом
   `expected.yml`, `oracle.json` и, если ответ содержал `errors[]` **или** `warnings[]`,
   `oracle-errors.json`.
3. Ничего в снятых файлах не править. Не устраивает результат — правится `input/`, оракул
   перегоняется.
4. Убедиться, что `git status` не показывает изменений окончаний строк, а подпись версии в
   `oracle.json` совпадает с версией закреплённого инстанса; иначе кейс уйдёт в `t.Skip` и не
   будет считаться в `N/M`.
5. Добавить строку в таблицу выше и снять пометку `TODO: oracle`.
