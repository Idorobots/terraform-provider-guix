// SPDX-License-Identifier: MPL-2.0
package provider

import (
	"fmt"
	"regexp"
	"testing"

	testresource "github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

func TestAccInvalidSources(t *testing.T) {
	client, _ := fakeClient(t)
	for _, name := range []string{"configuration.scm", "../escape", "/absolute"} {
		testresource.Test(t, testresource.TestCase{ProtoV6ProviderFactories: factories(client), Steps: []testresource.TestStep{{Config: fmt.Sprintf(`
resource "guix_sources" "invalid" {
 source {
  filename = %q
  content = "public"
 }
}
`, name), ExpectError: regexp.MustCompile("relative source path")}}})
	}
	testresource.Test(t, testresource.TestCase{ProtoV6ProviderFactories: factories(client), Steps: []testresource.TestStep{{Config: `
resource "guix_sources" "invalid" {
 source {
  filename = "duplicate"
  content = "one"
 }
 source {
  filename = "duplicate"
  content = "two"
 }
}
`, ExpectError: regexp.MustCompile("Duplicate source filename")}}})
}

func TestAccNativeImageRejectsImageType(t *testing.T) {
	client, _ := fakeClient(t)
	testresource.Test(t, testresource.TestCase{ProtoV6ProviderFactories: factories(client), Steps: []testresource.TestStep{{Config: `
resource "guix_image" "invalid" {
 image = "native image"
 channels = "pinned"
 image_type = "efi-raw"
}
`, ExpectError: regexp.MustCompile("Conflicting image type")}}})
}
