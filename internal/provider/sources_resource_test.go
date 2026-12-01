// SPDX-License-Identifier: MPL-2.0
package provider

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/SpartanWorks/terraform-provider-guix/internal/guix"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflogtest"
	testresource "github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

func objectAttributeTypes(t *testing.T, value attr.Type) map[string]attr.Type {
	t.Helper()
	object, ok := value.(types.ObjectType)
	if !ok {
		t.Fatal("expected an object attribute type")
	}
	return object.AttrTypes
}
func testSources(t *testing.T) types.String {
	t.Helper()
	path, err := guix.StageSources(t.TempDir(), map[string]string{"asset": "public asset"})
	if err != nil {
		t.Fatal(err)
	}
	return types.StringValue(path)
}
func TestConsumerSourceSelection(t *testing.T) {
	for _, preferred := range []string{"image", "machine"} {
		for _, tc := range []struct {
			name           string
			os, selected   types.String
			kind           string
			known, invalid bool
		}{
			{"os", types.StringValue("OS"), types.StringNull(), "os", true, false},
			{"native", types.StringNull(), types.StringValue("native"), preferred, true, false},
			{"unknown native", types.StringNull(), types.StringUnknown(), preferred, false, false},
			{"unknown OS", types.StringUnknown(), types.StringNull(), "os", false, false},
			{"unknown nullable OS", types.StringUnknown(), types.StringValue("native"), preferred, false, false},
			{"missing", types.StringNull(), types.StringNull(), preferred, false, true},
			{"conflict", types.StringValue("OS"), types.StringValue("native"), preferred, false, true},
		} {
			t.Run(preferred+"/"+tc.name, func(t *testing.T) {
				s, known, d := consumerSource(types.StringNull(), types.StringValue("pinned"), types.StringValue("aarch64-linux"), tc.os, tc.selected, preferred)
				if known != tc.known || d.HasError() != tc.invalid || s.Kind != tc.kind {
					t.Fatalf("kind=%s known=%t diagnostics=%v", s.Kind, known, d)
				}
			})
		}
	}
}
func TestMachineCommissioningInfoLog(t *testing.T) {
	client, backend := fakeClient(t)
	r := &MachineResource{client: client}
	state := hostState(t, r)
	var model MachineModel
	if d := state.Get(t.Context(), &model); d.HasError() {
		t.Fatal(d)
	}
	client.SSH = types.ObjectValueMust(objectAttributeTypes(t, sshSchema().GetType()), map[string]attr.Value{
		"host_key": types.StringValue("fake host key"), "private_key": types.StringValue("fake management key"),
		"identity_file": types.StringNull(), "user": types.StringNull(), "port": types.Int64Null(),
	})
	var logs bytes.Buffer
	if d := r.reconcile(tflogtest.RootLogger(t.Context(), &logs), &model, "create"); d.HasError() {
		t.Fatal(d)
	}
	s, _, _ := model.source()
	if backend.observed != desired(s) {
		t.Fatal("deployed the wrong inputs")
	}
	entries, err := tflogtest.MultilineJSONDecode(&logs)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry["@message"] == "Waiting for manually commissioned Guix host" && entry["@level"] == "info" && entry["instructions"] != "" && entry["image_path"] == nil {
			return
		}
	}
	t.Fatal("missing independent machine commissioning INFO log")
}
func TestAccIndependentConsumers(t *testing.T) {
	client, backend := fakeClient(t)
	config := func(image, machine, channels, asset, system string) string {
		return fmt.Sprintf(`
provider "guix" {
 artifact_directory = %q
 ssh = { host_key = "host key", private_key = "management key" }
}
resource "guix_sources" "server" {
 source {
  filename = "asset"
  content = %q
 }
}
resource "guix_image" "server" {
 image = %q
 channels = %q
 sources = guix_sources.server.path
}
resource "guix_machine" "server" {
 host_name = "server.local"
 machine = %q
 channels = %q
 sources = guix_sources.server.path
 system = %q
}
`, client.ArtifactDirectory, asset, image, channels, machine, channels, system)
	}
	var id string
	check := func(builds, deployments int) testresource.TestCheckFunc {
		return func(state *terraform.State) error {
			sources := state.RootModule().Resources["guix_sources.server"].Primary
			if id == "" {
				id = sources.ID
			}
			if sources.ID != id {
				return fmt.Errorf("source update replaced descriptor identity")
			}
			backend.mu.Lock()
			defer backend.mu.Unlock()
			if backend.builds != builds || backend.deployments != deployments {
				return fmt.Errorf("builds=%d deployments=%d; want %d %d", backend.builds, backend.deployments, builds, deployments)
			}
			return nil
		}
	}
	testresource.Test(t, testresource.TestCase{ProtoV6ProviderFactories: factories(client), Steps: []testresource.TestStep{
		{Config: config("image-v1", "machine-v1", "channels-v1", "asset-v1", "x86_64-linux"), Check: check(1, 1)},
		{Config: config("image-v2", "machine-v1", "channels-v1", "asset-v1", "x86_64-linux"), Check: check(2, 1)},
		{Config: config("image-v2", "machine-v2", "channels-v1", "asset-v1", "x86_64-linux"), Check: check(2, 2)},
		{Config: config("image-v2", "machine-v2", "channels-v1", "asset-v2", "x86_64-linux"), Check: check(3, 3)},
		{Config: config("image-v2", "machine-v2", "channels-v2", "asset-v2", "x86_64-linux"), Check: check(4, 4)},
		{Config: config("image-v2", "machine-v2", "channels-v2", "asset-v2", "aarch64-linux"), Check: check(4, 5)},
		{Config: config("image-v2", "machine-v2", "channels-v2", "asset-v2", "aarch64-linux"), PlanOnly: true, ExpectNonEmptyPlan: false},
	}})
}
func TestAccSourcesBinaryAndRecovery(t *testing.T) {
	client, backend := fakeClient(t)
	binary := filepath.Join(t.TempDir(), "binary")
	want := []byte{0, 0xff, 0xfe, 0x80, '\n'}
	if err := os.WriteFile(binary, want, 0600); err != nil {
		t.Fatal(err)
	}
	config := fmt.Sprintf(`
provider "guix" { artifact_directory = %q }
resource "guix_sources" "test" {
 source {
  filename = "module.scm"
  content = "public"
 }
 source_file {
  filename = "assets/binary"
  path = %q
 }
}
resource "guix_image" "test" {
 os = "system"
 channels = "pinned"
 sources = guix_sources.test.path
}
`, client.ArtifactDirectory, binary)
	var stage string
	check := func(state *terraform.State) error {
		stage = state.RootModule().Resources["guix_sources.test"].Primary.Attributes["path"]
		got, err := os.ReadFile(filepath.Join(stage, "assets/binary"))
		if err != nil || !bytes.Equal(got, want) {
			return fmt.Errorf("binary source corrupted: %v", err)
		}
		if backend.builds != 1 {
			return fmt.Errorf("source recovery rebuilt an unchanged image")
		}
		return nil
	}
	testresource.Test(t, testresource.TestCase{ProtoV6ProviderFactories: factories(client), Steps: []testresource.TestStep{
		{Config: config, Check: check},
		{Config: config, PreConfig: func() {
			if err := os.RemoveAll(stage); err != nil {
				t.Fatal(err)
			}
		}, Check: check},
	}})
}
func TestAccInvalidConsumerSpecifications(t *testing.T) {
	client, _ := fakeClient(t)
	for _, kind := range []string{"image", "machine"} {
		extra := ""
		if kind == "machine" {
			extra = `host_name = "server.local"`
		}
		for _, tc := range []struct{ fields, error string }{
			{"", "Missing Guix specification"},
			{fmt.Sprintf("os = \"OS\"\n%s = \"native\"", kind), "Conflicting Guix specifications"},
		} {
			testresource.Test(t, testresource.TestCase{ProtoV6ProviderFactories: factories(client), Steps: []testresource.TestStep{{Config: fmt.Sprintf("resource \"guix_%s\" \"test\" {\nchannels = \"pinned\"\n%s\n%s\n}", kind, extra, tc.fields), ExpectError: regexp.MustCompile(tc.error)}}})
		}
	}
}
func TestImageMutableSourcesCompareAppliedDigest(t *testing.T) {
	client, _ := fakeClient(t)
	r := &ImageResource{client: client}
	state := createTestImage(t, r, false)
	var old ImageModel
	if d := state.Get(t.Context(), &old); d.HasError() {
		t.Fatal(d)
	}
	if err := os.Chmod(filepath.Join(old.Sources.ValueString(), "asset"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(old.Sources.ValueString(), "asset"), []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if !imageInputsChanged(t.Context(), old, old) {
		t.Fatal("mutable source change lost by rereading the old path")
	}
}
