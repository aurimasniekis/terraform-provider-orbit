data "orbit_view_folder" "home" {
  name = "Home"
}

output "home_view_count" {
  value = data.orbit_view_folder.home.view_count
}
