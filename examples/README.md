# Examples

- [`two-hosts`](two-hosts): complete controller → discovered IP → worker image →
  worker host workflow with `tls_private_key` management authentication.
- [`resources/guix_image`](resources/guix_image): image build.
- [`resources/guix_machine`](resources/guix_machine): machine reconciliation and import.
- [`resources/guix_sources`](resources/guix_sources): reusable binary-safe sources.
- [`resources/guix_secrets`](resources/guix_secrets): private declarations.

`provider/provider.tf` and `resources/*/resource.tf` are also used to generate the
provider's schema reference documentation.
