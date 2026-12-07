// SPDX-License-Identifier: MPL-2.0
package provider

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/SpartanWorks/terraform-provider-guix/internal/guix"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func TestPrivateInputsKnownAndUnknown(t *testing.T) {
	for _, tc := range []struct {
		name    string
		content types.String
		known   bool
	}{
		{"known expression", types.StringValue("private"), true},
		{"unknown expression", types.StringUnknown(), false},
		{"absent secrets", types.StringNull(), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files, known := consumerSecrets(tc.content)
			if known != tc.known {
				t.Fatalf("known=%t, want %t", known, tc.known)
			}
			if known && files.Expression != tc.content.ValueString() {
				t.Fatal("payload lost")
			}
		})
	}
}

func TestHostSecretOnlyReconciliation(t *testing.T) {
	client, backend := fakeClient(t)
	client.SSH = types.ObjectValueMust(objectAttributeTypes(t, sshSchema().GetType()), map[string]attr.Value{
		"host_key": types.StringValue("host key"), "private_key": types.StringValue("management key"),
		"identity_file": types.StringNull(), "user": types.StringNull(), "port": types.Int64Null(),
	})
	r := &MachineResource{client: client}
	state := hostState(t, r)
	var old MachineModel
	if d := state.Get(t.Context(), &old); d.HasError() {
		t.Fatal(d)
	}
	old.Secrets = types.StringValue("; source revision v1\n(secrets)")
	s, _, _ := old.source()
	backend.observed = desired(s)
	if d := r.reconcile(t.Context(), &old, "create"); d.HasError() {
		t.Fatal(d)
	}
	if backend.hostProvisions != 1 || backend.deployments != 0 {
		t.Fatal("already-matching system skipped provisioning or was reconfigured")
	}
	if d := state.Set(t.Context(), &old); d.HasError() {
		t.Fatal(d)
	}
	for i, expression := range []string{"; source revision v2\n(secrets)", "; source revision v3\n(secrets)"} {
		plan := tfsdk.Plan(state)
		if d := plan.SetAttribute(t.Context(), path.Root("secrets"), types.StringValue(expression)); d.HasError() {
			t.Fatal(d)
		}
		planned := resource.ModifyPlanResponse{Plan: plan}
		r.ModifyPlan(t.Context(), resource.ModifyPlanRequest{Config: tfsdk.Config(plan), Plan: plan, State: state}, &planned)
		var next MachineModel
		if d := planned.Plan.Get(t.Context(), &next); d.HasError() {
			t.Fatal(d)
		}
		if !next.IPv4.Equal(old.IPv4) {
			t.Fatal("secret-only change invalidated dependent image IP input")
		}
		response := resource.UpdateResponse{State: state}
		r.Update(t.Context(), resource.UpdateRequest{Plan: planned.Plan, State: state}, &response)
		if response.Diagnostics.HasError() {
			t.Fatal(response.Diagnostics)
		}
		state = response.State
		if backend.systemBuilds != 1 || backend.deployments != 0 || backend.hostProvisions != i+2 || backend.installedSecrets.Expression != expression {
			t.Fatal("secret-only update rebuilt/reconfigured or lost its revision comment")
		}
	}
}

func TestProvisioningFailureAfterReconfiguration(t *testing.T) {
	client, backend := fakeClient(t)
	client.SSH = types.ObjectValueMust(objectAttributeTypes(t, sshSchema().GetType()), map[string]attr.Value{
		"host_key": types.StringValue("host key"), "private_key": types.StringValue("management key"),
		"identity_file": types.StringNull(), "user": types.StringNull(), "port": types.Int64Null(),
	})
	r := &MachineResource{client: client}
	state := hostState(t, r)
	var model MachineModel
	if d := state.Get(t.Context(), &model); d.HasError() {
		t.Fatal(d)
	}
	model.Secrets = types.StringValue("private")
	backend.provisionError = errors.New("installation failed")
	previous := model.DeployedSystem
	if d := r.reconcile(t.Context(), &model, "create"); !d.HasError() {
		t.Fatal("provisioning failure was ignored")
	}
	if backend.deployments != 1 || backend.hostProvisions != 1 || !model.DeployedSystem.Equal(previous) {
		t.Fatal("reconfiguration did not precede provisioning or state advanced")
	}
}

func TestImageProvisioningFailureRequiresManualInstallation(t *testing.T) {
	client, backend := fakeClient(t)
	backend.provisionError = errors.New("authentication cancelled")
	r := &ImageResource{client: client}
	var response resource.SchemaResponse
	r.Schema(t.Context(), resource.SchemaRequest{}, &response)
	plan := tfsdk.Plan{Schema: response.Schema}
	const secret = "PRIVATE-PAYLOAD-MARKER"
	model := ImageModel{Name: types.StringValue("test"), OS: types.StringValue("fixture OS"), Channels: types.StringValue("pinned"), Secrets: types.StringValue(secret), System: types.StringValue("x86_64-linux"), Timeouts: imageTimeoutValues(nil)}
	if d := plan.Set(t.Context(), &model); d.HasError() {
		t.Fatal(d)
	}
	created := resource.CreateResponse{State: tfsdk.State{Schema: response.Schema}}
	r.Create(t.Context(), resource.CreateRequest{Plan: plan}, &created)
	if created.Diagnostics.HasError() || created.Diagnostics.WarningsCount() != 1 {
		t.Fatalf("expected a manual provisioning warning: %v", created.Diagnostics)
	}
	detail := created.Diagnostics[0].Detail()
	for _, expected := range []string{"authentication cancelled", "not provisioned", "manually install", "secrets", "before booting"} {
		if !strings.Contains(detail, expected) {
			t.Fatalf("warning omitted %q: %s", expected, detail)
		}
	}
	if strings.Contains(detail, secret) {
		t.Fatal("warning exposed private contents")
	}
	if d := created.State.Get(t.Context(), &model); d.HasError() {
		t.Fatal(d)
	}
	root := model.ArtifactPath.ValueString()
	if resolved, err := filepath.EvalSymlinks(root); err != nil || resolved != model.StorePath.ValueString() {
		t.Fatal("fallback did not retain the clean image")
	}
	if checksum, err := guix.Checksum(t.Context(), root); err != nil || checksum != model.SHA256.ValueString() {
		t.Fatal("fallback retained the partial image checksum")
	}
	if body, err := os.ReadFile(root); err != nil || strings.Contains(string(body), "partial private image") || strings.Contains(string(body), secret) {
		t.Fatal("fallback artifact contains partially provisioned secrets")
	}
	refreshed := resource.ReadResponse{State: created.State}
	r.Read(t.Context(), resource.ReadRequest{State: created.State}, &refreshed)
	if refreshed.Diagnostics.HasError() {
		t.Fatalf("fallback does not survive refresh: %v", refreshed.Diagnostics)
	}
}

func TestImageMissingExtensionWarnsAfterBuild(t *testing.T) {
	client, backend := fakeClient(t)
	backend.extensionError = errors.New("install guix secrets in channels")
	r := &ImageResource{client: client}
	var schema resource.SchemaResponse
	r.Schema(t.Context(), resource.SchemaRequest{}, &schema)
	plan := tfsdk.Plan{Schema: schema.Schema}
	model := ImageModel{Name: types.StringValue("test"), OS: types.StringValue("fixture OS"), Channels: types.StringValue("pinned"), Secrets: types.StringValue("private"), System: types.StringValue("x86_64-linux"), Timeouts: imageTimeoutValues(nil)}
	if d := plan.Set(t.Context(), &model); d.HasError() {
		t.Fatal(d)
	}
	created := resource.CreateResponse{State: tfsdk.State{Schema: schema.Schema}}
	r.Create(t.Context(), resource.CreateRequest{Plan: plan}, &created)
	if created.Diagnostics.HasError() || created.Diagnostics.WarningsCount() != 1 {
		t.Fatalf("expected a missing-extension warning: %v", created.Diagnostics)
	}
	detail := created.Diagnostics[0].Detail()
	for _, expected := range []string{"install guix secrets in channels", "not provisioned", "manually install", "before booting"} {
		if !strings.Contains(detail, expected) {
			t.Fatalf("warning omitted %q: %s", expected, detail)
		}
	}
	if backend.builds != 1 || backend.imageProvisions != 0 {
		t.Fatalf("builds=%d provisions=%d, want build before warning and no provisioning", backend.builds, backend.imageProvisions)
	}
	if d := created.State.Get(t.Context(), &model); d.HasError() {
		t.Fatal(d)
	}
	if resolved, err := filepath.EvalSymlinks(model.ArtifactPath.ValueString()); err != nil || resolved != model.StorePath.ValueString() {
		t.Fatal("fallback did not retain the clean image")
	}
}

func TestMachineMissingExtensionFailsAfterReconfiguration(t *testing.T) {
	client, backend := fakeClient(t)
	backend.extensionError = errors.New("install guix secrets in channels")
	backend.observed = "/gnu/store/00000000000000000000000000000000-other"
	client.SSH = types.ObjectValueMust(objectAttributeTypes(t, sshSchema().GetType()), map[string]attr.Value{
		"host_key": types.StringValue("host key"), "private_key": types.StringValue("management key"),
		"identity_file": types.StringNull(), "user": types.StringNull(), "port": types.Int64Null(),
	})
	r := &MachineResource{client: client}
	state := hostState(t, r)
	var model MachineModel
	if d := state.Get(t.Context(), &model); d.HasError() {
		t.Fatal(d)
	}
	model.Secrets = types.StringValue("private")
	if d := r.reconcile(t.Context(), &model, "create"); !d.HasError() {
		t.Fatal("missing extension did not fail")
	}
	if backend.deployments != 1 || backend.hostProvisions != 0 {
		t.Fatalf("deployments=%d provisions=%d, want reconfiguration before the failure and no provisioning", backend.deployments, backend.hostProvisions)
	}
}

func TestMissingPrivateImageReleasesBaseRoot(t *testing.T) {
	root := filepath.Join(t.TempDir(), "11111111111111111111111111111111", "image")
	if err := os.MkdirAll(filepath.Dir(root), 0700); err != nil {
		t.Fatal(err)
	}
	base := filepath.Join(filepath.Dir(root), "base-image")
	if err := os.Symlink("/clean-image", base); err != nil {
		t.Fatal(err)
	}
	model := ImageModel{ID: types.StringValue("11111111111111111111111111111111"), ArtifactPath: types.StringValue(root), StorePath: types.StringValue("/clean-image"), Secrets: types.StringValue("private")}
	if err := releaseImage(model); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(base); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("orphaned base GC root")
	}
}
