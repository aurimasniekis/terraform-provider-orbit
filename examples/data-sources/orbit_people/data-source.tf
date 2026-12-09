data "orbit_people" "bots" {
  kind = "webhook"
}

output "bot_handles" {
  value = data.orbit_people.bots.handles
}
