data "orbit_label_key" "urgency" {
  key = "urgency"
}

output "urgency_values" {
  value = [for v in data.orbit_label_key.urgency.values : v.value]
}
