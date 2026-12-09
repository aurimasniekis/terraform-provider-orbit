resource "orbit_label_key" "urgency" {
  key  = "urgency"
  name = "Urgency"
  type = "enum"
  icon = "flame"
  values = [
    { value = "high", name = "High", color = "urgent" },
    { value = "medium", name = "Medium", color = "time" },
    { value = "low", name = "Low" },
  ]
}

# A free-text key: the name defaults to "Project".
resource "orbit_label_key" "project" {
  key  = "project"
  icon = "folder"
}
