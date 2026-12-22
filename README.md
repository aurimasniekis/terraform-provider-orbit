# terraform-provider-orbit

The Terraform provider for [Orbit](https://github.com/aurimasniekis/go-orbit), a personal life-capture app (tasks,
reminders, groceries, travel, notes, ideas). The provider manages Orbit's configuration through its API (`/api/v1`):
label keys, saved views, webhook personas (bots), API tokens and Pulse rules. It does not manage items, which are
day-to-day records.

Go module `github.com/aurimasniekis/terraform-provider-orbit`, built on the HashiCorp
[terraform-plugin-framework](https://developer.hashicorp.com/terraform/plugin/framework) (plugin protocol 6).

## Requirements

- An Orbit server and an API token for it.
- Terraform 1.11 or later for `orbit_person` (its `headers_wo` argument is write-only). The other resources and the
  data sources do not use write-only arguments.
- Go 1.27 to build the provider.

## Install locally

Build the binary:

```shell
make build    # writes bin/terraform-provider-orbit
```

Point Terraform at the directory that holds it with a `dev_overrides` block in a CLI configuration file:

```hcl
# ~/.terraformrc-orbit
provider_installation {
  dev_overrides {
    "aurimasniekis/orbit" = "/absolute/path/to/terraform-provider-orbit/bin"
  }
  direct {}
}
```

```shell
export TF_CLI_CONFIG_FILE=~/.terraformrc-orbit
export ORBIT_URL=https://orbit.example.com
export ORBIT_TOKEN=orb_...
export TF_VAR_receiver_api_key=...
terraform -chdir=examples/complete plan
```

Terraform warns on every command that development overrides are in effect. A configuration that uses only this
provider needs no `terraform init`; when you run `init` for other providers, modules or a backend, it skips the
overridden provider.

## Configure the provider

```hcl
terraform {
  required_providers {
    orbit = {
      source = "aurimasniekis/orbit"
    }
  }
}

provider "orbit" {} # ORBIT_URL and ORBIT_TOKEN
```

| Argument | Environment variable | Description |
|---|---|---|
| `url` | `ORBIT_URL` | Server origin, for example `https://orbit.example.com`. Required, from either place. |
| `token` | `ORBIT_TOKEN` | API token (`orb_…`). Required, from either place. Sensitive. |
| `request_timeout` | | Timeout of one request as a Go duration, between `1s` and `5m`. Default `30s`. |
| `ca_cert_file` | | PEM bundle that verifies the server certificate instead of the system roots. |
| `insecure_skip_verify` | | Turns TLS certificate verification off. For testing only. |

A value in the provider block wins over the environment variable. Prefer `ORBIT_TOKEN` for the token: a token written
in the configuration is stored in plan files. A token that does not start with `orb_` is refused before any request.

### Where the token comes from

Create an API token in the app (**Settings → API tokens**) or with the Orbit CLI on the server, with only the
permissions the configuration needs:

```shell
orbit admin token create --username you --name terraform --grants items.read,items.write,automations.manage
```

The command prints the token once.

| Resources and data sources | Permissions |
|---|---|
| `orbit_label_key`, `orbit_view`, `orbit_view_folder` | `items.read`, `items.write` |
| Data sources `orbit_label_key`, `orbit_label_keys`, `orbit_view`, `orbit_views`, `orbit_view_folder`, `orbit_view_folders`, `orbit_person`, `orbit_people`, `orbit_items` | `items.read` |
| `orbit_person`, `orbit_pulse_rule` | `automations.manage`, and `items.read` for the plan-time filter check |
| `orbit_api_token` | `tokens.manage`; a root token to create a root token |
| `orbit_oauth_client` | `users.manage` |
| Data source `orbit_integrations_status` | `settings.read` |

Orbit records changes made with the token in its audit log under the token's name.

## Example

A label key and a board that groups by it:

```hcl
resource "orbit_label_key" "room" {
  key  = "room"
  type = "enum"
  icon = "door-open"
  values = [
    { value = "kitchen", name = "Kitchen", color = "primary" },
    { value = "garden", name = "Garden", color = "time" },
    { value = "garage", name = "Garage" },
  ]
}

resource "orbit_view" "house_jobs" {
  name     = "House jobs"
  filter   = "labels.${orbit_label_key.room.key} != nil && status not in [\"done\", \"archived\"]"
  layout   = "board"
  group_by = "labels.${orbit_label_key.room.key}"
  sort_by  = "due_at:asc"
}
```

Complete configurations:

- [examples/complete](examples/complete/main.tf): a label key, a view that filters on it, a webhook bot, a Pulse rule
  and a scoped API token for the bot.
- [examples/household](examples/household/main.tf): three label keys, a groceries view in aisle order, a trip
  timeline, a priorities board, a home-automation bot, a Pulse rule for GitHub review requests and a `check` that
  Pulse is connected.

Filters (`orbit_view.filter`, `orbit_person.when`, `orbit_items.filter`) use Orbit's filter language. Pulse rule
expressions (`orbit_pulse_rule.when`, `fields`, `target.expr`) use a different, evaluated language over events. Both
are described in Orbit's documentation (`docs/guides/filters.md` and `docs/contracts/pulse.md`).

## Resources and data sources

The reference starts at [docs/index.md](docs/index.md).

| Resource | Manages | Import by |
|---|---|---|
| [`orbit_label_key`](docs/resources/label_key.md) | A label key (custom field): name, type, icon, ordered values with colours. | key, or id `lbk_…` |
| [`orbit_view`](docs/resources/view.md) | A saved view: filter, layout, grouping, sort, visible fields, options, sharing. Adopts the built-in views. | slug, or id `viw_…` |
| [`orbit_view_folder`](docs/resources/view_folder.md) | A folder of views: name, icon, parent, position, read-only sharing. `orbit_view.folder_id` files a view in it. | id `vfd_…` |
| [`orbit_person`](docs/resources/person.md) | A webhook persona (bot): URL, `when` filter, write-only header values, signing secret rotation. | handle, or id `per_…` |
| [`orbit_api_token`](docs/resources/api_token.md) | An API token with its grants and expiry. Any change replaces it. | id `tok_…` |
| [`orbit_pulse_rule`](docs/resources/pulse_rule.md) | A Pulse rule: subject, `when`, action, target and field expressions. | unique name, or id `rul_…` |
| [`orbit_oauth_client`](docs/resources/oauth_client.md) | A static OAuth client: name, redirect URIs, scopes, public or confidential, secret rotation. | id `ocl_…` |

| Data source | Reads |
|---|---|
| [`orbit_label_key`](docs/data-sources/label_key.md) | One label key, by key or id. |
| [`orbit_label_keys`](docs/data-sources/label_keys.md) | Every label key, in display order. |
| [`orbit_view`](docs/data-sources/view.md) | One view, by slug or id, with its item count. |
| [`orbit_views`](docs/data-sources/views.md) | Every view the token's user can see. |
| [`orbit_view_folder`](docs/data-sources/view_folder.md) | One view folder, by id or name. |
| [`orbit_view_folders`](docs/data-sources/view_folders.md) | Every view folder the token's user can see, in tree order. |
| [`orbit_person`](docs/data-sources/person.md) | One person (human or bot), by handle or id; `me` is the token's own person. |
| [`orbit_people`](docs/data-sources/people.md) | People, optionally only humans or only bots. |
| [`orbit_items`](docs/data-sources/items.md) | Items that match a filter, a full-text query or a view, for outputs and `check` blocks. |
| [`orbit_integrations_status`](docs/data-sources/integrations_status.md) | Whether Telegram, web push, Pulse and calendars are configured and connected. |

Not managed: items, attachments, reminders and notifications; webhook deliveries and the Pulse event log; users,
sessions and second factors; Telegram links and web push subscriptions; the server's own settings (`orbit.yaml` and
`ORBIT_*` variables).

## Behaviour in brief

- **Drift.** Every plan re-reads the objects. A change made in the app shows as a difference and the next apply sets
  the object back. An object deleted in the app is planned for creation again.
- **Concurrency.** Updates and deletes send `If-Match` with the revision Terraform last read. On a 412 the provider
  re-reads the object once, applies the configuration over the change and warns. A second 412 is an error.
- **Plan-time checks.** View filters, bot `when` filters and Pulse rule expressions are compiled by the server during
  `terraform plan`. An error names the attribute and shows the server's message and the position.
- **Built-in views.** `inbox`, `today`, `upcoming` and `anytime` cannot be created or deleted. Import one to manage
  its editable fields; destroying it only removes it from the state.
- **Label keys.** An item that uses an unknown key creates it as a `text` key. Import such a key instead of creating
  it, or apply the label keys before any item uses them.

## Secrets

| Attribute | Sensitive | In the state |
|---|---|---|
| Provider `token` | yes | No. A token written in the configuration is stored in saved plan files; `ORBIT_TOKEN` is not. |
| `orbit_person.headers_wo` | yes, write-only | Never, and not in the plan either. Only the header names are read back (`header_names`). Change `headers_wo_version` to send new values. |
| `orbit_person.secret` | yes | **Yes.** Orbit returns the signing secret (`whsec_…`) only on create and on rotation. Null after an import. |
| `orbit_api_token.token` | yes | **Yes.** Orbit returns the token value (`orb_…`) only on create. Null after an import. |
| `orbit_oauth_client.client_secret` | yes | **Yes.** Orbit returns the secret (`orb_cs_…`) only on create and on rotation. Null for a public client and after an import. |

`sensitive` hides a value in Terraform's output; it does not encrypt the state. Because three attributes keep a secret
in the state, use an encrypted backend with restricted access. Data sources never return a secret: `orbit_person` and
`orbit_people` return header names only, and the webhook URL is shortened to scheme and host when the token lacks
`automations.manage`.

The provider does not log the token, header values, query values or request and response bodies. The debug log
(`TF_LOG_PROVIDER=DEBUG`) has the method, path, query parameter names, header names, status, latency and request id
of each call. The client does not follow redirects, so the token reaches only the configured origin, and it removes
anything shaped like an Orbit token or signing secret from error messages. It sends
`User-Agent: terraform-provider-orbit/<version>`.

## Development

| Command | What it does |
|---|---|
| `make build` | Builds `bin/terraform-provider-orbit`. |
| `make test` | Unit tests. No network, no server, no Terraform. |
| `make testacc` | Acceptance tests against a real `orbit` binary (see below). |
| `make lint` | `go vet` and golangci-lint v2.15.0. |
| `make docs` | Regenerates `docs/` (see below). |
| `make docs-check` | `make docs`, then fails when `docs/` differs from what git has. |
| `make fmt` | `gofmt` and `terraform fmt -recursive examples`. |
| `make sync-spec` | Copies `api/openapi.yaml` from the Orbit checkout. |
| `make check` | `lint`, `test` and `docs-check`. |

### Acceptance tests

`make testacc` sets `TF_ACC=1` and runs every test. The harness (`internal/acctest`) does this:

1. Builds `orbit` from an Orbit checkout: `ORBIT_APP_DIR`, by default `../orbit` next to this repository. Set
   `ORBIT_APP_BIN` to use a binary you already built.
2. Creates the first administrator and a root API token with the Orbit CLI (`orbit admin bootstrap`,
   `orbit admin token create --root`).
3. Starts `orbit serve` on a free loopback port with a temporary database. Pulse and Telegram are off, and nothing
   contacts the network.
4. Runs the `TestAcc*` tests with real Terraform: create, update, import, drift from changes made through the API,
   adoption of a built-in view, header and secret rotation, API tokens, validation errors and the data sources.
5. Stops the server and removes its directory. `ORBIT_ACC_KEEP=1` keeps the directory.

Terraform comes from `PATH`, or from `TF_ACC_TERRAFORM_PATH`. Without either, the test framework downloads a
release, which needs the network.

### The API specification

The client in `internal/client` is written by hand against the vendored `api/openapi.yaml`; there is no generated
code. Every API operation the provider calls is declared once in `internal/client/models.go`. Three unit tests check
it:

- the vendored file must equal `api/openapi.yaml` of the Orbit checkout (skipped when there is no checkout);
- every operation the client uses must exist in the specification;
- the client models must match the specification's schemas.

CI also runs them against the released Orbit v0.4.1 binary, so the provider keeps working with it.

After an API change in Orbit: `make sync-spec`, update the models, `make test`.

### Documentation

`docs/` is generated by [tfplugindocs](https://github.com/hashicorp/terraform-plugin-docs) v0.25.0 (pinned in the
`Makefile` and in the `go:generate` line of `main.go`) from three sources:

- the schema descriptions in `internal/provider/*.go`;
- `examples/`: `provider/provider.tf`, `resources/<type>/resource.tf` and `import.sh`,
  `data-sources/<type>/data-source.tf`;
- `templates/index.md.tmpl` for the provider page.

Do not edit `docs/` by hand. Change a description, an example or the template, then run `make docs`. tfplugindocs
runs a `terraform` binary; have one on `PATH`.

## Limits

- The receiver URLs in the examples (`*.example.com`) are placeholders. Orbit refuses private, loopback and cloud
  metadata addresses for a bot's URL.
- All schemas are at version 0; there are no state upgraders yet.
- `orbit_api_token` manages tokens of the provider token's own user only.
- `orbit_oauth_client` manages static clients only; clients that register themselves cannot be imported.
- `orbit_view_folder` never deletes views when destroyed (they move to the parent folder), and manages no recipient
  roles: a shared folder is read-only for the people it is shared with.

## Licence

Apache-2.0. See [LICENSE](LICENSE).
