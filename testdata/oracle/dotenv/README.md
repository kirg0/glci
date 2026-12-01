# Level 2 raw runs: `artifacts:reports:dotenv`

Instance: gitlab-ce 18.11.9 (revision 7d3d034bc81), runner gitlab-runner 18.11.0 (docker executor,
`alpine:3`), sandbox project `root/glci-acceptance`, taken 2026-11-16. One directory per case,
32 of them; pipeline ids lie within 115-157 with gaps, the id of each case is in the list below.

Each directory holds what the instance answered, byte for byte, and nothing derived:

- `.gitlab-ci.yml` - the config the case pushed to branch `dotenv/<case>` (branches deleted afterwards);
- `pipeline.json`, `pipeline-jobs.json` - `GET /projects/:id/pipelines/:id[/jobs]`;
- `job-<id>-<name>.json` - `GET /projects/:id/jobs/:id`, with `status`, `failure_reason`, `artifacts[]`;
- `job-<id>-<name>.trace.log` - `GET /projects/:id/jobs/:id/trace`.

Producer and consumer are two jobs in two stages, no `needs`. The runner was set to `concurrent = 2`
for the `c3`-`c6` cases (different finish times) and restored to 1 afterwards.

Source of the size and parser facts that the runs confirm:
`app/services/ci/parse_dotenv_artifact_service.rb` of the same instance.

Cases (directory = pipeline id):

- `a1-comment` 115, `a3-20vars` 120, `a2-21vars` 119: comment line, 20 and 21 variables;
- `b-digit` 118: key with a leading digit;
- `c1-order-ab` 121, `c2-order-ba` 122, `c3-ab-a-slow` 123, `c4-ab-b-slow` 124, `c5-ba-a-slow` 125, `c6-ba-b-slow` 127: two producers, YAML order against finish order;
- `d1-6000-compressible` 128, `d2-4900-random` 129, `d3-5120-compressible` 130, `d4-5121-compressible` 131, `d5-5120-random` 132, `d6-5121-random` 133, `d7-5000-random` 141, `d8-5060-random` 142, `d9-5100-random` 143, `d10-9000-hex` 144, `d11-11000-hex` 145, `d12-14000-hex` 146: size against `dotenv_size`;
- `e1-fail-no-when` 134, `e2-fail-when-always` 135: failed producer;
- `f-missing-file` 136: report path matches nothing;
- `g-expand` 137: value with a variable reference;
- `h1-quotes` 152, `h1b-export-prefix` 153, `h2-spaces-around-eq` 154, `h3-spaces-in-value` 155, `h4-blank-line` 156, `h5-empty-key-dup` 157: parser forms.
