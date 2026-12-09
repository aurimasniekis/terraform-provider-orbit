terraform {
  required_providers {
    orbit = {
      source = "aurimasniekis/orbit"
    }
  }
}

# The URL and token usually come from the environment:
#   export ORBIT_URL=https://orbit.example.com
#   export ORBIT_TOKEN=orb_...
provider "orbit" {
  request_timeout = "30s"
}
