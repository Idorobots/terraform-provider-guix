resource "guix_secrets" "server" {
  secret_file {
    path    = "/etc/ssh/ssh_host_ed25519_key"
    content = tls_private_key.host.private_key_openssh
    mode    = "0600"
  }
}

# Raw Scheme can also reference a declaration exported by a pinned channel.
resource "guix_secrets" "from_scheme" {
  scheme = "(@ (private host) host-secrets)"
}

resource "guix_image" "server" {
  os       = file("${path.module}/system.scm")
  channels = file("${path.module}/channels-lock.scm")
  secrets  = guix_secrets.server.expression
}
