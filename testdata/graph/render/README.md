# Эталоны `glci graph`

Снимки рендереров графа джоб (`internal/graph.WriteDOT`, `internal/graph.WriteMermaid`,
`internal/graph.WriteASCII`) — формы вывода `glci graph --format dot|mermaid|ascii`. Это не эталоны GitLab: вид графа принадлежит самому
`glci`, подписи версии инстанса у эталона нет. Вход — готовый `graph.Graph`, выписанный строкой
таблицы; какие рёбра даёт Ф12, закреплено таблицей `testdata/graph/build.yaml`, транзитивная
редукция — `TestReduce`.

## Раскладка

```
testdata/graph/render/
  cases.json        строки кейсов: стадии, узлы (имя, индекс стадии, dag, needs по индексам), why
  <case>.dot        рендер WriteDOT
  <case>.mmd        рендер WriteMermaid
  <case>.txt        рендер WriteASCII
```

Снимок — не единственная проверка: `TestRenderKeepsTheGraph` читает DOT и Mermaid обратно своим
разбором (узлы, подписи, кластеры, рёбра и их порядок) и сверяет с входом без эталона;
`TestASCIIKeepsTheNamesOfTheGraph` делает то же с текстовым списком по именам: индексов узлов в нём нет.

## Как перегенерировать

```
go test ./internal/graph -run TestRenderMatchesTheGolden -update
```

Перегенерированный снимок сверяется глазами с формой из `TestRenderKeepsTheGraph` до коммита.

## Кейсы

| Кейс | Что держит |
|---|---|
| `stages_and_needs` | кластер на стадию с индексом из `stages`, пустые `.pre`/`.post` пропущены, ребро DAG и редуцированные рёбра стадийного узла |
| `empty_stage_skipped` | объявленная стадия без узлов не даёт кластера, следующие сохраняют свой индекс |
| `nodes_in_stage_order` | кластеры по стадиям, ID — индекс в `Nodes`, рёбра по (цель, источник) |
| `unstaged_node` | узел стадии −1 — вне кластеров, после них |
| `escaped_names` | `"` и `\` в имени джобы и стадии: обратная косая в DOT, `#quot;` в Mermaid, кавычки `strconv.Quote` в ASCII |
| `ambiguous_names` | запятая, `<-`, ESC, bidi-символ и пробелы по краям: ASCII берёт имя в кавычки, пробел внутри и кириллицу оставляет |
| `quoted_names` | ведущая `"`, `#`, `#quot;` и перевод строки в имени: DOT и Mermaid берут подпись в кавычки по `strconv.Quote`, Mermaid пишет `#` как `#35;` |
| `duplicate_names` | два узла одного имени — два узла, подпись повторяется |
| `no_nodes` | стадии без узлов — пустой граф без кластеров, в ASCII строка `(no jobs)` |
| `nil_graph` | `nil` — тот же пустой граф |
