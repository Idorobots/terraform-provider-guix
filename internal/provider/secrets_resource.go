// SPDX-License-Identifier: MPL-2.0
package provider

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/SpartanWorks/terraform-provider-guix/internal/guix"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func secretsSchema() schema.StringAttribute {
	return schema.StringAttribute{Optional: true, Sensitive: true, MarkdownDescription: "Private Scheme secrets declaration, normally guix_secrets.<name>.expression. Evaluated only during provisioning, in the consumer's pinned channels, outside public Guix build inputs. Relative load/source paths use the OpenTofu working directory; use absolute paths for module-local files.", Validators: []validator.String{stringCheck("nonempty string")}}
}
func hasSecrets(value types.String) bool { return !value.IsNull() }
func consumerSecrets(value types.String) (guix.SecretConfiguration, bool, diag.Diagnostics) {
	return guix.SecretConfiguration{Expression: value.ValueString()}, !value.IsUnknown(), nil
}

type SecretsResource struct{}
type SecretsModel struct {
	ID         types.String `tfsdk:"id"`
	Scheme     types.String `tfsdk:"scheme"`
	SecretFile types.List   `tfsdk:"secret_file"`
	Expression types.String `tfsdk:"expression"`
}
type SecretFileModel struct {
	Path    types.String `tfsdk:"path"`
	Content types.String `tfsdk:"content"`
	Mode    types.String `tfsdk:"mode"`
}

func NewSecretsResource() resource.Resource { return &SecretsResource{} }
func (*SecretsResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_secrets"
}
func (*SecretsResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	scheme := secretsSchema()
	scheme.MarkdownDescription = "Raw private Scheme source evaluating to a secrets record, including named module references or explicit load expressions. Mutually exclusive with secret_file blocks. Relative paths use the OpenTofu working directory."
	resp.Schema = schema.Schema{MarkdownDescription: "Reusable private secrets declaration. Supply either scheme or secret_file blocks. Produces Scheme without evaluating it or contacting a host; consumers evaluate the expression in their pinned channels during provisioning.", Attributes: map[string]schema.Attribute{
		"id":         computedString("Declaration identity.", true),
		"scheme":     scheme,
		"expression": schema.StringAttribute{Computed: true, Sensitive: true, MarkdownDescription: "Private Scheme source for a machine or image secrets argument."},
	}, Blocks: map[string]schema.Block{
		"secret_file": schema.ListNestedBlock{MarkdownDescription: "Private files installed outside the store.", NestedObject: schema.NestedBlockObject{Attributes: map[string]schema.Attribute{
			"path":    schema.StringAttribute{Required: true, MarkdownDescription: "Absolute destination path on the provisioned system.", Validators: []validator.String{stringCheck("absolute secret destination")}},
			"content": schema.StringAttribute{Required: true, Sensitive: true, MarkdownDescription: "Private UTF-8 file contents."},
			"mode":    schema.StringAttribute{Optional: true, MarkdownDescription: "Octal file mode, default 0600.", Validators: []validator.String{stringCheck("octal file mode")}},
		}}},
	}}
}
func secretsExpression(ctx context.Context, m *SecretsModel) diag.Diagnostics {
	var diagnostics diag.Diagnostics
	var files []SecretFileModel
	diagnostics.Append(m.SecretFile.ElementsAs(ctx, &files, false)...)
	if diagnostics.HasError() {
		return diagnostics
	}
	if !m.Scheme.IsNull() && len(files) != 0 {
		diagnostics.AddError("Conflicting secrets declarations", "Supply either scheme or secret_file blocks.")
		return diagnostics
	}
	if m.Scheme.IsNull() && len(files) == 0 {
		diagnostics.AddError("Missing secrets declaration", "Supply scheme or at least one secret_file block.")
		return diagnostics
	}
	expression := m.Scheme.ValueString()
	if m.Scheme.IsNull() {
		var b strings.Builder
		b.WriteString("(use-modules (guix secrets))\n(secrets (files (list\n")
		seen := map[string]bool{}
		for _, file := range files {
			path := file.Path.ValueString()
			if !filepath.IsAbs(path) || filepath.Clean(path) != path || path == "/" || seen[path] {
				diagnostics.AddError("Invalid secret destination", "Secret destinations must be unique normalized absolute file paths.")
				continue
			}
			seen[path] = true
			mode := file.Mode.ValueString()
			if mode == "" {
				mode = "0600"
			}
			fmt.Fprintf(&b, " (secret-file (destination %s) (content %s) (mode #o%s))\n", guix.SchemeString(path), guix.SchemeString(file.Content.ValueString()), mode[1:])
		}
		b.WriteString(")))\n")
		expression = b.String()
	}
	m.Expression = types.StringValue(expression)
	return diagnostics
}

func (*SecretsResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var m SecretsModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() || m.Scheme.IsUnknown() || m.SecretFile.IsUnknown() {
		return
	}
	if !m.Scheme.IsNull() && len(m.SecretFile.Elements()) != 0 {
		resp.Diagnostics.AddError("Conflicting secrets declarations", "Supply either scheme or secret_file blocks.")
	}
	if m.Scheme.IsNull() && len(m.SecretFile.Elements()) == 0 {
		resp.Diagnostics.AddError("Missing secrets declaration", "Supply scheme or at least one secret_file block.")
	}
}
func (*SecretsResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m SecretsModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(secretsExpression(ctx, &m)...)
	id := make([]byte, 16)
	if _, err := rand.Read(id); err != nil {
		resp.Diagnostics.AddError("Generate secrets identity", err.Error())
		return
	}
	m.ID = types.StringValue(hex.EncodeToString(id))
	if !resp.Diagnostics.HasError() {
		resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
	}
}
func (*SecretsResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var m SecretsModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(secretsExpression(ctx, &m)...)
	if !resp.Diagnostics.HasError() {
		resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
	}
}
func (*SecretsResource) Read(context.Context, resource.ReadRequest, *resource.ReadResponse)       {}
func (*SecretsResource) Delete(context.Context, resource.DeleteRequest, *resource.DeleteResponse) {}
