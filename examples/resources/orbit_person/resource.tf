variable "home_assistant_api_key" {
  type      = string
  sensitive = true
}

resource "orbit_person" "home_bot" {
  handle       = "home-bot"
  display_name = "Home automation"
  icon         = "bot"
  url          = "https://hooks.example.com/orbit"
  when         = "labels.room != nil"

  # Write-only (Terraform 1.11+): never stored in plan or state.
  headers_wo         = { "X-Api-Key" = var.home_assistant_api_key }
  headers_wo_version = 1

  # Change any value to rotate the signing secret.
  rotate = { generation = "2027-01" }
}

output "home_bot_secret" {
  value     = orbit_person.home_bot.secret
  sensitive = true
}
