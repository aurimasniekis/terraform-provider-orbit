# A confidential client: Orbit generates the secret and returns it only on
# create and rotation. It is kept in state as the sensitive client_secret.
resource "orbit_oauth_client" "dashboard" {
  client_name   = "Home dashboard"
  client_uri    = "https://dashboard.example.com"
  redirect_uris = ["https://dashboard.example.com/oauth/callback"]

  token_endpoint_auth_method = "client_secret_basic"

  # Leave scopes out for a snapshot of the server's allowed scopes, or list them.
  scopes = ["items.read", "items.write"]

  # Change any value to rotate the secret; the old one stops working at once.
  rotate = { generation = "2027-01" }
}

# A public client (the default) has no secret: for apps that cannot keep one.
resource "orbit_oauth_client" "cli" {
  client_name   = "Orbit CLI helper"
  redirect_uris = ["http://127.0.0.1:8765/callback"]
}

output "dashboard_client_id" {
  value = orbit_oauth_client.dashboard.client_id
}

output "dashboard_client_secret" {
  value     = orbit_oauth_client.dashboard.client_secret
  sensitive = true
}
