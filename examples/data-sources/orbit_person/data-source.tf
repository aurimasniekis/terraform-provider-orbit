# The token's own person.
data "orbit_person" "me" {
  handle = "me"
}

data "orbit_person" "home_bot" {
  handle = "@home-bot"
}
