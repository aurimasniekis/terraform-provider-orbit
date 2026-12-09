data "orbit_view_folders" "all" {}

# Folders shared with the token's user, at the top of the share.
output "shared_with_me" {
  value = [for f in data.orbit_view_folders.all.folders : f.name if f.share_root]
}
