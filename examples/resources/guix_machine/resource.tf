resource "guix_machine" "server" {
  host_name = "server.local"
  sources   = guix_sources.server.path
  secrets   = guix_secrets.server.expression
  os        = file("${path.module}/system.scm")
  channels  = file("${path.module}/channels-lock.scm")
  system    = "x86_64-linux"

  ssh = {
    user        = "root"
    host_key    = var.server_host_public_key
    private_key = tls_private_key.management.private_key_openssh
  }

  timeouts = {
    create = "45m"
    read   = "30s"
    update = "30m"
  }
}
