# go-build

A CI/CD component that builds a Go module and runs its tests.

```yaml
include:
  - component: $CI_SERVER_FQDN/my-group/go-build/go-build@~latest
    inputs:
      image: golang:1.26
```

| Input   | Default | Description                          |
|---------|---------|--------------------------------------|
| `image` | —       | Container image the jobs run in      |
| `stage` | `test`  | Stage of the test job                |
| `race`  | `false` | Run the tests with the race detector |
