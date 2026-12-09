data "orbit_views" "all" {}

output "custom_views" {
  value = [for v in data.orbit_views.all.views : v.slug if !v.system]
}
