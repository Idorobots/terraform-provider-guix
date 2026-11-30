// SPDX-License-Identifier: MPL-2.0
package provider

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	testresource "github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

func TestAccBlueprintDirectoryRefreshWithImageTarget(t *testing.T) {
	client, backend := fakeClient(t)
	directory := t.TempDir()
	source := filepath.Join(directory, "host.scm")
	write := func(name, contents string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(directory, name), []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("host.scm", "version-one")
	// Create both descriptors first, then refresh only the image's dependencies.
	t.Setenv("TF_CLI_ARGS_plan", "-target=guix_image.server -target=guix_blueprint.sibling")
	config := fmt.Sprintf(`
provider "guix" { artifact_directory = %q }
locals {
  source_directory = %q
  source_digest = sha256(jsonencode({
    for filename in fileset(local.source_directory, "**") :
    filename => filesha256("${local.source_directory}/${filename}")
  }))
}
resource "terraform_data" "guix_sources" { input = local.source_digest }
resource "terraform_data" "sibling_sources" { input = local.source_digest }
resource "guix_blueprint" "server" {
  image = "(@ (infra guix host) host-image)"
  channels = "pinned"
  source_files = { "host.scm" = file(%q) }
  lifecycle { replace_triggered_by = [terraform_data.guix_sources] }
}
resource "guix_image" "server" { blueprint = guix_blueprint.server }
resource "guix_blueprint" "sibling" {
  channels = "pinned"
  lifecycle { replace_triggered_by = [terraform_data.sibling_sources] }
}
`, client.ArtifactDirectory, directory, source)
	var blueprintID, imageID, siblingID string
	check := func(builds int) testresource.TestCheckFunc {
		return func(state *terraform.State) error {
			resources := state.RootModule().Resources
			blueprint := resources["guix_blueprint.server"].Primary
			image := resources["guix_image.server"].Primary
			if resources["terraform_data.guix_sources"] == nil || resources["terraform_data.sibling_sources"] == nil {
				return fmt.Errorf("missing per-blueprint source tracker")
			}
			if siblingID == "" {
				siblingID = resources["guix_blueprint.sibling"].Primary.ID
			}
			if resources["guix_blueprint.sibling"].Primary.ID != siblingID {
				return fmt.Errorf("image-only targeting replaced an unrelated blueprint")
			}
			if blueprint.ID == blueprintID {
				return fmt.Errorf("source directory change did not replace the blueprint")
			}
			blueprintID = blueprint.ID
			if imageID == "" {
				imageID = image.ID
			}
			if image.ID != imageID {
				return fmt.Errorf("image was replaced instead of updated")
			}
			if blueprint.Attributes["image"] != "(@ (infra guix host) host-image)" {
				return fmt.Errorf("module reference changed during refresh")
			}
			backend.mu.Lock()
			defer backend.mu.Unlock()
			if backend.builds != builds {
				return fmt.Errorf("image builds=%d; want %d", backend.builds, builds)
			}
			return nil
		}
	}
	replacement := testresource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
		plancheck.ExpectResourceAction("guix_blueprint.server", plancheck.ResourceActionDestroyBeforeCreate),
		plancheck.ExpectResourceAction("guix_image.server", plancheck.ResourceActionUpdate),
	}}
	testresource.Test(t, testresource.TestCase{ProtoV6ProviderFactories: factories(client), Steps: []testresource.TestStep{
		{Config: config, Check: check(1)},
		{Config: config, PreConfig: func() { t.Setenv("TF_CLI_ARGS_plan", "-target=guix_image.server") }, PlanOnly: true, ExpectNonEmptyPlan: false},
		{Config: config, PreConfig: func() { write("host.scm", "version-two") }, ConfigPlanChecks: replacement, Check: check(2)},
		{Config: config, PlanOnly: true, ExpectNonEmptyPlan: false},
		// Unbundled files change the descriptor fingerprint, not Guix build inputs.
		{Config: config, PreConfig: func() { write("support.scm", "support") }, ConfigPlanChecks: replacement, Check: check(2)},
		{Config: config, PreConfig: func() {
			if err := os.Rename(filepath.Join(directory, "support.scm"), filepath.Join(directory, "renamed.scm")); err != nil {
				t.Fatal(err)
			}
		}, ConfigPlanChecks: replacement, Check: check(2)},
		{Config: config, PreConfig: func() {
			if err := os.Remove(filepath.Join(directory, "renamed.scm")); err != nil {
				t.Fatal(err)
			}
		}, ConfigPlanChecks: replacement, Check: check(2)},
		{Config: config, PlanOnly: true, ExpectNonEmptyPlan: false},
		// Refreshing server's tracker must not consume sibling's pending change.
		{Config: config, PreConfig: func() { t.Setenv("TF_CLI_ARGS_plan", "-target=guix_blueprint.sibling") }, ConfigPlanChecks: testresource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
			plancheck.ExpectResourceAction("guix_blueprint.sibling", plancheck.ResourceActionDestroyBeforeCreate),
		}}, Check: func(state *terraform.State) error {
			resources := state.RootModule().Resources
			if resources["guix_blueprint.sibling"].Primary.ID == siblingID {
				return fmt.Errorf("targeted apply consumed the sibling's pending source refresh")
			}
			if resources["guix_blueprint.server"].Primary.ID != blueprintID {
				return fmt.Errorf("refreshing sibling replaced server")
			}
			backend.mu.Lock()
			defer backend.mu.Unlock()
			if backend.builds != 2 {
				return fmt.Errorf("refreshing a descriptor rebuilt an unrelated image")
			}
			return nil
		}},
		{Config: config, PlanOnly: true, ExpectNonEmptyPlan: false},
	}})
}
