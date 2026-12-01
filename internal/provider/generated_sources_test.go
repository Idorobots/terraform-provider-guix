// SPDX-License-Identifier: MPL-2.0
package provider

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	testresource "github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

func TestAccApplyGeneratedSourceFile(t *testing.T) {
	client, _ := fakeClient(t)
	generated := filepath.Join(t.TempDir(), "generated")
	command := fmt.Sprintf("python3 -c 'from pathlib import Path; Path(%q).write_bytes(bytes([0,255,254]))'", generated)
	config := fmt.Sprintf(`
provider "guix" { artifact_directory = %q }
resource "terraform_data" "generated" {
 input = %q
 provisioner "local-exec" { command = %q }
}
resource "guix_sources" "generated" {
 source_file {
  filename = "generated.bin"
  path = terraform_data.generated.output
 }
}
resource "guix_image" "generated" {
 os = "OS"
 channels = "pinned"
 sources = guix_sources.generated.path
}
`, client.ArtifactDirectory, generated, command)
	testresource.Test(t, testresource.TestCase{ProtoV6ProviderFactories: factories(client), Steps: []testresource.TestStep{
		{Config: config, Check: func(state *terraform.State) error {
			stage := state.RootModule().Resources["guix_sources.generated"].Primary.Attributes["path"]
			got, err := os.ReadFile(filepath.Join(stage, "generated.bin"))
			if err != nil || !bytes.Equal(got, []byte{0, 255, 254}) {
				return fmt.Errorf("apply-generated binary was not staged: %v", err)
			}
			return nil
		}},
		{Config: config, PlanOnly: true, ExpectNonEmptyPlan: false},
	}})
}
