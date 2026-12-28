# The token's own person: Orbit refuses to share a folder with the token's own user, so it is left out.
data "orbit_person" "me" {
  handle = "me"
}

data "orbit_people" "humans" {
  kind = "human"
}

# A top-level folder shared read-only with the household.
resource "orbit_view_folder" "home" {
  name        = "Home"
  icon        = "home"
  description = "Views for the household"
  shared_with = [for p in data.orbit_people.humans.people : p.user_id if p.user_id != "" && p.user_id != data.orbit_person.me.user_id]
}

# A subfolder: it and everything in it is shared with the same people.
resource "orbit_view_folder" "kitchen" {
  name      = "Kitchen"
  parent_id = orbit_view_folder.home.id
}

# File a view in a folder. Leave folder_id out to leave its placement alone.
resource "orbit_view" "groceries" {
  name      = "Groceries"
  filter    = "\"groceries\" in tags"
  folder_id = orbit_view_folder.kitchen.id
}
