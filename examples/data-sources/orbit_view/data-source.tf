data "orbit_view" "inbox" {
  slug = "inbox"
}

output "inbox_count" {
  value = data.orbit_view.inbox.item_count
}
