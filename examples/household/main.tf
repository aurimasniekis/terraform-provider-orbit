# A household setup: label keys for urgency, project and supermarket aisle,
# a Groceries aisle view, a Trip timeline view, a Priorities board, a
# home-automation bot and a GitHub PR-review Pulse rule.
#
#   export ORBIT_URL=https://orbit.example.com
#   export ORBIT_TOKEN=orb_...        # items.read, items.write, automations.manage
#   terraform init && terraform apply -var home_assistant_api_key=...

terraform {
  required_version = ">= 1.11" # headers_wo is a write-only argument
  required_providers {
    orbit = {
      source = "aurimasniekis/orbit"
    }
  }
}

provider "orbit" {}

variable "home_assistant_api_key" {
  description = "Sent to the home-automation receiver as X-Api-Key; never stored in state."
  type        = string
  sensitive   = true
}

variable "trip" {
  description = "Project label of the trip being planned."
  type        = string
  default     = "lisbon-2027"
}

# ---------- Label keys ----------

resource "orbit_label_key" "urgency" {
  key  = "urgency"
  type = "enum"
  icon = "flame"
  values = [
    { value = "high", name = "High", color = "urgent" },
    { value = "medium", name = "Medium", color = "time" },
    { value = "low", name = "Low" },
  ]
}

resource "orbit_label_key" "project" {
  key  = "project"
  icon = "folder"
}

resource "orbit_label_key" "aisle" {
  key  = "aisle"
  type = "enum"
  icon = "shopping-basket"
  # Ordered the way the shop is walked: views group and sort by this order.
  values = [
    { value = "produce", name = "Fruit & veg", color = "location" },
    { value = "bakery", name = "Bakery" },
    { value = "dairy", name = "Dairy", color = "primary" },
    { value = "pantry", name = "Pantry" },
    { value = "frozen", name = "Frozen", color = "time" },
    { value = "household", name = "Household" },
  ]
}

# ---------- Views ----------

resource "orbit_view" "groceries" {
  slug           = "groceries"
  name           = "Groceries"
  icon           = "shopping-cart"
  description    = "What to buy, in shop order."
  filter         = "\"groceries\" in tags && status != \"done\" && status != \"archived\""
  layout         = "aisle"
  group_by       = "labels.${orbit_label_key.aisle.key}"
  sort_by        = "title:asc"
  visible_fields = ["labels.${orbit_label_key.aisle.key}", "tags"]
  options        = jsonencode({ show_done = false })
}

resource "orbit_view" "trip" {
  slug           = "trip"
  name           = "Trip"
  icon           = "plane"
  description    = "Bookings and plans for ${var.trip}, on a timeline."
  filter         = "labels.${orbit_label_key.project.key} == \"${var.trip}\" && status != \"archived\""
  layout         = "timeline"
  sort_by        = "start_at:asc"
  visible_fields = ["start_at", "due_at", "attachments", "tags"]
  options        = jsonencode({ show_done = true })
}

resource "orbit_view" "priorities" {
  slug           = "priorities"
  name           = "Priorities"
  icon           = "kanban"
  description    = "Open work by urgency."
  filter         = "status != \"done\" && status != \"archived\" && labels.${orbit_label_key.urgency.key} != nil"
  layout         = "board"
  group_by       = "labels.${orbit_label_key.urgency.key}"
  sort_by        = "due_at:asc"
  visible_fields = ["labels.${orbit_label_key.project.key}", "due_at", "tags"]
  options        = jsonencode({ show_done = false, card_cover = true })
}

# ---------- Home-automation bot ----------

# Mentioning @home-bot on an item with a room label sends it to Home Assistant.
resource "orbit_person" "home_bot" {
  handle       = "home-bot"
  display_name = "Home automation"
  icon         = "house"
  url          = "https://homeassistant.example.com/api/webhook/orbit"
  when         = "labels.room != nil"

  headers_wo         = { "X-Api-Key" = var.home_assistant_api_key }
  headers_wo_version = 1

  rotate = { generation = "1" }
}

output "home_bot_signing_secret" {
  description = "Configure it in the receiver to verify Orbit-Signature."
  value       = orbit_person.home_bot.secret
  sensitive   = true
}

# ---------- Pulse ----------

resource "orbit_pulse_rule" "pr_reviews" {
  name        = "GitHub review requests"
  description = "A review request on GitHub becomes an Inbox item due in a day."
  subject     = "evt.github.pr.>"
  when        = "type == \"github.pr.review_requested.v1\" && payload.requested_reviewer == \"me\""
  fields = {
    title  = "\"Review: \" + payload.pull_request.title"
    body   = "payload.pull_request.html_url"
    labels = "{\"${orbit_label_key.project.key}\": slug(payload.repository), \"${orbit_label_key.urgency.key}\": \"high\"}"
    tags   = "[\"review\"]"
    due_at = "time + duration(\"24h\")"
  }
}

output "pulse_durable_name" {
  description = "Grant the Pulse client a durable consumer with this name on evt.github.pr.>."
  value       = orbit_pulse_rule.pr_reviews.durable_name
}

# ---------- Checks ----------

data "orbit_integrations_status" "now" {}

check "pulse_connected" {
  assert {
    condition     = !data.orbit_integrations_status.now.pulse.enabled || data.orbit_integrations_status.now.pulse.connected
    error_message = "Pulse is enabled but not connected: the PR-review rule receives nothing."
  }
}
