data "orbit_items" "overdue" {
  filter  = "status != \"done\" && status != \"archived\" && due_at < now()"
  sort_by = "due_at:asc"
  limit   = 50
}

output "overdue_titles" {
  value = [for i in data.orbit_items.overdue.items : i.title]
}

check "nothing_overdue_for_a_week" {
  data "orbit_items" "stale" {
    filter = "status != \"done\" && due_at < today() - days(7)"
    limit  = 1
  }

  assert {
    condition     = data.orbit_items.stale.result_count == 0
    error_message = "Some items are more than a week overdue."
  }
}

# Items that repeat, and how often (kind and repeat need Orbit v0.5.0).
data "orbit_items" "repeating" {
  filter = "repeats && status != \"done\" && status != \"archived\""
}

output "repeating" {
  value = [for i in data.orbit_items.repeating.items : "${i.title}: every ${i.repeat.every} ${i.repeat.unit}"]
}
