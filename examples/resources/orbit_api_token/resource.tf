resource "orbit_api_token" "dashboard" {
  name       = "dashboard (read only)"
  grants     = ["items.read", "settings.read"]
  expires_at = "2027-12-31T00:00:00Z"
}

output "dashboard_token" {
  value     = orbit_api_token.dashboard.token
  sensitive = true
}
