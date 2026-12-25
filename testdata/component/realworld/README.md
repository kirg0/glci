# Component fixture: realworld

Реальный компонент `build-and-deploy` из группы `mygroup/myproject`.
Содержит:

- `templates/build-and-deploy.yml` — шаблон компонента с `spec:inputs`,
  двумя джобами-шаблонами (`.build-template`, `.deploy-template`) и
  двумя финальными джобами (`build`, `deploy`).
- `fixtures/consumer-1.yml` — потребитель с `image=myapp`, `environment=staging`.
- `fixtures/consumer-2.yml` — потребитель с `image=worker`, `environment=production`.
- Эталоны снятого с инстанса — кейсы `include.component-realworld-1`, `-2` и `-verbatim` в `testdata/resolve`.

Прогоны:

- `glci lint --as-template --fixtures fixtures/*.yml` — сверка состава джоб
  и рёбер `needs` с эталоном.
- `glci check --as-template --fixtures fixtures/*.yml` — проверка
  `comp.layout`, `comp.spec`, `comp.readme`, `comp.version`.
