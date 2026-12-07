// SPDX-License-Identifier: MPL-2.0
package provider

import (
	"testing"

	"github.com/SpartanWorks/terraform-provider-guix/internal/guix"
	frameworkprovider "github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func TestProviderGuixCommand(t *testing.T) {
	for _, tc := range []struct {
		name    string
		command types.String
		want    string
	}{
		{"default", types.StringNull(), "guix"},
		{"override", types.StringValue("env guix"), "env guix"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &GuixProvider{}
			var schema frameworkprovider.SchemaResponse
			p.Schema(t.Context(), frameworkprovider.SchemaRequest{}, &schema)
			sshAttribute, ok := schema.Schema.Attributes["ssh"]
			if !ok {
				t.Fatal("missing ssh attribute")
			}
			sshType, ok := sshAttribute.GetType().(types.ObjectType)
			if !ok {
				t.Fatal("SSH schema is not an object")
			}
			state := tfsdk.State{Schema: schema.Schema}
			model := ProviderModel{
				ArtifactDirectory: types.StringValue(t.TempDir()),
				GuixCommand:       tc.command,
				SSH:               types.ObjectNull(sshType.AttrTypes),
			}
			if diagnostics := state.Set(t.Context(), model); diagnostics.HasError() {
				t.Fatal(diagnostics)
			}
			var response frameworkprovider.ConfigureResponse
			p.Configure(t.Context(), frameworkprovider.ConfigureRequest{
				Config: tfsdk.Config{Schema: schema.Schema, Raw: state.Raw},
			}, &response)
			if response.Diagnostics.HasError() {
				t.Fatal(response.Diagnostics)
			}
			configured, ok := response.ResourceData.(*Client)
			if !ok {
				t.Fatalf("unexpected resource data type %T", response.ResourceData)
			}
			client, ok := configured.Guix.(guix.Client)
			if !ok {
				t.Fatalf("unexpected backend type %T", configured.Guix)
			}
			runner, ok := client.Runner.(guix.ExecRunner)
			if !ok {
				t.Fatalf("unexpected runner type %T", client.Runner)
			}
			if got := runner.GuixCommand; got != tc.want {
				t.Fatalf("Guix command = %q, want %q", got, tc.want)
			}
		})
	}
}
