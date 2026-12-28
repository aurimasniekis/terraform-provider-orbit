resource "orbit_view" "groceries" {
  slug           = "groceries"
  name           = "Groceries"
  icon           = "shopping-cart"
  filter         = "\"groceries\" in tags && status != \"done\""
  layout         = "aisle"
  group_by       = "labels.aisle"
  sort_by        = "title:asc"
  visible_fields = ["labels.aisle", "tags"]
  options        = jsonencode({ show_done = false })
}

# A link list: what you add here is a note (kept, never ticked off) and starts
# with #links, so it matches the filter. Needs Orbit v0.5.0.
resource "orbit_view" "links" {
  slug    = "links"
  name    = "Links"
  icon    = "link"
  filter  = "kind == \"note\" && \"links\" in tags"
  options = jsonencode({ new_items = { kind = "note", text = "#links" } })
}

# Any Iconify name works too: `set:name`, e.g. `tabler:plane`.
resource "orbit_view" "trips" {
  slug = "trips"
  name = "Trips"
  icon = "tabler:plane"

  # Needs Orbit v0.4.0. Removing the block resets the style to the default.
  icon_style = {
    color  = "primary" # a colour token or "#rrggbb"
    rotate = 90        # 0, 90, 180 or 270
    h_flip = true
  }
}

# A built-in view adopted with `terraform import orbit_view.today today`.
# Its slug never changes; destroying it only removes it from state. The filter
# is Orbit v0.5.0's (a note due or starting today shows here too), so it needs
# Orbit v0.5.0.
resource "orbit_view" "today" {
  name           = "Today"
  icon           = "sun"
  description    = "Due or starting today, and anything overdue."
  filter         = "status != \"done\" && status != \"archived\" && ((kind == \"task\" && (due_at < today() + days(1) || start_at < today() + days(1))) || (kind == \"note\" && ((due_at >= today() && due_at < today() + days(1)) || (start_at >= today() && start_at < today() + days(1)))))"
  sort_by        = "due_at:asc"
  group_by       = "labels.urgency"
  visible_fields = ["labels", "tags", "due_at", "attachments"]
  options        = jsonencode({ show_done = false })
  position       = 1
}
