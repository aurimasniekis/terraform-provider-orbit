# A GitHub review request becomes an Inbox item.
resource "orbit_pulse_rule" "review_requests" {
  name    = "Review requests"
  subject = "evt.github.pr.>"
  when    = "type == \"github.pr.review_requested.v1\" && payload.requested_reviewer == \"me\""
  fields = {
    title  = "\"Review: \" + payload.pull_request.title"
    body   = "payload.pull_request.html_url"
    labels = "{\"source\": \"github\", \"repo\": slug(payload.repository)}"
    tags   = "[\"review\"]"
    due_at = "time + duration(\"24h\")"
  }
}

# A delivered package closes the item that a "shipped" rule created.
resource "orbit_pulse_rule" "delivered" {
  name    = "Package delivered"
  subject = "evt.shop.package.delivered"
  action  = "update_item"
  target = {
    by        = "label"
    label_key = "tracking"
    expr      = "payload.tracking"
  }
  fields = {
    status  = "\"done\""
    tags    = "[\"delivered\"]"
    triaged = "true"
  }
}

# A started subscription becomes a task that comes back a month after you
# finish it. kind and repeat need Orbit v0.5.0. Leave `until` out when the
# repeat has no end date: null is not an expression value.
resource "orbit_pulse_rule" "renewals" {
  name    = "Renewals"
  subject = "evt.shop.subscription.started"
  fields = {
    title  = "\"Renew \" + payload.name"
    due_at = "time + duration(\"720h\")"
    repeat = jsonencode({ every = 1, unit = "month", basis = "completion_date" })
  }
}

# A bookmark becomes a note: it has no checkmark.
resource "orbit_pulse_rule" "bookmarks" {
  name    = "Bookmarks"
  subject = "evt.web.bookmark.added"
  fields = {
    title = "payload.url"
    kind  = "\"note\""
    tags  = "[\"links\"]"
  }
}
