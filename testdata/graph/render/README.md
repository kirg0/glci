# Эталоны `glci graph`

Снимки рендереров графа джоб (`internal/graph.WriteDOT`, `internal/graph.WriteMermaid`) — формы
вывода `glci graph --format dot|mermaid`. Это не эталоны GitLab: вид графа принадлежит самому
`glci`, подписи версии инстанса у эталона нет. Вход — готовый `graph.Graph`, выписанный строкой
таблицы; какие рёбра даёт Ф12, закреплено таблицей `testdata/graph/build.yaml`, транзитивная
редукция — `TestReduce`.

## Раскладка

```
testdata/graph/render/
  cases.json        строки кейсов: стадии, узлы (имя, индекс стадии, dag, needs по индексам), why
  <case>.dot        рендер WriteDOT
  <case>.mmd        рендер WriteMermaid
```

Снимок — не единственная проверка: `TestRenderKeepsTheGraph` читает оба рендера обратно своим
разбором (узлы, подписи, кластеры, рёбра и их порядок) и сверяет с входом без эталона.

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
| `escaped_names` | `"` и `\` в имени джобы и стадии: обратная косая в DOT, `#quot;` в Mermaid |
| `duplicate_names` | два узла одного имени — два узла, подпись повторяется |
| `no_nodes` | стадии без узлов — пустой граф без кластеров |
| `nil_graph` | `nil` — тот же пустой граф |
