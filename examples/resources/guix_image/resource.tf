resource "guix_sources" "server" {
  source {
    filename = "management.pub"
    content  = tls_private_key.management.public_key_openssh
  }
  source_file {
    filename = "system.scm"
    path     = "${path.module}/system.scm"
  }
}

resource "guix_image" "server" {
  name       = "server"
  sources    = guix_sources.server.path
  os         = "(load \"system.scm\")"
  channels   = file("${path.module}/channels-lock.scm")
  image_type = "efi-raw"
  system     = "x86_64-linux"

  timeouts = {
    create = "4h"
    update = "4h"
    read   = "30s"
  }
}

# A native image defines its own layout; image_type is only valid with os.
resource "guix_image" "from_image_specification" {
  name     = "image-specification"
  sources  = guix_sources.server.path
  channels = file("${path.module}/channels-lock.scm")
  image    = <<-SCM
    (use-modules (gnu image) (gnu system image))
    (os->image (load "system.scm") #:type efi-raw-image-type)
  SCM
}
