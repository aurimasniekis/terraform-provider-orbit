# Changelog

## 0.6.0 - 2026-12-28

Works with Orbit 0.5.0 and 0.6.0; install it before upgrading Orbit to 0.6.0.

- API errors are read from both Orbit's error envelope and RFC 9457 problem documents (`application/problem+json`), which
  Orbit 0.6.0 answers with.
- A field error without a name no longer shows as `: message`, and one without a message shows the general message
  instead of an empty one.
- A field error that has only a location (no field name or message) is kept and shown by its location.
- The vendored OpenAPI is synced from the development branch of Orbit 0.6.0: it describes problem documents. The acceptance
  tests run against that branch and against Orbit v0.5.0.

## 0.5.0 - 2026-12-28

Needs Orbit v0.5.0 for notes and repeating items.

- Upgrade note: Orbit v0.5.0 changes the built-in `today` and `anytime` filters while they still have their original text. If you manage either view with `orbit_view`, copy the new filter into your configuration after upgrading Orbit and before the next apply. Otherwise the plan restores the old filter, which shows overdue notes in Today and notes in Anytime. The new filters are:
  - `today`: `status != "done" && status != "archived" && ((kind == "task" && (due_at < today() + days(1) || start_at < today() + days(1))) || (kind == "note" && ((due_at >= today() && due_at < today() + days(1)) || (start_at >= today() && start_at < today() + days(1)))))`
  - `anytime`: `due_at == nil && start_at == nil && triaged_at != nil && status != "done" && status != "archived" && kind == "task"`

  With both new filters in the configuration, no resource changes are planned. Do not remove `filter` instead: an empty filter matches every item.
- `orbit_pulse_rule` `fields` accepts `kind` (`task` or `note`) and `repeat` (`{every, unit, basis, weekdays, until}`).
- The `orbit_items` data source returns `kind` and `repeat` (both null when the server sends none). Filters can use
  `kind` and `repeats`.
- `orbit_view.options` needs no new argument: `new_items = { kind, text }` sets what new items in a view start with.
- Everything else still works with Orbit v0.4.x: the new rule fields are sent only when set.
- The vendored OpenAPI is synced from Orbit v0.5.0, and the acceptance tests run against it.

## 0.4.0 - 2026-12-15

Needs Orbit v0.4.0 for `icon_style`.

- `icon_style` (`color`, `rotate`, `h_flip`, `v_flip`) on `orbit_view`, `orbit_view_folder`, `orbit_label_key` and `orbit_person`
  (resources and data sources). The colour is a palette token or `#rrggbb`; Orbit compares hex colours case-sensitively,
  so keep one case. Removing the block (or a field) resets the style to the default: Orbit keeps the style when
  `icon_style` is omitted from a request, so the provider sends it in full to reset.
- Everything else still works with Orbit v0.3.x: when there is no style to set or reset, `icon_style` is left out of the
  request (Orbit before v0.4.0 rejects the property).
- The vendored OpenAPI is synced from Orbit v0.4.0, and the acceptance tests run against it.

## 0.3.0 - 2026-12-14

Needs Orbit v0.3.0 for prefixed icon names.

- Icon values (`orbit_view`, `orbit_view_folder`, `orbit_label_key` and `orbit_person`, resources and data sources) accept any
  Iconify name `set:name`, e.g. `tabler:plane`, besides the lucide names. Prefixed names need Orbit v0.3.0;
  bare lucide names work as before.

## 0.2.0 - 2026-12-09

Needs Orbit v0.2.0 (OAuth clients and view folders).

- New resource `orbit_oauth_client`: static OAuth clients. `client_secret` is computed and sensitive, set on create and
  on rotation (change `rotate`), with `secret_last4` and `secret_rotated_at`; `token_endpoint_auth_method` is fixed at
  creation (a change replaces the client); `scopes` is optional and computed (omitted stores the server's allowlist at
  creation). Import by id, static clients only.
- New resource `orbit_view_folder` (name, icon, description, `parent_id`, `position`, `shared_with`) and data sources
  `orbit_view_folder` and `orbit_view_folders`. Destroying a folder never deletes views.
- `orbit_view.folder_id` (optional, computed) files a view in a folder; leave it out and the placement is not managed;
  `""` is the top level. The `orbit_view` and `orbit_views` data sources return `folder_id`.
- The vendored OpenAPI is synced from Orbit's `work` branch.

## 0.1.0 - 2026-12-09

- Initial provider: `orbit_label_key`, `orbit_view`, `orbit_person` (webhook personas), `orbit_api_token`,
  `orbit_pulse_rule`; data sources `orbit_label_key`, `orbit_label_keys`, `orbit_view`, `orbit_views`, `orbit_person`,
  `orbit_people`, `orbit_items`, `orbit_integrations_status`.
