terraform {
  required_version = ">= 1.6"
  required_providers {
    guix = {
      source = "SpartanWorks/guix"
    }
    tls = {
      source  = "hashicorp/tls"
      version = "~> 4.0"
    }
  }
}

provider "guix" {
  artifact_directory = "${path.root}/.guix-artifacts"
}

resource "tls_private_key" "management" {
  algorithm = "ED25519"
}

resource "tls_private_key" "host" {
  for_each  = toset(["controller", "worker"])
  algorithm = "ED25519"
}

locals {
  channels = file("${path.module}/channels-lock.scm")
  controller_configuration = templatefile("${path.module}/system.scm.tftpl", {
    hostname           = "controller"
    controller_address = "127.0.0.1"
  })
  worker_configuration = templatefile("${path.module}/system.scm.tftpl", {
    hostname           = "worker"
    controller_address = guix_machine.controller.ipv4_address
  })
}

resource "guix_sources" "shared" {
  source {
    filename = "management.pub"
    content  = tls_private_key.management.public_key_openssh
  }
}

resource "guix_secrets" "host" {
  for_each = tls_private_key.host
  secret_file {
    path    = "/etc/ssh/ssh_host_ed25519_key"
    content = each.value.private_key_openssh
  }
}

resource "guix_image" "controller" {
  name     = "controller"
  os       = local.controller_configuration
  channels = local.channels
  sources  = guix_sources.shared.path
  secrets  = guix_secrets.host["controller"].expression
}

resource "guix_machine" "controller" {
  host_name  = "controller.local"
  os         = local.controller_configuration
  channels   = local.channels
  sources    = guix_sources.shared.path
  secrets    = guix_secrets.host["controller"].expression
  depends_on = [guix_image.controller]
  ssh = {
    host_key    = tls_private_key.host["controller"].public_key_openssh
    private_key = tls_private_key.management.private_key_openssh
  }
}

resource "guix_image" "worker" {
  name     = "worker"
  os       = local.worker_configuration
  channels = local.channels
  sources  = guix_sources.shared.path
  secrets  = guix_secrets.host["worker"].expression
}

resource "guix_machine" "worker" {
  host_name  = "worker.local"
  os         = local.worker_configuration
  channels   = local.channels
  sources    = guix_sources.shared.path
  secrets    = guix_secrets.host["worker"].expression
  depends_on = [guix_image.worker]
  ssh = {
    host_key    = tls_private_key.host["worker"].public_key_openssh
    private_key = tls_private_key.management.private_key_openssh
  }
}

output "management_key" {
  value = {
    public_key  = tls_private_key.management.public_key_openssh
    fingerprint = tls_private_key.management.public_key_fingerprint_sha256
  }
}

output "addresses" {
  value = {
    controller = guix_machine.controller.ipv4_address
    worker     = guix_machine.worker.ipv4_address
  }
}

output "images" {
  value = {
    controller = guix_image.controller.artifact_path
    worker     = guix_image.worker.artifact_path
  }
}
