# Terraform provider for Orbit

Manages [Orbit](../orbit)'s configuration through its API (`/api/v1`):

- label keys (custom fields with their values and colours);
- saved views (filter, layout, grouping, sort, sharing), including adopting the built-in views;
- webhook personas (bots), with write-only header values and secret rotation;
- API tokens;
- Pulse rules.

Items, reminders, notifications, users and other personal records are deliberately not managed; data sources read items,
people, views, label keys and the integrations status. The reasons are in [docs/index.md](docs/index.md#what-terraform-manages).

## Use

```hcl
terraform {
  required_providers {
    orbit = { source = "aurimasniekis/orbit" }
  }
}

provider "orbit" {} # ORBIT_URL and ORBIT_TOKEN
```

See [docs/](docs/) for every resource and data source, and [examples/](examples/). [examples/household](examples/household)
is a complete setup: label keys, a groceries view grouped by aisle, a trip timeline, a priorities board, a
home-automation bot and a Pulse rule for GitHub pull-request reviews.

## Develop

| Command | What it does |
|---|---|
| `make build` | Build `bin/terraform-provider-orbit`. |
| `make test` | Unit tests (no network, no server). |
| `make testacc` | Acceptance tests. Builds `orbit` from `../orbit` (`ORBIT_APP_DIR`) or uses `ORBIT_APP_BIN`, bootstraps an admin and a root API token with the CLI, starts it on a loopback port with a temporary database (Pulse and Telegram off) and runs Terraform against it. Uses `terraform` from `PATH` (or `TF_ACC_TERRAFORM_PATH`), or downloads the latest release through hc-install. `ORBIT_ACC_KEEP=1` keeps the data directory. |
| `make lint` | `go vet` and golangci-lint v2. |
| `make docs` / `make docs-check` | Generate `docs/` with tfplugindocs; fail when it is out of date. |
| `make sync-spec` | Copy `api/openapi.yaml` from the application. A test fails while the vendored copy differs from `../orbit`, another fails when an operation the client uses is missing from it, and a third checks the client models against its schemas. |

The client in `internal/client` is written by hand against the vendored spec. Every API operation the provider calls is
listed once in `internal/client/models.go`; there is no generated code.

## Secrets

- `orbit_person.headers_wo` is write-only (Terraform 1.11+) and never stored in plan or state.
- `orbit_person.secret` and `orbit_api_token.token` are returned by Orbit only once, so they are kept in state as
  sensitive values. Use an encrypted backend.
- The provider never logs the token, header values, query values or bodies, never follows redirects (so the token only
  reaches the configured origin), redacts anything shaped like an Orbit token or signing secret from errors, and sends
  `User-Agent: terraform-provider-orbit/<version>` and nothing else that identifies you.

## License

Apache-2.0.
