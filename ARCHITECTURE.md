# Архитектура кода glci

Документ описывает, как организован код glci: оси эволюции и точки правки, слои и направление
зависимостей, порты, модель ошибок, реестры-таблицы, зависимости с ценой ухода. Здесь —
контракты между пакетами, точки расширения и правила, механически проверяемые тестами и
линтером. Ссылки вида `§5.3` ведут в разделы этого документа.

Язык документа — русский. **Весь код, комментарии, сообщения об ошибках и имена — английские**.

---

## 1. Задача архитектуры

GitLab CI/CD — движущаяся цель. За жизнь инструмента гарантированно произойдёт:

| Класс изменения | Частота | Примеры из уже известного |
|---|---|---|
| новый ключ джобы или верхнего уровня | каждый релиз GitLab | `run:` (17.4), `manual_confirmation` (17.0), `identity`, `pages:` как ключ |
| новая допустимая форма существующего ключа | часто | `cache:` объект → список, `pull_policy` скаляр → список, `image:docker:` |
| новая форма/опция `include` | реже | `include:component`, `inputs:`, `rules:` у include |
| новый оператор или литерал в `rules:if` | редко, но ломает лексер | унарный `!` (18.11) |
| новая predefined-переменная / новый `CI_PIPELINE_SOURCE` | каждый релиз | `CI_MERGE_REQUEST_*`, новые источники пайплайна |
| новая функция интерполяции `$[[ ]]` | редко | `posix_escape`, `split` |
| новый лимит инстанса | редко | `ci_max_includes`, `ci_needs_size_limit` |
| **смена семантики без смены синтаксиса** | редко, но дорого | поведение `!~` с не-regex правой частью, `allow_failure` при `when: manual` |

Из этого следует единственное архитектурное требование, которому подчинено всё остальное:

> **У каждого класса изменения должна быть ровно одна точка правки и ровно один тест,
> краснеющий при её пропуске.**

Всё, что выглядит как «добавить ключ → поправить парсер, модель, валидатор, дампер, TUI и
JSON» — считается архитектурным дефектом и правится до того, как ключей станет много.

### 1.1 Как это достигается — четыре приёма

1. **Данные вместо кода.** Словарь ключей, таблица фич, реестр проверок, таблица predefined,
   таблица операторов — это таблицы с полем `since`, а не `switch` по строкам.
2. **Реестры вместо ветвлений.** Загрузчики include, executor'ы, форматтеры вывода, фазы
   резолвера регистрируются в одном месте сборки графа (`internal/app`), а не через `init()`
   и не через `switch` внутри логики.
3. **Версия — сквозной сервис, а не константа.** Любое версионно-зависимое поведение спрашивает
   `gitlabver.Features`, и нигде больше нет сравнения версий.
4. **Границы кода = границы тестов.** Слои принуждаются `depguard`; словарь
   ключей — тестом покрытия реальными конфигами; реестр проверок — тестом полноты.

### 1.2 Чего архитектура сознательно не делает

| Отвергнуто | Почему |
|---|---|
| плагины (Go plugin / WASM / Lua) | расширяют не то: GitLab меняет **словарь**, а не алгоритм. Плагины дают ABI, кросс-компиляцию и дыру в модели доверия ради задачи, которая решается строкой в таблице |
| DI-фреймворк (wire/fx/dig) | граф зависимостей — один файл сборки на ~200 строк; фреймворк меняет явный вызов на неявный без выигрыша |
| рефлексивный маппинг YAML→структуры как способ валидации | строгость не наследуется в кастомные `UnmarshalYAML`, ошибка приходит без позиции. Валидация идёт **по дереву**, типизация — отдельный шаг |
| «универсальный» слой абстракции над CI-системами (GitHub Actions и т.п.) | не-цель. Абстракция ради второго бэкенда, которого не будет, удорожает каждое изменение первого |
| глобальное состояние, `init()`-регистрация, синглтоны | ломает параллельные тесты и матрицу профилей, где в одном процессе живут несколько резолвов |

---

## 2. Оси эволюции: где что править

Главная таблица документа. Столбец «тест» — то, что становится красным, если правку забыли.

| Изменение в GitLab | Точка правки | Тест, который краснеет |
|---|---|---|
| новый ключ джобы, семантика не нужна | одна запись в словаре ключей (`state: accepted`, `since: X.Y`) | тест на реальных конфигах: ключ не должен быть `unknown` |
| новый ключ, семантика нужна | запись словаря (`supported`) + поле в `model.Job` + ветка в `typed.go` | golden-кейс резолва + тест «поле модели покрыто словарём» |
| новая форма существующего ключа | `Form` в записи словаря + `UnmarshalYAML` полиморфного типа | табличный тест форм в `schema` |
| новая форма `include` | новый `include.Fetcher` + регистрация в `app` | golden-кейс + тест реестра форм на полноту |
| новый оператор `rules:if` | лексема в таблице лексем + узел AST + запись фичи с `since` | `testdata/rules/cases.yaml` + тест «оператор за гейтом версии» |
| новая predefined-переменная | строка в таблице `vars/predefined` + столбец в матрице присутствия | `testdata/presence/<source>.json`, снимается с инстанса GitLab |
| новый `CI_PIPELINE_SOURCE` | значение в `profile` + столбец матрицы присутствия | тест полноты источников |
| новая функция `$[[ ]]` | запись в таблице функций интерполяции + `since` | golden-кейс `spec:inputs` |
| новый лимит инстанса | поле в `gitlabver.Limits` + дефолт, подписанный версией | тест «дефолт лимита имеет источник: инстанс или док» |
| новая проверка | запись в реестре `check` + функция `Run` | тест полноты реестра, тест уникальности ID |
| изменение семантики на существующем синтаксисе | golden-кейс **до** правки кода | тест паритета: расхождение числом |
| новая целевая версия GitLab | `since`/`deprecated_in` в затронутых записях | тест «severity и множество ID не зависят от версии» |
| дочерний пайплайн `trigger:include`, рекурсия резолва | `internal/app/downstream.go` (хук на `PhaseGraph`/`PhaseTyped`, без новых фаз) | сквозной `Lint`-тест дочернего конфига, `internal/check/jobs_downstream_test.go` |
| новый рантайм исполнения | реализация `exec.Executor` + регистрация | контрактный тест executor'а (общий для всех реализаций; `internal/exec/exectest.Contract`) |

Если предполагаемое изменение не ложится ни в одну строку — это сигнал к отдельному архитектурному решению,
а не раскидать `if` по фазам.

---

## 3. Слои и направление зависимостей

```
                    cmd/glci  ──────────────────────────────┐
                        │                                   │
                   internal/cli        (cobra, флаги, коды возврата)
                        │
                   internal/app        ЕДИНСТВЕННОЕ место сборки графа объектов
                        │
        ┌───────────────┼───────────────┬──────────────┬─────────────┐
        ▼               ▼               ▼              ▼             ▼
     check/          resolve/*       profile/        exec/*        tui/
   (зависит от всех) │                  │              │             │
        │            ▼                  │              ▼             │
        │      schema, rules,           │        transfer/, docker/  │
        │      vars, graph, model       │                            │
        └────────────┬──────────────────┴──────────────┬─────────────┘
                     ▼                                 ▼
              yamlutil, provenance
                     ▼
              errs, gitlabver, fsguard, model
                     ▼
              стандартная библиотека + ≤ 10 внешних модулей
```

Базовый слой распался на два этажа. Нижний — `errs`, `gitlabver`, `fsguard`, `model` — не
импортирует из `internal/` ничего. Верхний — `yamlutil` и `provenance` — стоит на нижнем и
только на нём: `yamlutil` складывает диагностику в `errs.List` и называет `model.Origin` в
сигнатурах мутаторов, `provenance` записывает `model.Position`. Альтернатива — дублировать
`errs.List` и позицию внутри `yamlutil` — заменяет одну зависимость двумя копиями, которые
расходятся молча.

Этажа ровно два, и третьего быть не должно: список разрешённых импортов в `.golangci.yml`
такой же сигнал, как список исключений в `report/canon.go`. Появился повод пустить
`yamlutil` ещё куда-то — это переезд границы, а не послабление.

Правила, проверяемые механически:

| Правило | Как проверяется |
|---|---|
| YAML-библиотеку импортирует **только** `internal/yamlutil` | `depguard` `yaml-only-in-yamlutil` |
| `bmatcuk/doublestar/v4` импортирует **только** `internal/fsguard`, и только ради `ArtifactGlob`/`ArtifactMatch` | `depguard` `doublestar-only-in-fsguard` |
| нижний базовый этаж (`errs`, `gitlabver`, `fsguard`, `model`) не импортирует `internal/*` | `depguard` `base-layer-sees-stdlib-only`: запрет `github.com/kiril/glci/internal` внутри этих пакетов |
| `yamlutil` из `internal/*` видит только `errs` и `model` | `depguard` `yamlutil-allowed-internal`: allow-список из двух пакетов, запрет на остальной `internal` |
| `fixtures` из `internal/*` видит только `config`, `errs` и `fsguard` | `depguard` `fixtures-allowed-internal`: allow-список из трёх пакетов, запрет на остальной `internal` |
| `transfer` (упаковка артефактов и кэша) из `internal/*` видит только `errs`, `fsguard` и `model` | `depguard` `transfer-allowed-internal`: allow-список из трёх пакетов, запрет на остальной `internal` |
| `baseline` из `internal/*` видит только `model`: доменный пакет на этаже `graph` — снимок состава, формат эталона, сравнение; файл и поток событий остаются в `app` | `depguard` `baseline-allowed-internal`: allow-список из одного пакета, запрет на остальной `internal` |
| `provenance` из `internal/*` видит только `model` | `depguard` `provenance-allowed-internal`: allow-список из одного пакета, запрет на остальной `internal` |
| `resolve/*` не знает про Docker, HTTP-клиент берёт интерфейсом | `depguard` `resolve-knows-no-runtime`: запрет `internal/exec/...`, `net/http` вне адаптера |
| `exec/*` не знает про YAML | `depguard` `exec-knows-no-yaml`: запрет `yamlutil`, `schema` |
| `tui/*` не знает ни про то, ни про другое: получает модели и канал событий | `depguard` `tui-receives-models-only`: allow-список `model`, `report`, `check` (типы — сужение до типов держит ревью), `profile`, `events` (поток), `testfs` (тестовый помощник), запрет на остальной `internal`, `net/http`, `os/exec` |
| TUI-стек (`charm.land/*`, §12.1) импортирует **только** `internal/tui` | `depguard` `charm-only-in-tui`: запрет `charm.land` и `github.com/charmbracelet/colorprofile` вне `internal/tui/**` |
| Docker SDK (`github.com/moby/moby`) импортирует **только** `internal/exec/docker` (§10) | `depguard` `docker-sdk-only-in-exec-docker`: запрет `github.com/moby/moby`, `github.com/docker/docker` и `github.com/containerd/errdefs` (таксономия ошибок SDK) вне `internal/exec/docker/**`; build-тег `docker` на файлах адаптера правило не проверяет — это ревью (без тега — подпакеты `pathmap`, `registryauth` и `aliases.go`) |
| `internal/events` — порт: несёт поток и ничего в нём не производит | `depguard` `events-is-a-port`: запрет `internal/*` внутри `internal/events` |
| `internal/secrets` — stdlib, `golang.org/x/*` и `internal/yamlutil` (формат `secrets.enc`); прочее из `internal/*` — нет | `depguard` `secrets-sees-yamlutil-only`: allow-список из одного пакета, запрет на остальной `github.com/kiril/glci/internal` внутри `internal/secrets` |
| `internal/cli` не ходит в резолв, исполнение и проверки напрямую — только через `internal/app` | `depguard` `cli-goes-through-app`: запрет `resolve`, `exec`, `check`, `parser`, `schema`, `yamlutil` внутри `internal/cli`; чистый `internal/graph` (импортирует только `model`) `cli` вправе импортировать для рендера графа — `graph.WriteDOT`/`WriteMermaid`, правило не меняется |
| от `check/*` не зависит никто | ревью |
| `cmd/glci` не содержит ничего, кроме вызова `cli.Execute` | тест по списку импортов пакета `main` в `internal/cli` |
| никаких `init()` с побочными эффектами и глобальных переменных состояния | `gochecknoinits`, `gochecknoglobals` в golangci-lint |
| тестовые зависимости (`go-cmp`) и тестовые помощники `internal/testfs`, `internal/testnet` не попадают в бинарь (§12.1) | `depguard` `test-deps-stay-in-tests`; `testfs` вместо `t.TempDir` — ревью |
| единственная дверь к путям из YAML — `fsguard.ResolveInRepo` | `depguard`: `os.Open`/`os.ReadFile`/`filepath.Abs` запрещены везде, кроме `fsguard`, `config` и `parser` (последний — дверь с диска: читает путь, но не решает, какой) |
| единственная дверь во внешний мир для проверок — `Env.Resource` | `depguard` `check-has-one-door-outside`: запрет `net/http`, `os/exec` внутри `check/*` |
| сеть из `internal/check` — только через `Env.Resource`/`Env.Dialer` | `forbidigo` `check-reaches-network-through-env`: `internal/check` (и его тесты) не вызывает `net.Dial*`/`Listen*`/`Lookup*`/`Resolve*Addr`, не строит `net.Dialer`/`net.Resolver`, не трогает `net.DefaultResolver`; пакет `net` разрешён `depguard` ради типа `net.Conn` в порте `Dialer` |
| адаптер `net/http` строит только `internal/app`; прочие пакеты берут порт | `depguard` `network-only-through-app`: запрет `net/http` в `**/internal/**` кроме `internal/app` и тестов |
| `net/http/httptest` — только в тестах | `depguard` `network-test-server-stays-in-tests`: запрет вне `$test`; отдельно от предыдущего, потому что `pkg` в `depguard` — префикс |

**Пакеты, добавляемые к дереву пакетов** (обосновываются здесь):

| Пакет | Зачем | Почему не влез в существующий |
|---|---|---|
| `internal/errs` | `List`, `Error{Code,Msg,Pos,Hint}`, агрегация | ошибки нужны всем слоям, включая `model`; вниз по графу их девать некуда |
| `internal/app` | сборка графа: реестры, порты, порядок фаз | иначе провода расползаются по `cli` и по `check`, а тесты вынуждены поднимать cobra |
| `internal/events` | `Sink`, типы событий, NDJSON-writer | `report/` форматирует **итог**, а поток событий нужен во время работы и потребляется TUI |
| `internal/ports` (только интерфейсы) | `Clock`, `HTTP`, `Runtime`, `Git`, `Terminal` | интерфейсы, объявленные потребителем, иначе дублируются в четырёх пакетах |

Схема выше — целевая, а не снимок дерева. Из четырёх пакетов таблицы существуют `internal/errs`,
а с первым вертикальным срезом (`glci lint`) — `internal/app` и `internal/events`: собирать
стало что (Ф1 → Ф2 → Ф3a → Ф3d → Ф4 → Ф8) и чем обмениваться тоже (поток событий).
`internal/ports` заводится, когда у портов появится второй потребитель. Правило
`cli-goes-through-app` перестало работать на опережение и работает по
факту: `internal/cli` зависит от cobra с pflag, `internal/app`, `internal/events`,
`internal/report`, `internal/errs` и стандартной библиотеки — и ни от одного пакета резолвера.

---

## 4. Ядро эволюции: данные вместо кода

### 4.1 Словарь ключей (`internal/schema`)

Центральный артефакт расширяемости. Одна запись — один ключ GitLab:

```go
// internal/schema/keys.go      типы и API, пишутся руками
// internal/schema/keys_gen.go  только данные: go:generate из keys.yaml, руками не правится
type Key struct {
    Path         string      // "job.artifacts.reports.junit", "top.workflow.rules"
    State        State       // Supported | Accepted; unknown — это отсутствие записи
    Forms        Form        // FormScalar | FormSeq | FormMap (битовая маска)
    Since        Version     // "17.4"  — гейт §4.2
    DeprecatedIn Version     // нулевая версия, если границы нет
    RemovedIn    Version
    Children     []*Key      // вложенная схема
    Values       []string    // закрытый список значений, если он закрыт (when, pull_policy)
    ValueText    ValueText   // стиль серверного текста промаха: one_of/pull_policy/unknown_value
    Doc          string      // одна строка в помощь сообщению об ошибке
    Note         string      // откуда взято число или почему ключ accepted
}
```

Расхождения с первой редакцией этого блока названы, а не подогнаны молча. `State` держит **два**
значения, а не три: `unknown` — отсутствие записи, его нельзя записать в `keys.yaml`, и нулевое
`State` не значит `supported`, а отвергается генератором (ниже об этом же). `Note`
перестал быть только пояснением к `accepted` и несёт **провенанс числа**: `since` без источника
отвергают генератор и тест, потому что число, взятое по памяти, — ровно та ошибка, которую гейт
версий и запрещает. Состав полей в остальном совпадает с кодом.

Свойства, которые делают словарь дешёвым в сопровождении:

- **Источник истины — данные, а не Go.** `internal/schema/keys.yaml` → `tools/schemagen`
  (`go:generate`) → `keys_gen.go`; типы и API остаются в `keys.go`, написанном руками. Диффы
  правок читаемы, добавление ключа не требует навыков Go, генератор проставляет индексы для
  быстрого поиска по пути. Расхождение между `keys.yaml` и `keys_gen.go` ловит тест,
  перегенерирующий словарь и сравнивающий результат байт в байт.
- **`since` есть у каждой записи с первого дня.** Дописать поле в словарь на 300 ключей позже —
  это переписать словарь.
- **Три состояния**: `supported` / `accepted` / отсутствие в словаре = `unknown`.
  Новый ключ GitLab по умолчанию заводится как `accepted` — инструмент перестаёт врать в тот же
  день, семантика добавляется когда дойдут руки. В типе их поэтому два: третье состояние
  невыразимо по построению, о нём отвечает `Lookup`.
- **Версии словарь хранит, но не сравнивает.** `Key.Gate()` отдаёт границы в `gitlabver`, и
  вердикт формулирует он же (§4.2). Иначе сравнение версий заводится во втором пакете, чего
  `depguard` по импорту `semver` уже не видит.
- **Валидация — обход дерева**, не декодер. Один проход даёт полный список нарушений
  с позициями; `KnownFields` не используется нигде. Достижимость записи — тоже обход: ключ,
  найденный по пути, но не подвешенный к родителю, для валидатора не существует.
- **Тест покрытия реальными конфигами**: все ключи, встреченные в реальных конфигах, должны
  быть в словаре. Красный тест = вышел новый GitLab.

### 4.2 Фичегейт (`internal/gitlabver`)

```go
type Feature int

const (
    FeatUnaryNot Feature = iota   // rules:if "!" — 18.11
    FeatInputsArray               // spec:inputs type: array — 16.11
    FeatRulesNeeds                // 16.2 (16.0 за флагом)
    FeatIncludeComponent          // 16.3 (16.0 за флагом)
    FeatComponentLatest           // ~latest — 16.11
    FeatManualConfirmation        // 17.0
    FeatInterpPosixEscape         // 18.6
    FeatInterpSplit               // 19.2, в том же релизе снят ci_interpolation_split_function
    FeatRunKeyword                // run: — 17.4
    FeatNeedsSameStage            // needs: на джобу той же стадии — 14.2
    // ...
)

type Target struct {
    Version Version
    Limits  Limits          // дефолты сняты с инстанса, override из gitlab.limits
    Source  TargetSource    // Unset | Flag | Config | CIServerVersion | LatestKnown
}

func (t Target) Supports(f Feature) bool
func (t Target) Since(f Feature) Version         // для текста ошибки
func (t Target) MatrixLimit() int                // константа кода GitLab, не ключ gitlab.limits
```

Правила:

- **Ни один пакет, кроме `gitlabver`, не сравнивает версии.** `depguard` на импорт
  `semver` вне пакета. Иначе версионные ветки расползаются и «поддержку 16.x» нельзя
  ни проверить, ни снять.
- Сообщение об ошибке формулируется гейтом единообразно:
  `run: is available since GitLab 17.4, target version is 16.11` — а не «unknown key».
- **Лимиты — не константы**. В коде — только дефолты, подписанные версией инстанса;
  действующие берутся из `gitlab.limits`. Тест: у каждого дефолта есть указанный источник.
- **Фича без установленного `since` не гейтит**: нулевая версия — «границы нет», а не
  «самая старая», и `Supports` отвечает `true`. Угаданная граница отвергает рабочий конфиг.
  У всех десяти фич таблицы числа сейчас стоят, и каждое названо вместе с источником; правило
  живо для тех, что появятся дальше, и для записи словаря с пустым `since`. Обратное правило
  тоже: **отказ без версионной границы строкой таблицы не становится** — ссылка `needs` вперёд
  по стадиям отвергается на всех релизах, гейтить нечего, и ответ лёг в константную severity
  `cfg.needs`, а не в `Since`.
  `since` фичи за флагом — релиз, в котором флаг снят.
- `SeverityAt(version gitlabver.Version)` у проверок существует с самого начала в вырожденном виде:
  множество ID и severity **не** зависят от версии, но точка расширения
  зарезервирована и покрыта тестом. Аргумент типизирован именно поэтому — иначе сравнение
  версий началось бы с разбора строки за пределами этого пакета.

### 4.3 Реестр проверок (`internal/check`)

Контракт проверок (`Check`, `Result`, `Fix`, `Env.Resource`) — публичный API инструмента:
ID, `Severity`, набор ID в JSON-потоке заморожены. В коде есть: реестр как данные (`ids.go`,
`types.go`, `catalog.go`), `Registry.Register`/`Build`/`Plan` и планировщик (`registry.go`,
`scheduler.go`), `Env` с `Resource`, кешем в памяти и лимитом на хост (`resource.go`,
`cache.go`).
Персистентность кеша: порт хранилища объявлен здесь, адаптер с диском — `internal/config`, сборка — `app.NewCheckEnv`, сохранение — явный метод `Env`.
Группа A (lite) есть, без `Result.Fixes`, к командам не подключена. Впереди: `Result.Fixes` и остальные группы проверок.
Группа D (`secrets.go`): `sec.perms`, `sec.missing`, `sec.weak` и открытие хранилища в `sec.store` читают `EnvOptions.Secrets` (`SecretsState`: файл, `Vault`, ошибка открытия; собирает `app`, пароль затирается `Wipe`) и порт `EnvOptions.OwnerOnly`; известный `serial` читает `app` из `.glci/secrets.serial`, `check` его не пишет.
Имя `Registry` отделяет таблицу проверок от того, кто её исполняет. Архитектурно важно:

```go
type Registry struct{ /* ordered, immutable after Build */ }

func (r *Registry) Register(c Check)          // только из internal/app
func (r *Registry) Plan(sel Selection) []Step // топосорт по DependsOn, группы A–E
```

- **Все ID проверок присутствуют с первого релиза**; нереализованные отдают
  `Skip/not_implemented`. Так набор `check_result` в JSON стабилен между версиями и
  счётчики сравнимы.
- **`Run` — чистая функция от `Env`.** Проверка не открывает сокет, не читает файл, не запускает
  процесс: всё через `Env.Resource(ctx, key, probe)`, где живут кеш, TTL, `--offline`,
  дедупликация и таймауты. Это же делает проверки тестируемыми без сети —
  подставляется фейковый `Env`.
- **`Resources()` объявляет намерение до запуска** — из него строится план («что будет
  потрогано») и оценка офлайн-пригодности.
- Планировщик: топосорт по `DependsOn`, параллельность `min(8, NumCPU)`, сетевые ≤ 4 на хост
  (лимит на хост живёт в `Env.Resource`). Блокирующий провал гасит **зависимых**, а не следующую группу. Код — файлы
  `registry.go`/`scheduler.go` в `internal/check`, не подпакет; порядок событий — порядок плана,
  не завершения; `user_skipped` зависимых не гасит.

Добавление проверки — одна запись + одна функция. Ничего в `cli`, `report`, `tui` не правится:
чек-лист, JSON и JUnit строятся обходом реестра.

### 4.4 Прочие таблицы

| Таблица | Пакет | Что даёт |
|---|---|---|
| predefined-переменные + матрица присутствия по источнику | `vars` | добавление переменной — строка; матрица снимается с инстанса GitLab в `testdata/presence/<source>.json` |
| лексемы и операторы `rules:if` | `rules` | оператор = лексема + узел + `Feature`; разбор — порт shunting-yard `parser.rb` на ~300 строк, не рекурсивный спуск |
| функции интерполяции `$[[ ]]` | `resolve/interp` | функция = запись `{name, arity, since, fn}` |
| формы `include` | `resolve/include` | форма = реализация `Fetcher` + запись реестра |
| стратегии подключения | `resolve/strategy` | подбор по `match`, порядок правил — данные; `internal/resolve/strategy.go` существует, `internal/app/includeroute.go` переводит `config.Include` в правила, `internal/app` второй раз не подбирает |
| зарезервированные имена джоб и верхнеуровневые ключи | `schema` | два списка, а не литералы в коде |

---

## 5. Резолвер

### 5.1 Конвейер

Порядок Ф1–Ф12 фиксирован и **является кодом**, а не соглашением:

```go
// internal/resolve
type Phase interface {
    ID() PhaseID                                   // Ф1..Ф12, стабильно
    Run(ctx context.Context, st *State) errs.List  // ошибки агрегируются, не возвращается первая
}

type Pipeline struct {
    phases []Phase                      // фиксированный порядок, собирается в internal/app
    hooks  []Hook                       // наблюдатели границ фаз
}

type Hook interface {
    AfterPhase(id PhaseID, st *State)   // снимок --form merged, тайминги, трассировка
}
```

`Pipeline.Run` останавливается после фазы, во время которой отменён ctx; хуки этой фазы отрабатывают.

**Форма заведена вместе с Ф7**:
`Phase`, `Pipeline`, `Hook` и `State` живут в `internal/resolve` (`pipeline.go`, `state.go`),
`resolveRun` в `internal/app` собирает конвейер из восьми фаз Ф1–Ф8 (Ф9–Ф12 — только когда `stopAfter` дальше
`PhaseTyped`; `Lint` и `Dump` стоят на Ф8; Ф9–Ф12 гоняет `app.List`) и прогоняет его, а снимок
`--form merged` берёт `internal/app.mergedSnapshot` — реализация `resolve.Hook`, выбирающая шов
по имени `resolve.PhaseReference`; `dump --form merged` там же и останавливает конвейер
(`PipelineOptions.StopAfter`), чтобы диагностика Ф8 не превращала верный снимок в код 2.
Адаптеров нет: каждая фаза —
тип с `New*Phase`, ID и `Run(ctx, *State)` в файле своей фазы (`parse.go`, `anchors.go`, `include.go`,
`extends.go`, `reference.go`, `defaults.go`, `globals.go`, `typed.go`), а `pipeline.go` держит только
`Phase`, `Hook`, `PipelineOptions`, `Pipeline`, `NewPipeline`, `Run`. Вход фазы — поля `State`;
внешнее, что `State` не принадлежит, подаёт конструктор фазы. `Parse` и `ExpandAnchors` остались
экспортированными функциями документа: Ф3 применяет их к каждому включённому файлу, Ф1/Ф2 — к
корневому. Происхождение фазы берут из `State.Prov` — конкретного `*provenance.Builder`.
Ф3 — одна фаза с именем `PhaseMerge`: 3a–3d идут одним проходом, и шва внутри неё нет.
**Инъекция краевых стадий сидит внутри `Run` фазы Ф5**, после шага references, и отдельной
фазой стать не может: хук срабатывает на границах, инъекция по ту сторону границы Ф5 не попала бы
в снимок, а у сервера она внутри `build_config`, то есть внутри точки паритета.
**Шов Ф5/Ф6 обязан остаться на прежнем месте** при любом рефакторинге — требование не устарело ни с Ф6, ни с конвейером: между хуком снимка и раздачей
дефолтов нет ничего, и незаметно встать туда нечему. В реестре `resolve.Phases()` это держит
`TestTheParityPointSeamIsBetweenReferenceAndDefaults`, а в списке, который собирает `resolveRun`, —
сам `resolve.NewPipeline`: список фаз, не образующий подпоследовательность реестра (фаза не на
своём месте, повтор, незарегистрированный ID), он собирать отказывается, и отказ возвращает
каждый прогон `lint` и `dump`.

**`rules.Base` собирает `app`**, в одном месте (`internal/app/profile.go`, `changesBase`): `Source`/`Tag` —
из синтеза predefined, а не из флагов напрямую (согласованность с Ф10); `Repo` — `gitctx.Differ`, `nil` при
`--no-git`; один `*rules.Changes` на Ф9 и Ф10.

Что это даёт:

- **Снимок для паритета берётся хуком на границе Ф5/Ф6**, а не «где-то в dump».
  Точка сравнения существует физически, её нельзя сдвинуть незаметно.
- Бюджеты меряются по фазам без правки фаз.
- `--explain` и трассировка — хуки, а не условные ветки внутри фаз.
- Новая фаза (если GitLab когда-нибудь добавит стадию обработки) — элемент слайса, а не
  переплетение вызовов.

**Фазы — чистые:** вход `*State`, выход `errs.List` и мутация состояния. Сеть — только в Ф3 и
только через `ports.HTTP`/`ports.GitLabAPI`; файловая система — только через `fsguard`.

### 5.2 Состояние и инвариантность к профилю

```go
type State struct {
    Tree     *yamlutil.Tree       // до Ф8: дерево с тегами и позициями
    Prov     *provenance.Builder  // пишется на Ф3–Ф7, читается на Ф4 (§5.3), ретрофит невозможен
    Spec     *model.Spec
    Typed    *model.Pipeline      // с Ф8; Ф9 его мутирует (переменные пайплайна и джоб)
    Workflow *model.WorkflowResult // с Ф9: Evaluated/Created, When, Decision, Variables, Name
    Jobs     []model.ResolvedJob  // засевает Ф10 (экземпляры, порядок Typed.Order), решает Ф11 (исключённые — Included=false); nil до Ф10
    Graph    *graph.Graph         // заполняет Ф12; nil до неё, при Jobs == nil и когда workflow не создал пайплайн
    IncludeReads IncludeReads     // пишет Ф3: имена переменных и признак чтения репозитория при решении о включении
    // Prof  *profile.Profile     // только Ф10–Ф12; приезжает с internal/profile и --profile/--source/--ref
    Diag     errs.List
    Warnings errs.List            // диагностики, не делающие конфиг невалидным

    File    string                // имя, под которым сообщаются позиции
    Source  []byte                // байты конфига как прочитаны; читает только Ф1
    Specs   *yamlutil.SpecHeader  // заголовок spec:, найденный Ф1; читает Ф3b
    Target  gitlabver.Target      // целевая версия и её лимиты
}
```

Второй блок — то, что `internal/app` возил между вызовами до конвейера; при общей сигнатуре фаз
всё, что переживает границу фазы, обязано быть названо полем. `Prof` в коде нет: поле, которое
нечем заполнить, пришлось бы объяснять каждому читателю.

- **Ф9 уже написана, а `Prof` — нет:** её вход (переменные конфига, `Strict`, `rules.Changes`,
  `rules.Exists`) — опции конструктора `NewWorkflowPhase`, как у Ф3. Ф9 **мутирует `Typed`**:
  доливает переменные сработавшего правила в корень и в джобы, дерева и `Prov` не трогает.
  Фаза не идемпотентна, поэтому многопрофильный прогон копирует `Typed` после Ф8: `State.Fork()`
  отдаёт глубокую копию `Typed`, написанную по типам, а не рефлексией (`resolve/forkcopy.go`, гейт `TestForkSharesNoMemoryWithTheOriginal`) (общие указатели остаются общими, `Typed.Spec == Spec`),
  `Workflow`/`Jobs`/`Graph` — `nil`, `Tree`/`Prov`/`Spec` общие — после Ф8 их никто не пишет.
- **Ф10 matrix засевает `State.Jobs`:** по `ResolvedJob` на экземпляр в порядке `Typed.Order`
  (джоба без `parallel` — один, `Instance == 0`), с развёрнутыми копиями `EffectiveNeeds` и
  `EffectiveDependencies`; `Typed` не трогает, работает и при не созданном Ф9 пайплайне. Вход —
  `NewMatrixPhase()`, без опций. Порядок Ф10 до Ф11 — как у GitLab: экземпляры существуют до
  отбора правилами; в
  `Lint`/`Dump` не подключена; её гоняет `app.List`.
- **Ф11 jobrules не мутирует `Typed`:** решает экземпляры, засеянные Ф10, результат — те же
  `State.Jobs`, фаза идемпотентна. Вход —
  опции конструктора `NewJobRulesPhase(JobRulesOptions{Variables, Changes, Exists})`; `Ref`/`Tag`/
  `Source`/`ProjectPath`/`KubernetesActive` она читает из коллекции конфига, а не из YAML. В
  `Lint`/`Dump` не подключена; её гоняет `app.List`.
- **Ф12 graph строит `State.Graph`:** алгоритм — чистый `internal/graph` (импортирует только
  `model`), фаза — `resolve/graph.go`, `PhaseGraph`. Узлы — включённые джобы, рёбра — по
  эффективным `needs` (DAG-узел) или по всем ранним стадиям (прочие); ссылку вперёд не отвергает.
  Проверки — по полному конфигу (`undefined need`, цикл) и профильные (лимит, `job.needs.excluded`);
  в `Lint`/`Dump` не подключена; её гоняет `app.List`; из `State.Jobs` и `State.Graph`
  строится событие `pipeline_resolved`.
- Ф1–Ф8 не зависят от профиля и считаются **один раз**, если резолв инвариантен. Детектор не
  разбирает `include`, а читает `State.IncludeReads`, который пишет Ф3: пересечение прочитанных
  имён с различающимися между профилями. `app.ResolveProfiles` считает Ф1–Ф8 для первого
  профиля, остальным даёт `Fork`; не инвариантен — Ф1–Ф8 на каждый профиль. Новое место, где Ф3
  читает переменную, обязано писать в `IncludeReads`. Отсюда цена матрицы ≤ 1.5 × одного `check`.
- Кеш результата Ф8 живёт по хешу конфига (`ScopeResolve`), а не по профилю.

### 5.3 Provenance пишется, а не вычисляется

Точка мутации дерева требует происхождения на уровне сигнатуры:

```go
// internal/yamlutil
func (t *Tree) Set(path Path, n Node, o model.Origin) error
func (t *Tree) Merge(path Path, src Node, o model.Origin, mode MergeMode) error
func (t *Tree) SetSequence(path Path, n Node, o model.Origin, origins []model.Origin) error
```

Забыть записать происхождение нельзя — компилятор не даст. Это и есть механическая защита
инварианта: `--explain`, вкладка Config в TUI и внятные сообщения об ошибках держатся на
том, что все шесть слияющих фаз пишут `Origin` одинаково.

`SetSequence` — вторая точка, рядом с `Set`, не замена ему: она нужна там, где список
пересобирается из элементов разного происхождения (инъекция edge-стадий) и одного `o` на
весь узел недостаточно — `origins[i]` даёт вид элементу `i`, `o` остаётся видом самого ключа.

Куда именно пишется происхождение, что означают две стороны `MergeMode` и по каким путям
ложится запись: сток объявлен
интерфейсом здесь же (`provenance.Builder` ему удовлетворяет), режимы различаются только
направлением, а запись идёт по узлам посаженного поддерева и только на то, что изменилось. Ф7 — **не**
потребитель `MergeUnder`: глобальная переменная ложится в
джобу по имени целиком, через `Set`, а рекурсивный `MergeUnder` дописал бы подключи объектной
формы.

**С Ф4 таблица двусторонняя: её ещё и читают.** Узел дерева знает строку и колонку, но не файл,
а `extends` обязан назвать файл, в котором объявлен родитель, — знание это к Ф4 уже
записано Ф3d и лежит только в таблице. Читает её фаза через **узкий интерфейс поиска, объявленный
на стороне потребителя** (`internal/resolve`), а не через `OriginSink`: `yamlutil` о чтении не
знает. Инвариант заголовка держится — чтение **цитирует записанное**, а не выводит происхождение
из формы дерева. Названная деградация: сток без поиска и промах по пути дают одно и то же —
происхождение падает на имя текущего файла, поведение объявлено и покрыто тестом.

**Тип происхождения живёт в `model`, а не в `provenance`** — иначе сигнатура недостижима:
`yamlutil` по §3 видит из `internal/` только `errs` и `model`, и требование «происхождение в
сигнатуре точки мутации» столкнулось бы с запретом импорта ровно того пакета, который его
объявляет. `model.Origin` — значение (источник + позиция), `provenance` — таблица таких
значений и всё, что с ней делают. Пакет, который хранит, зависит от пакета, который называет,
а не наоборот.

### 5.4 Детерминизм

Расхождения с GitLab невозможно локализовать, если порядок плавает:

- порядок ключей и джоб хранится явно (`Order []string` в `model.Pipeline`);
- обход `map` без сортировки в `resolve/*`, `report/*`, `graph/*` запрещён (линт-правило +
  ревью); везде либо `Order`, либо `slices.Sorted`;
- резолвер — **одна горутина**. Параллелизм есть в загрузке include (ограниченный пул) и в
  проверках, но сборка дерева последовательна: воспроизводимость дороже сотни миллисекунд.

---

## 6. Модель ошибок

```go
// internal/errs
type Error struct {
    Code string    // "cfg.spec", "inc.local" — совпадает с ID проверки
    Msg  string    // english, одна строка, без точки в конце; исключения — текст, дословно повторяющий runner или сервер GitLab
    Pos  Position  // file:line:col; обязателен для всего, что пришло из YAML
    Hint string    // что сделать; сюда же уходит "available since GitLab X.Y"
}

type List struct{ Errs []Error }
```

- **Фаза возвращает `List`, а не `error`**. Главное свойство инструмента —
  показать всё разом; стиль «return на первой ошибке» переделывается потом во всех восьми фазах,
  и это единственная причина, по которой модель ошибок заведена первой, а не позже.
- `Code` — тот же идентификатор, что у проверки. Из этого бесплатно получаются `--skip-checks`,
  `--fail-on`, поле `id` в JSON и группировка в чек-листе. **Пустой `Code` — валидное
  состояние**: диагностики загрузки `config.yml` и `local.yml` результатом проверки не
  являются и ID реестра не носят, иначе гейт доверия гасился бы `--skip-checks`.
- Отображение в коды возврата 0–6 с приоритетом `5 → 3 → 2 → 1 → 4 → 6 → 0` —
  **одна таблица в `internal/cli`**, покрытая тестом против матрицы кодов по командам. Ни одна команда не
  возвращает код напрямую.
- Паники не используются как управление потоком; recover — только на верхнем уровне команды, с
  выводом `error`-события и кода 5. Единственное исключение — планировщик проверок: он
  перехватывает панику каждой проверки (`Fail`, `check panicked: …`), чтобы одна не уничтожила
  результаты остальных.

---

## 7. Порты и адаптеры

Внешний мир входит в код через явные интерфейсы, объявленные потребителем (`internal/ports`).
Тест-дубль есть у каждого — иначе бюджет «`check` офлайн, холодный кеш < 5 с» нечем
мерить.

| Порт | Метод-ядро | Адаптер | Дубль в тестах |
|---|---|---|---|
| `FS` | `ResolveInRepo(root, path)`, `GlobInRepo(root, pattern string) ([]string, error)`, `FilesInRepo(root, dir string) ([]string, error)`, `ArtifactGlob(root, pattern string) ([]string, error)` и `ArtifactMatch(pattern, rel string) bool` — грамматика Runner, песочница общая | `internal/fsguard` | `fstest.MapFS` + фикстуры traversal |
| `HTTP` | общего порта пока нет: `include:remote` берёт порт-потребитель `resolve.Remote{Get(ctx, RemoteRequest{URL, Route}) (RemoteResponse, error)}`, `RemoteResponse{Body, Hops []RemoteHop{Scheme, Host}}` с типизированной `resolve.RemoteError{Failure, Status, Attempts, Limit, Err}`, подключается `resolve.WithRemote`; второй потребитель — `resolve.Project{Get(ctx, ProjectRequest{Project, Ref, File, Route}) (ProjectAnswer{Body, SHA}, error)}` с типизированным `ProjectFailure`, подключается `resolve.WithProject`, адаптер `internal/app/includeproject.go`; тот же порт обслуживает и `include:component` — файл компонента это `project`/`ref`/`file`, FQDN инстанса приходит опцией `resolve.WithInstanceFQDN`; третий — `resolve.Template{Get(ctx, TemplateRequest{Name, Version, Route}) ([]byte, error)}` с типизированной `TemplateError`, подключается `resolve.WithTemplate`, адаптер `internal/app/includetemplate.go`; кеш скачанных include — декоратор `internal/app/includecache.go` над тремя портами (`component` через `Project`), ставится в `includeSession.build`, резолвер о нём не знает; `Get(ctx, RemoteRequest) (Body, ETag, error)` — когда появится `ETag` | `net/http` с таймаутами: `internal/app/includehttp.go` (единственная сборка — `internal/app/lint.go`) | `httptest.Server`, фальшивый `resolve.Remote` |
| `GitLabAPI` | `File(ctx, proj, ref, path)`, `Lint(ctx, yaml)`, `Settings(ctx)`; пока объявлен потребителем в `internal/app`: `GetJSON(ctx, addr, token)` для лимитов `init`, `internal/ports` заводится при втором потребителе | REST v4 (`net/http`, `internal/app/gitlabhttp.go`) | записанные ответы, `httptest.Server` |
| `Git` | `Run(ctx, dir, args...)` (`Runner`, порт потребителя); типизированный ответ — `gitctx.Reader.Read(ctx)` (`Shallow`, `Detached`), `Reader.Changes` (dirty) и `Reader.Ignored` (`check-ignore`) для группы A; база `rules:changes` — узкий интерфейс потребителя `rules.Repo{Commit, MergeBase, Changed}`, объявленный в `internal/rules`; файлы коммита `rules:exists` — `rules.Tree{Files}` там же | `internal/gitctx.CLI` (`os/exec` вокруг `git`); `gitctx.Differ` — тот же `Runner` за `rules.Repo` и `rules.Tree`; `Differ` и `app.gitTracker` получают ctx полем при сборке, потому что `rules.Repo`, `rules.Tree` и трекер `config` ctx не принимают; `CLI` — `exec.CommandContext` с `WaitDelay` | фейковый `Runner`, считающий вызовы |
| `Runtime` | `Ping`, `ImageExists`, `Create`, `Exec`, `Copy*`; пока объявлен потребителем в `internal/check` (`check.Runtime`, поле `EnvOptions.Runtime`) с двумя методами `Ping(ctx, endpoint string) (RuntimePing, error)` и `Info(ctx, endpoint string) (RuntimeInfo, error)` — endpoint аргументом, потому что автодетект пингует кандидатов по очереди | `internal/exec/docker` (`Open`/`Ping`/`Close`; `CreateJob` → `Session` для исполнения, не подключён к `run`), проводка — `internal/app/wire_docker.go` | контрактный фейк |
| `ImageRegistry` | `Manifest`, `Login`, `RateLimit`; порт потребителя в `internal/check` (имя `Registry` занято реестром проверок); `Runtime` расширен `ImageInspect(ctx, endpoint, ref, platform) (RuntimeImage, error)` и `RuntimeInfo{OSType, Architecture}` | `internal/app/registryhttp.go`: registry v2 на `net/http`, HEAD манифеста; `ImageInspect` — `docker.Client.LocalImage` | фейк с заданными ответами |
| `StateStore` | `Load`, `Save` записей сетевых ресурсов; слияние — дело адаптера (порт потребителя в `internal/check`); необязательное расширение `RuntimeStateStore { LoadRuntime; SaveRuntime }` находится утверждением типа | `internal/config`: `state.json` под `flock`/`CreateFile`, слияние в адаптере; `StateFile.LoadRuntime`/`SaveRuntime` | in-memory |
| `Clock` | `Now`, `Since` | системные | фиксированное время (TTL кеша, `checked_at`) |
| `Terminal` | размер, TTY, VT-режим, ввод пароля; сейчас объявлены `IsTerminal`, `ReadPassword(prompt)` — порт потребителя в `internal/secrets/prompt.go` | `x/term`: `secrets.StdTerminal(ctx)` — `ReadPassword` при отмене восстанавливает режим терминала и возвращает ошибку отмены | non-TTY путь |
| `SecretStore` | `Open`, `Get`, `Set` | `internal/secrets` | in-memory |

Два решения, которые стоит зафиксировать здесь:

- **git — внешний бинарь, а не библиотека.** `env.git` и так требует git в PATH, версия
  git влияет на `merge-base`, а `go-git` добавляет крупное дерево зависимостей к бюджету бинаря
  ради воспроизведения того, что уже установлено. Цена — парсинг вывода, изолированный в
  `gitctx`.
- **Каждая сетевая операция принимает `context` и таймаут из конфига**. Отсутствие
  таймаута — ошибка ревью, а не мелочь: `check` в CI не имеет права висеть.

---

## 8. Параллелизм и отмена

| Место | Модель | Ограничение |
|---|---|---|
| резолвер Ф1–Ф12 | однопоточно | детерминизм |
| загрузка include (Ф3a) | пул воркеров | ≤ 4 сетевых на хост |
| проверки внутри группы | `errgroup` + семафор | `min(8, NumCPU)`, сетевые ≤ 4 |
| `Env.Resource` | singleflight-подобная дедупликация | одна проба на `ResourceKey` за прогон |
| исполнение джоб | планировщик по DAG: `exec.Schedule` | `--concurrency N` |
| TUI | одна горутина модели bubbletea | внешние события — через канал `events.Sink` |

Отмена: `context` протянут от `cmd` до сокета Docker. Корень — `signal.NotifyContext` на `os.Interrupt` и `SIGTERM` в `cli.Execute`; после первого сигнала обработчик снимается, второй завершает процесс обработчиком ОС. TUI своего обработчика не ставит (`tea.WithoutSignalHandler`): в raw-режиме Ctrl-C — клавиша выхода, отмена родительского ctx закрывает экран без ошибки. Экспортированная функция `app`, доходящая до резолва, проверок, сети или git, принимает `ctx` первым параметром; `context.TODO()` вне тестов нет. Адаптер за интерфейсом потребителя без ctx получает его при сборке. Ctrl-C → отмена контекста → снос
контейнеров, сетей, временных файлов ≤ 2 с. Уборка — `defer` + отдельный контекст
завершения с собственным коротким таймаутом (иначе отменённый контекст не даст удалить
контейнер).

---

## 9. Вывод: события как порт

Один поток событий, четыре потребителя. Это разрывает связь «логика → представление», из-за
которой обычно приходится править TUI при добавлении проверки.

```go
// internal/events
type Sink interface{ Emit(Event) }   // не возвращает ошибку: вывод не влияет на логику

type Event struct {
    Schema string      // "glci.v1" — в каждой строке
    Type   Type        // run_started, check_result, pipeline_resolved, job_log, ...
    TS     time.Time
    Data   any         // типизированная структура на тип события
}
```

Потребители: `events.NDJSON` (stdout/`--json PATH`, перезапись, не дозапись), `report.Plain`,
`report.Pretty`, `tui` (через канал), `report.JUnit` (агрегатор в конце).

Правила совместимости: схема версионируется; после 0.1 меняется **только добавлением
полей**; неизвестные события потребитель игнорирует; на stderr структурированного нет.
Проверяется golden-тестом на поток целиком — не по одному событию, а на весь прогон.

---

## 10. Исполнение и бюджет бинаря

Интерфейс `Session` и тип `Phase` объявлены в `internal/exec`:
`Run` и `Close`; `Executor`, `CopyIn` и `CopyOut` не объявлены: артефакты восстанавливаются на хосте, объявятся с первым потребителем в контейнере. `run` исполняет джобу через порт `app.JobRunner func(ctx, *model.ResolvedJob) error`: провал джобы оборачивает `exec.ErrJobFailed`, прочая ошибка — окружение; реальный runner под тегом `docker` — следующая фаза. Реализация над
Docker — `docker.Client.CreateJob` и `docker.Session`; общий контрактный тест — `internal/exec/exectest.Contract`. Первый
шов к рантайму — порт `check.Runtime` (§7), он позволяет писать `check` группы A и планировщик графа
до того, как появится исполнитель.

Планировщик — `exec.Schedule(ctx, g, Plan{Concurrency, Jobs, After, NoDelay}, run)`: чистый Go поверх `graph.Graph`, `RunJob` приходит снаружи; решение «запускать ли потомка» — чистая `decide` (`when.go`), единственное место правки для таблицы `when`, политики из `ResolvedJob` строит `JobPolicies`.

Docker SDK — тяжёлое дерево (otel, containerd/errdefs, go-winio). Бюджеты размера бинаря: 25 МиБ без SDK,
60 МиБ с ним. Отсюда:

```
internal/exec/docker/…               адаптер, единственный импортёр SDK; файлы за //go:build docker,
                                     кроме подпакетов pathmap и registryauth и файла aliases.go (занятость алиасов; вывод алиасов — exec.ServiceAliases, общий для run и svc.ports) — без тега, только stdlib
internal/app/wire_docker.go          //go:build docker    — адаптер порта check.Runtime над exec/docker
internal/app/wire_nodocker.go        //go:build !docker   — заглушка порта: ошибка
                                     "the container runtime is not implemented in this build"
internal/check/runtime_docker.go     //go:build docker    — const runtimeInBuild = true
internal/check/runtime_nodocker.go   //go:build !docker   — const runtimeInBuild = false
```

Тег есть и в `internal/check`, но SDK там не импортируется: константа `runtimeInBuild` задаёт
`Implemented` строки `env.runtime` в каталоге, потому что `Builder.Build` требует «`Implemented` ⇔
есть `Run`».

Релизы 0.1–0.3 собираются без тега `docker` и укладываются в 25 МиБ; 0.4+ — с тегом. Размер
меряется в собственном CI на каждый коммит, рост > 10 % за коммит роняет джобу: это
ранний сигнал, дешевле заметить на первом импорте, чем на релизе.

**Конфигураций сборки ровно две, и издания из них не делаются.** Сборка без тега `docker` — это
и есть «валидатор без исполнителя», и распространяется она образом для CI, а не вторым бинарём
с другим именем. Третий тег (например «без TUI») отвергнут замером: TUI-стек стоит 1.94 МиБ, вся
экономия такой сборки — 2.2 МиБ на бинаре, который вчетверо ниже своего бюджета, а платой были бы
третья ячейка в матрице CI, второе имя артефакта и матрица кодов возврата, ставшая функцией
издания. Дерево команд от конфигурации сборки не зависит вовсе: оно всегда одно и то же, а
различие сборок наблюдаемо только в
тексте отказа — «не в этом релизе» против «не в этой сборке».

Для Podman отдельного кода нет — тот же Docker-совместимый API, различаются endpoint и частные
случаи; частные случаи живут в одном файле `quirks.go`, а не рассыпаны по адаптеру.

---

## 11. Тестирование как часть архитектуры

| Уровень | Что | Инструмент |
|---|---|---|
| единицы | лексер/парсер `rules:if`, `vars.expand`, `fsguard`, `schema` | табличные тесты, `testdata/rules/cases.yaml` |
| golden резолва | `testdata/resolve/<case>/{input,expected.yml,oracle.json}` | сравнение канонизированных деревьев (`report/canon.go`) |
| паритет | `dump --form merged` против `merged_yaml` из `ci/lint` | **метрика числом**: `N/M кейсов, K расхождений` |
| CLI | 17 команд, флаги, коды возврата, матрица кодов по командам | табличные тесты поверх `runCLI` — дерево команд cobra в процессе |
| архитектурные инварианты | импорты, слои, полнота реестров, уникальность ID | обычные `go test` над `go/packages` у пакета-хозяина |
| TUI | снапшоты `View()` на 80/120/200 колонок, цвет закреплён `Depth` | `teatest/v2` + `x/exp/golden` в `internal/tui`, `go test ./internal/tui -update` |
| бюджеты | время резолва на `testdata/bench/big.yml` | `go test -bench`, порог в CI |

Три свойства, отличающие этот набор от обычного:

1. **Эталоны генерируются, а не пишутся руками**: их снимают через `ci/lint` закреплённого
   инстанса GitLab; эталон подписывается версией инстанса и на **другой версии инстанса** помечается
   неприменимым, а не сравнивается молча. Сверка идёт с `gitlabver.OracleInstance()`, а не с
   целевой версией: эталон снимается только на закреплённом инстансе, поэтому гейт по целевой
   версии делал неприменимым каждый эталон.
2. **Паритет печатается числом.** «Зелёный/красный» скрывает деградацию; `K расхождений` в логе
   CI показывает направление движения.
3. **Рост списка исключений в `report/canon.go` — сигнал, что точка сравнения уехала**.
   За ним следят так же, как за размером бинаря.

Отдельно: `.gitattributes` (`* text=auto eol=lf`, `testdata/** -text`) заводится **до первого
эталона**. Разработка на Windows, а проект тестирует CRLF и BOM; без этого git
нормализует golden-файлы и тесты `cfg.crlf`/`cfg.bom` врут в обе стороны.

---

## 12. Зависимости

Проверено в прокси на 2026-07-30; Go 1.26.3.

### 12.1 Принято

| Модуль | Версия | Роль | Изолирован в | Цена ухода |
|---|---|---|---|---|
| `github.com/spf13/cobra` (+`pflag`) | v1.10.2 | 17 команд, флаги, генерация completion и man **целью сборки** | `internal/cli` | средняя; альтернатив с тем же охватом нет |
| `github.com/goccy/go-yaml` | v1.19.2 | Ф1: дерево, кастомные теги, якоря, **позиции с именем файла**, поток документов | `internal/yamlutil` | 1 день, фасад тот же |
| `golang.org/x/crypto` | v0.54.0 | `argon2` (Argon2id), `chacha20poly1305.NewX` | `internal/secrets/crypto.go` | нет замены, и не нужна |
| `golang.org/x/term` | v0.45.0 | ввод мастер-пароля без эха, размер терминала, проверка терминала по writer'у команды | `secrets/prompt.go`, `tui`, `cli` | низкая |
| `golang.org/x/sys` | v0.47.0 | `windows.CreateFile`, дескрипторы безопасности, `GetNamedSecurityInfo`/`SetNamedSecurityInfo`, `GetTokenUser`: права `secrets.enc` только владельцу на Windows; `unix.Statfs` / `windows.GetDiskFreeSpaceEx`: свободное место тома (`env.disk`); `GetConsoleMode`/`SetConsoleMode`: VT-режим консоли | `internal/config/perms_windows.go`, `internal/config/freespace_*.go`, `internal/cli/vt_windows.go` (транзитивно уже через `x/term`) | средняя; сырые вызовы advapi32 через `syscall`, как `kdfmem_windows.go` |
| `golang.org/x/sync` | latest | `errgroup`, `semaphore` для планировщика проверок | `check`, `resolve/include` | тривиальная (30 строк своих) |
| `github.com/Masterminds/semver/v3` | v3.5.0 | сравнение версий GitLab и semver-тегов компонентов; **ноль зависимостей** | `internal/gitlabver` | низкая |
| `charm.land/bubbletea/v2` | v2.0.8 | TUI | `internal/tui` | высокая, но TUI и так изолирован |
| `charm.land/bubbles/v2` | v2.1.1 | list, table, viewport, textinput, spinner, help, key | `internal/tui` | — |
| `charm.land/lipgloss/v2` | v2.0.5 | стили, деградация цвета (`theme.go`) | `internal/tui` | — |
| `github.com/charmbracelet/colorprofile` | v0.4.3 | профиль цвета программы закрепляется из `Options.Depth` | `internal/tui` | — |
| `github.com/moby/moby/client` (+`moby/moby/api`, `containerd/errdefs`: классификатор ошибок клиента, `cerrdefs.IsNotFound`) | v0.6.3 / v1.57.0 | Docker/Podman API (0.4+) | `internal/exec/docker` | средняя; откат к `docker/docker/client` — один файл адаптера |
| `github.com/opencontainers/image-spec` | v1.1.1 | `specs-go/v1.Platform` для `ContainerCreateOptions.Platform` (прямой; шёл транзитивно с moby client) | `internal/exec/docker` | низкая; цена бинаря нулевая |
| образ `registry.gitlab.com/gitlab-org/gitlab-runner/gitlab-runner-helper:<arch>-v18.11.4` (не модуль: тянется из сети при любом `run` с сервисами) | v18.11.4, константа `runnerVersion` | проба готовности сервиса, `health-check` | `internal/exec/docker/healthcheck.go` | привязан к версии runner'а и к `registry.gitlab.com`, дрейф против целевой версии GitLab; при уходе — своя проба, семантика runner'а теряется |
| `github.com/google/go-cmp` | v0.7.0 | diff в тестах (**только `_test.go`**) | тесты | тривиальная |
| `github.com/charmbracelet/x/exp/teatest/v2` | v2.0.0-20261101151554-27ecf3e4d454 | снапшоты TUI на 80/120/200 колонок (**только `_test.go`**; `x/exp`, гарантий стабильности нет) | `internal/tui` (тесты) | низкая; свой харнес через `Update`/`View` уже есть |
| `github.com/charmbracelet/x/exp/golden` | v0.0.0-20251109135125-8916d276318f | golden-файлы снапшотов, флаг `-update` (**только `_test.go`**) | `internal/tui` (тесты) | низкая |

Заметки по строкам таблицы — и по одной, которой в ней больше нет:

- **goccy/go-yaml — ноль внешних зависимостей** (проверено по его `go.mod`). Это снимает
  половину возражений к замене архивированного `yaml.v3` и укладывается в бюджет бинаря. Спайк
  пройден на v1.19.2, версия в таблице — уже факт, а не намерение: решил критерий
  позиций, остальные пять дали ничью.
  Фасаду `yamlutil` спайк оставил четыре обязательства: `parser.AllowDuplicateMapKey()` при
  каждом разборе; **схлопывание дубля прямо в разборе** — наружу одно вхождение, последнее, в его
  позиции, отброшенные уходят диагностикой в `errs.List` с позициями (иначе «последний
  выигрывает» приходится соблюдать каждому `mapGet`, и потеря гарантии не роняет ни одного
  теста); срез BOM **до**
  парсинга; собственные пределы — вложенность по токенам лексера до `parser.Parse` (разбор строит путь узла конкатенацией и квадратичен по глубине) и глубина/число узлов в Ф2: от YAML-бомбы библиотека не защищает, а `deepCopy` по развёрнутому дереву не заканчивается. По числу ключей одного маппинга разбор тоже квадратичен (`parseMap` рекурсивно разбирает каждого следующего соседа); предела на это нет.
- **Glob-библиотеки для `include:local` в таблице больше нет, и решил это не размер; для артефактов она вернулась** (`doublestar/v4` v4.10.4 только в `fsguard`: Runner раскрывает `artifacts:paths` ею же). `doublestar/v4` стоял здесь
  как зависимость `fsguard` ради `**`; при реализации `GlobInRepo` выяснилось, что у GitLab
  **нет glob-матчера вообще** — шаблон переводится в регулярное выражение, — а
  значит любая glob-библиотека здесь чужой язык, и приближение к нему даёт расхождения, а не
  экономит работу. Перевод пишется свой, зависимость ушла из `go.mod` с `task tidy`. Замер размера бинаря, сделанный
  когда строка была фактом, остаётся фактом метода: 20 480 байт (20 КиБ) сверх базовой линии,
  `linux/amd64`, `-trimpath -ldflags='-s -w'`, две программы, различающиеся одним импортом:
  измерение было, и его результат не изменился от того, что зависимость
  не взяли.
- **Masterminds/semver v3.5.0 — факт, а не намерение.** Зависимость приезжает в `go.mod` вместе
  с `internal/gitlabver`, единственным местом сравнения версий (§4.2); `depguard`-правило
  `semver-only-in-gitlabver` держит её там. Цена для бинаря замерена и зависит от того, с чем
  сравнивать: библиотека тянет `regexp`, поэтому на голой базе она стоит 376 832 байта, а против
  базы, **уже** содержащей `regexp` — а он в glci неизбежен, `=~` в `rules:if` —
  прирост 81 920 байт, 0.3 % бюджета в 25 МиБ. Форму версии при этом проверяет свой код:
  `semver.NewVersion` принимает `v17` и голое `17`, то есть гейт по версии, которую никто не
  называл.
- **TUI-стек: только v2-линейка целиком, и путь модуля — `charm.land`, а не `github.com`.**
  `bubbles v1.0.0` тянет `bubbletea v1.3.10` и `lipgloss v1.1.0` — смешение мажоров не
  собирается. Берём `bubbletea/v2` + `bubbles/v2` + `lipgloss/v2`, обновляем тройку одним
  коммитом. Путь важен отдельно: у всех трёх `go.mod` объявляет модуль как `charm.land/…/v2`,
  поэтому требование по прежнему пути `github.com/charmbracelet/…/v2` не резолвится **ни на
  одной** версии v2 — `go get` падает с `module declares its path as`. Цена для бинаря замерена
  тем же способом, что у соседних строк: **+2 031 616 байт (1.94 МиБ) и +31 модуль** над базой
  из cobra + `goccy/go-yaml` + `doublestar` + `semver` — базой того дня, в которой `doublestar`
  ещё был; число описывает разницу и от его ухода не меняется. Это самое тяжёлое
  дерево после Docker SDK и второй по величине вклад в бинарь; отдельного издания без него не
  заводится.
- **Криптография хранилища секретов стоит немного.** `x/crypto` (`argon2`,
  `chacha20poly1305.NewX`) вместе с `x/term` — **+294 912 байт (0.28 МиБ) и +5 модулей** над той
  же базой, замер там же. Число нужно не ради выбора — замены нет и не требуется, — а
  чтобы вопрос «а если собрать без секретов» закрывался числом, а не рассуждением.
- **Docker SDK: выбор закрыт замером.** Кандидатов было два: `docker/docker` —
  `+incompatible` (нет семантического версионирования модуля) и `moby/moby/client v0.5.1` —
  новый вынесенный модуль с нормальной версией, но молодой; оба тянут otel-трассировку. Замер
  дал 7.32 против 7.13 МиБ, то есть размер не решал — решил модульный граф, и взят
  `moby/moby/client`. Тонкий
  HTTP-клиент к Docker API отвергнут: он экономит меньше мегабайта, потому что `net/http` тянет
  любой адаптер. Интерфейс `Executor` от выбора не зависит, поэтому откат стоит один файл.
- **`docker/cli` ради auth отвергнут.** Разбор `~/.docker/config.json` и вызов credential helper'а  портированы из runner'а на стандартной библиотеке (`internal/exec/docker/registryauth`): модуль  `docker/cli` дорог по размеру бинаря и уходу.

### 12.2 Отвергнуто

| Кандидат | Почему нет |
|---|---|
| `expr-lang`, `google/cel-go` | семантика `rules:if` своя — все операнды строки, есть литерал regex, нет числового литерала, набор операторов версионно подвижен. Своя грамматика — ~300 строк и точный контроль ошибок |
| `dlclark/regexp2`, `go-re2` | `=~` у GitLab — RE2, совпадает со стандартным `regexp` один в один. Редкая удача, портировать движок не нужно |
| `go-git/go-git` | крупное дерево ради того, что уже есть в PATH и проверяется `env.git`; версия git влияет на `merge-base` |
| `spf13/viper` | конфиг — небольшой типизированный файл; viper тянет мир ради возможностей, которые не нужны, и размывает происхождение значений |
| `stretchr/testify` | стандартных `t.Errorf` + `go-cmp` хватает; assert-стиль скрывает контекст падения в табличных тестах |
| `zerolog`/`zap` | вывод — контракт (NDJSON фиксированной схемы), а не логирование. Логгер соблазняет писать в stdout мимо схемы |
| `hashicorp/go-retryablehttp` | ретраи нужны в двух местах и с разной политикой; 40 строк своего кода вместо зависимости в бюджете |
| `gobwas/glob`; `bmatcuk/doublestar/v4` — **для `include:local`**, для артефактов принята | у GitLab нет glob-матчера: `include:local` переводится в регулярку и матчится ей, а любая библиотека — другой язык (bash globstar считает `**` компонентом пути, GitLab — нет). Перевод пишется свой и повторяет подстановки GitLab один в один |
| `adrg/xdg` | все временные файлы внутри `.glci/`, каталог кеша задаётся `GLCI_CACHE_DIR`. XDG-раскладка противоречит требованию переносимости каталога проекта |
| `goccy/go-json`, `klauspost/compress` | стандартных `encoding/json`, `archive/tar`, `archive/zip`, `compress/gzip` достаточно; профилирование покажет, если нет |

### 12.3 Политика зависимостей

1. Прямых зависимостей в релизе 0.1 — **не больше десяти**; каждая новая обосновывается в PR
   строкой «что делает, где изолирована, цена ухода».
2. Зависимость, попадающая в бинарь, требует замера размера бинаря в том же PR.
3. Тестовые зависимости отделены: не импортируются вне `_test.go` (проверяется `depguard`).
4. Обновления — атомарными группами (charm-стек, x/*), с прогоном паритета: библиотека YAML
   способна изменить состав `merged`-снимка молча.
5. `go.sum` в репозитории, `GOFLAGS=-mod=readonly` в CI, `govulncheck` в конвейере.
6. Лицензия зависимости проверяется на совместимость с Apache-2.0 **до** первого импорта:
   MIT, BSD, ISC и Apache-2.0 проходят,
   copyleft (GPL, AGPL, MPL в сборке) — нет. Выяснить это после того, как на библиотеку
   завязались, значит переписывать пакет, а не менять строку в `go.mod`.

---

## 13. Что делать, когда GitLab выпустил релиз

Плейбук, ради которого написан документ. Ожидаемая стоимость — часы, не дни.

**Шаг ноль ко всем шести — литерал `LatestKnown()`** в `internal/gitlabver/version.go` (сейчас
19.2): последнее звено цепочки выбора целевой версии, по которому судится конфиг, когда версию не назвал никто.
Правка этого литерала — решение, а не обновление: всё, у чего `since` выше старого числа,
начинает приниматься в тот же момент. Литерал один, и тест `gitlabver` краснеет ровно в одном
месте с текстом, называющим, что менять.

**A. Новый ключ без локальной семантики** (`identity:`, `pages:`, очередной серверный)
1. строка в `keys.yaml`: `state: accepted`, `since: X.Y`, формы, `note: "no local semantics"`;
2. `go generate ./internal/schema`;
3. golden-кейс, где ключ встречается;
4. проверка `cfg.accepted` начинает его называть автоматически — правок в отчётах нет.

**B. Новый ключ с семантикой** (`run:`)
1. то же, но `state: supported`;
2. поле в `model.Job` + разбор в `typed.go` + строка `jobKeys()` (`report/typed.go`, вложенные отчёты — `reportKeys()`);
3. если ключ влияет на исполнение — ветка в `exec`, за фичегейтом;
4. golden-кейс + кейс паритета на конфиг, где ключ комбинируется с `extends`/`!reference`.

**C. Новый оператор в `rules:if`**
1. лексема в таблице лексем, узел AST, ветка вычисления;
2. `Feature` + `since` в `gitlabver`;
3. кейсы в `testdata/rules/cases.yaml`, включая «ниже целевой версии — ошибка парсинга с
   подсказкой»;
4. кейс паритета: истинность выражения подтверждается `ci/lint`/пайплайном, а не рассуждением.

**D. Новая predefined-переменная или новый источник пайплайна**
1. строка в таблице `vars/predefined`;
2. **переснять матрицу присутствия** с инстанса GitLab в `testdata/presence/<source>.json` — присутствие
   переменной по источникам снимается, а не угадывается;
3. проверка `var.undefined` подхватывает изменение сама.

**E. Изменилась семантика без изменения синтаксиса**
1. сначала golden-кейс, воспроизводящий новое поведение, — он красный;
2. потом правка фазы;
3. если старое поведение остаётся на старых версиях — фичегейт, а не безусловная замена;

**F. Изменился лимит инстанса**
1. дефолт в `gitlabver.Limits` с указанием источника (инстанс/док) и версии;
2. эталон `testdata/limits/instance.json` переснимается с инстанса целиком, а не правится;
3. `glci init` уже различает три источника: `ci_max_includes` — из `application/settings`,
   `ci_needs_size_limit` — плановый лимит из `application/plan_limits` (админский токен, иначе
   доспрос), предел комбинаций `parallel:matrix` — константа кода GitLab, то есть строка
   таблицы «версия → число» в `gitlabver`, а не ключ `gitlab.limits`.

Общее правило ко всем шести: **факты о GitLab не берутся по памяти** — сверка с документацией и
исходниками `gitlab-org/gitlab` уже находила девять ошибок. Неподтверждённое помечается
как подлежащее проверке на инстансе GitLab.

---

## 14. Инварианты, ломающиеся незаметно

Каждый закрыт тестом, а не бдительностью.

| Инвариант | Тест |
|---|---|
| YAML-библиотека импортируется только из `yamlutil` | `depguard` |
| список исключений `droppedKeys` в `report/canon.go` не растёт молча | храповик: константа в тесте меняется тем же диффом |
| `os`-обращения к путям из YAML идут через `fsguard` | `depguard` + traversal-кейсы (`../`, абсолютный путь, буква диска, симлинк наружу, `**/../../*`) |
| сравнение версий — только в `gitlabver` | `depguard` |
| в реестре присутствуют все ID проверок, они уникальны | тест полноты + уникальности |
| severity и множество ID не зависят от целевой версии | тест по диапазону версий |
| каждая команда возвращает только коды из своей строки матрицы кодов, приоритет кодов соблюдён | табличный тест поверх `runCLI` |
| поток NDJSON: `run_started` первым, `pipeline_finished` последним, `schema` в каждой строке | golden-тест на поток |
| `Provenance` пишется на всех слияющих фазах | тест `--explain` на кейсе, где значение приходит из `!reference` внутри `extends` |
| `local.yml`, отслеживаемый git, не читается вовсе | фикстура с закоммиченным `local.yml` |
| `password_command` недоступен читающим командам и запрещён при `GITLAB_CI=true` | тест на инвариант «чтение не исполняет» |
| бинарь укладывается в бюджет, резолв укладывается во время | джоба CI с порогами |

