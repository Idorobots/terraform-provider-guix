provider "guix" {
  artifact_directory = "${path.root}/.guix-artifacts"

  # Optional: override the local Guix command.
  # guix_command = "/opt/guix/bin/guix"
}
