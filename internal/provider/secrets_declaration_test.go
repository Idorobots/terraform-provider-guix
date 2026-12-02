// SPDX-License-Identifier: MPL-2.0
package provider

import (
	"fmt"
	testresource "github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"regexp"
	"strings"
	"testing"
)

func TestAccSecretsDeclarations(t *testing.T) {
	client, backend := fakeClient(t)
	config := func(declaration string) string {
		return fmt.Sprintf(`
provider "guix" { artifact_directory = %q }
resource "guix_secrets" "test" {
 %s
}
resource "guix_image" "test" {
 os = "system"
 channels = "pinned"
 secrets = guix_secrets.test.expression
}
`, client.ArtifactDirectory, declaration)
	}
	check := func(fragment string, builds int) testresource.TestCheckFunc {
		return func(state *terraform.State) error {
			declaration := state.RootModule().Resources["guix_secrets.test"].Primary.Attributes["expression"]
			if !strings.Contains(declaration, fragment) || backend.builds != builds {
				return fmt.Errorf("secrets declaration or provisioning count mismatch")
			}
			if state.RootModule().Resources["guix_image.test"].Primary.Attributes["secrets"] != declaration {
				return fmt.Errorf("secrets expression not passed to image")
			}
			return nil
		}
	}
	testresource.Test(t, testresource.TestCase{ProtoV6ProviderFactories: factories(client), Steps: []testresource.TestStep{
		{Config: config(`scheme = "(@ (private host) host-secrets)"`), Check: check("(@ (private host) host-secrets)", 1)},
		{Config: config(`secret_file {
 path = "/root/.config/sops/age/keys.txt"
 content = "private\nquoted\"payload"
 mode = "0400"
}`), Check: check("(mode #o400)", 2)},
		{Config: config(`secret_file {
 path = "/etc/private"
 content = "updated"
}`), Check: check("(mode #o600)", 3)},
	}})
	for _, declaration := range []string{"", `scheme = "(secrets)"
secret_file {
 path = "/etc/private"
 content = "private"
}`} {
		testresource.Test(t, testresource.TestCase{ProtoV6ProviderFactories: factories(client), Steps: []testresource.TestStep{{Config: config(declaration), ExpectError: regexp.MustCompile("(Missing|Conflicting) secrets declaration")}}})
	}
}
