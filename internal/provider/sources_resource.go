// SPDX-License-Identifier: MPL-2.0
package provider

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"

	"github.com/SpartanWorks/terraform-provider-guix/internal/guix"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type SourcesResource struct{ client *Client }
type SourcesModel struct {
	ID         types.String `tfsdk:"id"`
	Path       types.String `tfsdk:"path"`
	Source     types.List   `tfsdk:"source"`
	SourceFile types.List   `tfsdk:"source_file"`
}
type InlineSourceModel struct {
	Filename types.String `tfsdk:"filename"`
	Content  types.String `tfsdk:"content"`
}
type FileSourceModel struct {
	Filename types.String `tfsdk:"filename"`
	Path     types.String `tfsdk:"path"`
}

func NewSourcesResource() resource.Resource { return &SourcesResource{} }
func (*SourcesResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_sources"
}
func (*SourcesResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	filename := schema.StringAttribute{Required: true, MarkdownDescription: "Normalized relative destination filename in the source tree. Provider driver filenames are reserved.", Validators: []validator.String{stringCheck("relative source path")}}
	resp.Schema = schema.Schema{MarkdownDescription: "Stage reusable public sources in a persistent content-addressed directory. Mix inline source entries and binary-safe source_file references. File references are read during create/update; use lifecycle.replace_triggered_by with an explicit source tracker to refresh changed files. Snapshots are shared and retained when descriptors are destroyed.", Attributes: map[string]schema.Attribute{
		"id":   computedString("Stable descriptor identity; not a build input.", true),
		"path": computedString("Absolute path of the immutable staged source directory.", false),
	}, Blocks: map[string]schema.Block{
		"source":      schema.ListNestedBlock{MarkdownDescription: "Inline UTF-8 supporting files.", NestedObject: schema.NestedBlockObject{Attributes: map[string]schema.Attribute{"filename": filename, "content": schema.StringAttribute{Required: true, MarkdownDescription: "Public file contents."}}}},
		"source_file": schema.ListNestedBlock{MarkdownDescription: "File references, including binary or apply-generated files.", NestedObject: schema.NestedBlockObject{Attributes: map[string]schema.Attribute{"filename": filename, "path": schema.StringAttribute{Required: true, MarkdownDescription: "Runner filesystem path, read during apply."}}}},
	}}
}
func (r *SourcesResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	var err error
	r.client, err = configureClient(req.ProviderData)
	if err != nil {
		resp.Diagnostics.AddError("Provider configuration error", err.Error())
	}
}
func (r *SourcesResource) stage(ctx context.Context, m *SourcesModel) diag.Diagnostics {
	var diagnostics diag.Diagnostics
	var inline []InlineSourceModel
	var references []FileSourceModel
	diagnostics.Append(m.Source.ElementsAs(ctx, &inline, false)...)
	diagnostics.Append(m.SourceFile.ElementsAs(ctx, &references, false)...)
	if diagnostics.HasError() {
		return diagnostics
	}
	files := map[string]string{}
	put := func(name, contents string) {
		if !guix.ValidSourcePath(name) {
			diagnostics.AddError("Invalid source filename", fmt.Sprintf("Invalid or reserved relative path %q.", name))
			return
		}
		if _, exists := files[name]; exists {
			diagnostics.AddError("Duplicate source filename", fmt.Sprintf("Source filename %q occurs more than once.", name))
			return
		}
		files[name] = contents
	}
	for _, entry := range inline {
		put(entry.Filename.ValueString(), entry.Content.ValueString())
	}
	for _, entry := range references {
		contents, err := os.ReadFile(entry.Path.ValueString())
		if err != nil {
			diagnostics.AddError("Read source file", err.Error())
			continue
		}
		put(entry.Filename.ValueString(), string(contents))
	}
	if diagnostics.HasError() {
		return diagnostics
	}
	directory, err := guix.StageSources(filepath.Join(r.client.ArtifactDirectory, "sources"), files)
	if err != nil {
		diagnostics.AddError("Stage Guix sources", err.Error())
		return diagnostics
	}
	m.Path = types.StringValue(directory)
	return diagnostics
}
func (r *SourcesResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var m SourcesModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id := make([]byte, 16)
	if _, err := rand.Read(id); err != nil {
		resp.Diagnostics.AddError("Generate sources identity", err.Error())
		return
	}
	m.ID = types.StringValue(hex.EncodeToString(id))
	resp.Diagnostics.Append(r.stage(ctx, &m)...)
	if !resp.Diagnostics.HasError() {
		resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
	}
}
func (r *SourcesResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var m SourcesModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(r.stage(ctx, &m)...)
	if !resp.Diagnostics.HasError() {
		resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
	}
}
func (*SourcesResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m SourcesModel
	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if _, err := os.Stat(m.Path.ValueString()); os.IsNotExist(err) {
		resp.State.RemoveResource(ctx)
	} else if err != nil {
		resp.Diagnostics.AddError("Read staged sources", err.Error())
	}
}
func (*SourcesResource) Delete(context.Context, resource.DeleteRequest, *resource.DeleteResponse) {}

func consumerAttributes(preferred string) map[string]schema.Attribute {
	attrs := map[string]schema.Attribute{
		"sources":  schema.StringAttribute{Optional: true, MarkdownDescription: "Source directory or tar.gz archive path, normally guix_sources.<name>.path. Relative paths use the OpenTofu working directory."},
		"channels": schema.StringAttribute{Required: true, MarkdownDescription: "Pinned channels Scheme source, used with guix time-machine.", Validators: []validator.String{stringCheck("nonempty string")}},
		"secrets":  secretsSchema(),
		"system":   systemSchema(false),
	}
	for _, kind := range []string{"os", preferred} {
		attrs[kind] = schema.StringAttribute{Optional: true, MarkdownDescription: "Scheme source evaluating to a Guix " + kind + " record. Supply exactly one of os or " + preferred + ". Filenames require an explicit load expression.", Validators: []validator.String{stringCheck("nonempty string")}}
	}
	return attrs
}

func consumerSource(sources, channels, system, osSpec, selected types.String, preferred string) (guix.Source, bool, diag.Diagnostics) {
	diagnostics := validateSpecifications(osSpec, selected, preferred)
	s := guix.Source{Kind: preferred}
	if diagnostics.HasError() {
		return s, false, diagnostics
	}
	if selected.IsNull() {
		selected, s.Kind = osSpec, "os"
	}
	if osSpec.IsUnknown() || selected.IsUnknown() || channels.IsUnknown() || system.IsUnknown() || sources.IsUnknown() {
		return s, false, diagnostics
	}
	s.Configuration, s.Channels, s.System = selected.ValueString(), channels.ValueString(), system.ValueString()
	var err error
	s.Files, err = guix.ReadSources(sources.ValueString())
	if err != nil {
		diagnostics.AddAttributeError(path.Root("sources"), "Read Guix sources", err.Error())
	}
	return s, !diagnostics.HasError(), diagnostics
}

func validateSpecifications(osSpec, selected types.String, preferred string) diag.Diagnostics {
	var diagnostics diag.Diagnostics
	if osSpec.IsUnknown() || selected.IsUnknown() {
		return diagnostics
	}
	if !selected.IsNull() && !osSpec.IsNull() {
		diagnostics.AddAttributeError(path.Root(preferred), "Conflicting Guix specifications", "Supply exactly one of "+preferred+" or os.")
	} else if selected.IsNull() && osSpec.IsNull() {
		diagnostics.AddAttributeError(path.Root("os"), "Missing Guix specification", "Supply exactly one of "+preferred+" or os.")
	}
	return diagnostics
}
