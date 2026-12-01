resource "terraform_data" "source_revision" {
  input = sha256(jsonencode({
    for filename in fileset("${path.module}/hosts", "**") :
    filename => filesha256("${path.module}/hosts/${filename}")
  }))
}

resource "guix_sources" "server" {
  source {
    filename = "hosts/management.pub"
    content  = tls_private_key.management.public_key_openssh
  }
  source_file {
    filename = "hosts/server.scm"
    path     = "${path.module}/hosts/server.scm"
  }
  source_file {
    filename = "hosts/splash.png"
    path     = "${path.module}/hosts/splash.png"
  }
  lifecycle {
    replace_triggered_by = [terraform_data.source_revision]
  }
}

resource "guix_image" "server" {
  sources  = guix_sources.server.path
  os       = "(load \"hosts/server.scm\")"
  channels = file("${path.module}/channels-lock.scm")
}
