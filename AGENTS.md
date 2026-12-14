# AGENTS.md — terraform-provider-orbit

Terraform Plugin Framework provider for the Orbit API. The app is
[go-orbit](https://github.com/aurimasniekis/go-orbit); the acceptance tests and `make sync-spec` expect a checkout of it
in `ORBIT_APP_DIR` (default `../orbit`). Its API contracts are in `docs/contracts/` of that repository.

- Hand-written client (`internal/client`) against the vendored `api/openapi.yaml`. Every operation the provider calls is
  declared once in `internal/client/models.go` (`op(...)`). After an API change: `make sync-spec` (and bump the go-orbit `ref` in `.github/workflows/ci.yml` to the same version), update the models,
  run `make test` (the operation, model and drift tests).
- One typed resource per Orbit object; every resource supports import, refreshes on read (drift; 404 removes it from
  state) and sends `If-Match`. A 412 re-reads once, retries and warns.
- Filters (`orbit_view.filter`, `orbit_person.when`) and Pulse rule expressions are checked by the server at plan time.
- Secrets: write-only arguments for webhook header values; the signing secret and token values are sensitive and
  returned by Orbit only once. Never log tokens, header values or bodies.
- Tests: `make test` (offline unit tests), `TF_ACC=1 make testacc` (real orbit binary, offline; needs `terraform` on
  `PATH` or `TF_ACC_TERRAFORM_PATH`). Docs: `make docs`.
- Conventional Commits. Work on a branch and open a pull request against `main`.
