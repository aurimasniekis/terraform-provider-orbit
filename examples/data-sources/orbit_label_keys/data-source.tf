data "orbit_label_keys" "all" {}

output "label_keys" {
  value = data.orbit_label_keys.all.keys
}
