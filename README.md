# Guix Provider for OpenTofu

`SpartanWorks/guix` builds Guix System images and manages machines using mDNS
discovery and `guix deploy` operations.

This project is vibe-coded. I strongly advise against using it for anything serious until further notice.

| Resource | Purpose |
| --- | --- |
| [`guix_sources`](docs/resources/sources.md) | Stage reusable, binary-safe public sources |
| [`guix_secrets`](docs/resources/secrets.md) | Construct a reusable private secrets declaration |
| [`guix_image`](docs/resources/image.md) | Build and provision a bootable image |
| [`guix_machine`](docs/resources/machine.md) | Discover a running installation and reconcile its configuration |

## Requirements

- A Linux runner with OpenTofu >= 1.6, Guix, a working Guix daemon, and access to
  pinned channels and their build dependencies. Guix 1.5 is the integration target.
- `avahi-resolve-host-name`, a running Avahi daemon and D-Bus, and multicast
  connectivity to managed machines. Containers need access to these services and
  the local multicast network.
- Each machine runs Guix System with network access, Avahi, OpenSSH, and the
  management public key authorized. Pin its SSH host public key separately.
- Deployment uses root or passwordless sudo. Management keys must be unencrypted,
  supplied as `ssh.private_key` or `ssh.identity_file`. Secret provisioning needs
  an already privileged SSH user and remote coreutils, not remote Guile.
- Image provisioning supports ext2/3/4 and Btrfs. Ext filesystems prefer FUSE
  (`/dev/fuse` and working `fusermount3` or `fusermount`). Kernel mounting uses
  `pkexec` with a Polkit authentication agent for unprivileged callers.
- Install the [secrets channel](channel/README.md) on the runner and include it
  in each consumer's pinned channels when provisioning secrets. The extension
  is not required on the managed machine.

## Workflow

1. Pin channels to commits, for example with `guix describe -f channels`.
2. Stage supporting files with `guix_sources`; declare private files with
   `guix_secrets` when needed.
3. Configure each image or machine with its own channels, selected specification,
   architecture, and references to the reusable sources and secrets.
4. Build an image, manually flash its `artifact_path`, connect hardware and boot.
5. Apply the machine resource. The provider discovers its `.local` name, verifies
   pinned SSH, builds the desired system, provisions secrets and deploys if needed.

Images and machines are independent. Add `depends_on = [guix_image.<name>]` to
the machine if its initial apply should wait for image creation. While apply
waits, flash `.guix-artifacts/<name>/<image-id>/image` from another terminal.
The [two-host example](examples/two-hosts) demonstrates a controller's discovered
IP feeding a worker's image and machine configuration within one apply.

## Public sources

```hcl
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
  sources    = guix_sources.server.path
  os         = "(load \"hosts/server.scm\")"
  channels   = file("${path.module}/channels-lock.scm")
  image_type = "efi-raw"
}
```

`source` carries UTF-8 contents. `source_file` reads raw bytes during apply and
can reference files created by another resource in the same apply. Preserve the
relative tree required by imports and `local-file`. Names must be unique,
normalized relative paths. The top-level driver names `specification.scm`,
`configuration.scm`, `channels.scm`, `machines.scm`, and `identity` are reserved.

The computed `path` is an absolute, content-addressed directory under
`artifact_directory/sources`. Snapshots survive resource operations and are
shared and retained when a descriptor is destroyed. Keep this directory on
persistent runner storage. A missing snapshot removes the descriptor from state
so the next apply can restage it. Each consumer copies its snapshot into a
private operation workspace; generated drivers never mutate the shared tree.

File references are refreshed during create/update. Use explicit lifecycle
tracking for directory edits, including additions, removals and renames. Give
independently targeted hosts separate tracker resources so one targeted apply
does not consume another host's pending refresh. Descriptor identity is not a
build input: replacing a descriptor with identical bytes does not rebuild an
image or redeploy a machine.

Consumers also accept plain directory paths or `tar.gz` archive filenames in
`sources`. Archives contain the source tree at their root; links, special files,
duplicate names and escaping paths are rejected. Directory inputs contain regular
files. All supporting files participate in public input fingerprints, even if a
particular expression does not load every file. External mutable paths should
use explicit lifecycle triggers too.

## Specifications and connections

Each `guix_image` requires exactly one of `image` or `os`. Each `guix_machine`
requires exactly one of `machine` or `os`. These are Scheme expressions, supplied
inline, with `file()`/`templatefile()`, or through an explicit `(load "...")` or
`(@ (module) binding)`. Bare filenames are not automatically loaded. Guix checks
the resulting record type in the consumer's pinned channel environment.

With `os`, `guix_machine` constructs a managed SSH machine using the discovered
address, resource/provider SSH settings, and resource `system`. With `machine`,
its supplied managed-SSH connection, identity, session and deployment policies
are preserved. Resource SSH still controls reachability/system inspection and
private file provisioning. Keep private keys in SSH settings or private secrets
declarations rather than public specifications.

```hcl
resource "guix_machine" "server" {
  host_name = "server.local"
  sources   = guix_sources.server.path
  os        = "(load \"hosts/server.scm\")"
  channels  = file("${path.module}/channels-lock.scm")
  secrets   = guix_secrets.server.expression
  system    = "x86_64-linux"
  ssh = {
    host_key    = tls_private_key.host.public_key_openssh
    private_key = tls_private_key.management.private_key_openssh
  }
}
```

`image_type` is valid only with `os`. Omit it for pinned Guix's default, or set
an image-type name such as `efi-raw`. A native `image` determines its own layout.
Custom image types belong in pinned channels under `gnu/system/images`, and
custom platforms under `guix/platforms`. Adding a local source load path does not
register definitions for Guix's channel-profile discovery.

`system` defaults to `x86_64-linux`. Native foreign-system builds need emulation
or offloading. On images, `target = "aarch64-linux-gnu"` requests cross-compilation
with the runner's native build system; machines still build/deploy for `system`.

## Private file provisioning

```hcl
resource "guix_secrets" "server" {
  secret_file {
    path    = "/etc/ssh/ssh_host_ed25519_key"
    content = tls_private_key.host.private_key_openssh
    mode    = "0600"
  }
}
```

Use unique normalized absolute destinations. Modes default to `0600`. The
resource produces a sensitive `expression` without evaluating Scheme, building
an artifact or contacting a machine. Each consumer evaluates it only while
provisioning with its own pinned channels. Private declarations and data stay
outside public source snapshots and build fingerprints.

For native declarations, use `scheme` instead of `secret_file` blocks:

```hcl
resource "guix_secrets" "server" {
  scheme = file("${path.module}/secrets.scm")
}
```

```scheme
(use-modules (guix secrets))
(secrets
  (files (list (secret-file
                 (source "private/identity")
                 (destination "/etc/example/identity")))))
```

Consumers can also receive raw Scheme directly in `secrets`. Relative sources
and load expressions use the OpenTofu working directory; use absolute paths in
module-local templates. The channel supports inline strings/bytevectors or file
references, with no SOPS/age dependency. Generated keys and inline contents are
tracked naturally. Sensitive declarations, keys and SSH credentials remain in
OpenTofu state; temporary private workspaces are removed after the operation.

When secrets are configured, the provider runs `guix secrets image` after
building the clean image and `guix secrets deploy` after any required machine
reconfiguration. These commands install root-owned files; they do not activate
services or reconfigure systems. Parent directories created for private files use
`0700`. Writes reject symlink parents/leaves on images and are atomic per file.
Removing a declaration or destroying a resource does not delete already installed
remote files.

If image provisioning fails, including when the extension is missing, retain the
clean image and warn that declared files must be installed manually before
booting. Cancellation, deadlines, and failed running-machine provisioning remain
errors. Machine reconfiguration runs before provisioning; failed provisioning is
reported afterwards and does not advance state.

### External secret files

OpenTofu cannot observe files read only by Scheme. For image replacement, use
`terraform_data` with `input = filesha256(path)` and the image's
`lifecycle.replace_triggered_by`. For in-place machine provisioning as well,
include a revision comment in `guix_secrets.scheme`:

```hcl
resource "guix_secrets" "server" {
  scheme = <<-SCM
    ; identity revision: ${filesha256("${path.module}/private/identity")}
    ${file("${path.module}/secrets.scm")}
  SCM
}
```

The comment changes the declaration while preserving its Scheme meaning. Images
rebuild/reprovision; machines with unchanged public inputs only install files.
Reading contents with `file()` directly in a `secret_file` entry also tracks
changes, for files available during configuration evaluation. `depends_on` only
controls ordering; timestamps would cause work on every apply.

## Lifecycle and state

- Images retain identity when specifications, channels, public sources, image
  type, architecture, label, target or secrets change. Each successful update
  publishes a new generation before releasing the previous artifact and GC root.
- `base-image` is the resource's independent GC-root symlink to its clean Guix
  image. Adjacent `image` is a private mode-0600 provisioned copy, or a symlink
  to the clean image. Destroy releases only owned files and roots. Secret-only
  changes can reuse the cached clean derivation.
- Image refresh checks existence, permissions and references without hashing or
  building. `sha256` records the last completed build/provisioning checksum.
  Missing artifacts/roots are rebuilt on the next apply.
- Comparisons use last-applied public fingerprints, not the current contents of
  a previous mutable source path. Secret contents do not enter those fingerprints.
- Machines reconcile specification, channels, sources, architecture and SSH
  changes in place by running pinned `guix deploy` directly. Guix handles the
  necessary builds, deployment checks, activation and remote system generations.
  The provider does not run a preliminary `guix system build`, compare against a
  separately built expected system, or create local system GC roots.
- The selected OS's opt-in build policy applies during image construction and
  throughout deployment when the pinned channels include its implementation.
  Images retain their clean-image GC roots; deployed system generations are
  protected by Guix on the remote host.
- OpenTofu input changes determine when deployment runs. Unchanged inputs and
  timeout-only edits do not deploy. Secret-only changes install files without
  deploying again; initial create always runs deployment before provisioning.
- Refresh reports the observed system path and retains the path recorded after
  the last successful deployment. An out-of-band rollback updates the observation
  without scheduling deployment. A failed/interrupted deployment is retried by
  invoking `guix deploy` again; existing store outputs can be reused by Guix.
- After the read timeout, an unreachable machine is absent and removed from
  state. The next apply waits for it again. Authentication failures, host-key
  mismatches, malformed responses, cancellation and broken discovery tooling
  report errors and preserve state.
- Destroying a machine only forgets it; it does not shut down, wipe or uninstall
  the host. Legacy local system roots from older provider versions are no longer
  used or managed.

New-machine plans check mDNS and warn when manual commissioning is needed.
Discovery failures are reported separately. Apply logs commissioning guidance at
INFO level; an image path is available on its independent image resource.

### Operation deadlines

```hcl
timeouts = {
  create = "4h"
  update = "4h"
  read   = "30s"
}
```

Image defaults are `2h`, `2h`, `30s`; machine defaults are `45m`, `30m`, `30s`.
Durations must be positive. Timeout-only edits do not rebuild. Rebuilds use
`.guix-artifacts/<name>/<id>/<generation>/image`; always flash the current
`artifact_path`. Failed/timed-out updates retain the previous artifact.
Explicit replacements use the create deadline.

### Import

Configure provider SSH, including the machine's pinned host key, then run:

```shell
tofu import guix_machine.controller controller.local
```

The machine must be reachable. Declare its channels, selected specification and
correct system in configuration; import adopts the observed installation without
inferring its desired configuration. Images and declarations are created from
configuration rather than imported.

## Development

Use Go >= 1.26.0 and OpenTofu on PATH. The Terraform Plugin Framework and provider
protocol support both OpenTofu and Terraform.

```shell
go install .
go test ./...
make testacc
go vet ./...
make test-channel
make generate
```

Acceptance tests run real OpenTofu against injected Guix/discovery/SSH backends,
without hardware. They cover discovery, import, observation-only refresh,
dependent images, deadlines, independent artifacts, binary staging, secrets,
source refresh and targeted isolation. `TF_ACC=1 go test ./internal/provider` defaults to `tofu` and
`registry.opentofu.org/spartanworks/guix`. `TOFU` selects another OpenTofu binary.
Documentation generation uses OpenTofu and does not download Terraform.

To run a Terraform compatibility check, set `TF_ACC_TERRAFORM_PATH` and
`TF_ACC_PROVIDER_HOST=registry.terraform.io`. The upstream test library retains
its `TF_ACC_*` environment names. Real build/SSH tests are opt-in; see
`internal/guix/integration_test.go` and `internal/remote/ssh_test.go`.

Evaluate generated definitions without building or contacting a host:

```shell
GUIX_EVALUATION=1 go test ./internal/guix -run Specification
```

These checks use installed Guix and cover inline/file-loaded specifications,
relative assets, native machine connections and OS-generated SSH machines.

For local development, set `TF_CLI_CONFIG_FILE` to a file containing:

```hcl
provider_installation {
  dev_overrides {
    "registry.opentofu.org/spartanworks/guix" = "/absolute/path/to/go/bin"
  }
  direct {}
}
```

Use `go env GOBIN`, or `go env GOPATH` followed by `/bin`, for the installed binary
directory. Development overrides load local binaries without registry publication;
initialize other providers separately when this provider is unpublished.

## Subprocess logs and architecture

Set the provider's `guix_command` to override the local Guix executable and add
prefix arguments. It defaults to `guix`:

```hcl
provider "guix" {
  guix_command = "/opt/guix/bin/guix"
}
```

The override replaces only the command prefix for local Guix operations,
including image builds, deployments and secrets provisioning. The prefix is
interpreted by `/bin/sh`, with the provider's existing arguments appended
unchanged. Resource channels still select the pinned time-machine environment.
For a path containing spaces, quote the executable, for example
`guix_command = "\"/opt/custom guix/bin/guix\""`.

Guix subprocess stdout/stderr stream as INFO logs. Image builds request
`--verbosity=3`. Enable `TF_LOG_PROVIDER=INFO` or set `TF_LOG=INFO` and
`TF_LOG_PATH` to capture them. Private secrets subprocess output and command
arguments are not logged.

- `internal/provider`: schemas and resource lifecycles.
- `internal/guix`: pinned commands, source isolation, artifacts and provisioning.
- `internal/discovery`: `Resolver`, implemented with Avahi.
- `internal/remote`: native Go SSH inspection with pinned host keys.
