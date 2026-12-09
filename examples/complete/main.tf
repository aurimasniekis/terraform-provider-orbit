# End to end: a label key, a view that filters on it, a webhook bot, a Pulse
# rule and a scoped API token for the bot.
#
#   export ORBIT_URL=https://orbit.example.com
#   export ORBIT_TOKEN=orb_...   # items.read, items.write, automations.manage, tokens.manage
#   export TF_VAR_receiver_api_key=...
#   terraform apply

terraform {
  required_version = ">= 1.11" # headers_wo is a write-only argument

  required_providers {
    orbit = {
      source = "aurimasniekis/orbit"
    }
  }
}

provider "orbit" {}

variable "receiver_api_key" {
  description = "Sent to the bot's receiver as X-Api-Key. Write-only: never stored in plan or state."
  type        = string
  sensitive   = true
}

variable "receiver_url" {
  description = "Public URL of the bot's receiver."
  type        = string
  default     = "https://home.example.com/hooks/orbit"
}

# ---------- Label key ----------

# A custom field. The order of the values is the column order of the board.
resource "orbit_label_key" "room" {
  key  = "room"
  name = "Room"
  type = "enum"
  icon = "door-open"
  values = [
    { value = "kitchen", name = "Kitchen", color = "primary" },
    { value = "bathroom", name = "Bathroom", color = "location" },
    { value = "garden", name = "Garden", color = "time" },
    { value = "garage", name = "Garage" },
  ]
}

# ---------- View ----------

# Open jobs that have a room, as a board with one column per room.
resource "orbit_view" "house_jobs" {
  slug           = "house-jobs"
  name           = "House jobs"
  icon           = "hammer"
  description    = "Open jobs around the house, by room."
  filter         = "labels.${orbit_label_key.room.key} != nil && status not in [\"done\", \"archived\"]"
  layout         = "board"
  group_by       = "labels.${orbit_label_key.room.key}"
  sort_by        = "due_at:asc"
  visible_fields = ["due_at", "tags"]
  options        = jsonencode({ show_done = false })
  folder_id      = orbit_view_folder.house.id
}

# ---------- View folder ----------

resource "orbit_view_folder" "house" {
  name = "House"
  icon = "home"
}

# ---------- Webhook bot ----------

# Mentioning @home-bot on an item that has a room sends the item to the receiver.
resource "orbit_person" "home_bot" {
  handle       = "home-bot"
  display_name = "Home bot"
  icon         = "bot"
  url          = var.receiver_url
  when         = "labels.${orbit_label_key.room.key} != nil"

  headers_wo         = { "X-Api-Key" = var.receiver_api_key }
  headers_wo_version = 1 # change it to send headers_wo again
}

# ---------- Pulse rule ----------

# A sensor alert becomes an Inbox item with the room it came from.
resource "orbit_pulse_rule" "sensor_alerts" {
  name        = "Sensor alerts"
  description = "A home sensor alert becomes an item due within a day."
  subject     = "evt.home.sensor.>"
  when        = "type == \"home.sensor.alert.v1\""
  fields = {
    title  = "\"Check: \" + payload.message"
    labels = "{\"${orbit_label_key.room.key}\": payload.room}"
    tags   = "[\"sensor\"]"
    due_at = "time + duration(\"24h\")"
  }
}

# ---------- API token ----------

# Lets the bot's receiver read items back, and nothing else.
resource "orbit_api_token" "home_bot" {
  name   = "home-bot receiver (read only)"
  grants = ["items.read"]
}

# ---------- Outputs ----------

output "view_slug" {
  description = "Slug of the board view."
  value       = orbit_view.house_jobs.slug
}

output "home_bot_signing_secret" {
  description = "Configure it in the receiver to verify Orbit-Signature. Kept in state."
  value       = orbit_person.home_bot.secret
  sensitive   = true
}

output "home_bot_token" {
  description = "API token for the receiver. Kept in state."
  value       = orbit_api_token.home_bot.token
  sensitive   = true
}

output "pulse_durable_name" {
  description = "Grant the Pulse client a durable consumer with this name on the rule's subject."
  value       = orbit_pulse_rule.sensor_alerts.durable_name
}
