data "orbit_integrations_status" "now" {}

check "telegram_linked" {
  assert {
    condition     = data.orbit_integrations_status.now.telegram.linked
    error_message = "No Telegram chat is linked: reminders will not reach your phone."
  }
}
