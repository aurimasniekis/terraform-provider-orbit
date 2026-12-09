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
