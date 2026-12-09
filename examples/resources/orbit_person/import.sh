# By handle (with or without @) or by id (per_…). The signing secret cannot be
# read back: secret stays null until the next rotation. The first apply after
# the import sends headers_wo when headers_wo_version is set, and rotates the
# secret when the configuration sets rotate.
terraform import orbit_person.home_bot @home-bot
