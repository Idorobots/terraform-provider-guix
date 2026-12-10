// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/SpartanWorks/terraform-provider-guix/internal/discovery"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

type planResolver struct {
	address string
	err     error
	calls   int
}

func (r *planResolver) Resolve(ctx context.Context, hostname string) (string, error) {
	r.calls++
	if hostname != "node.local" {
		return "", errors.New("unexpected hostname")
	}
	if _, ok := ctx.Deadline(); !ok {
		return "", errors.New("missing discovery deadline")
	}
	return r.address, r.err
}

func TestHostCommissioningPlanWarning(t *testing.T) {
	for _, tc := range []struct {
		name            string
		pending         bool
		create          bool
		destroy         bool
		unknownHostname bool
		unconfigured    bool
		address         string
		resolveError    error
		wantSummary     string
		wantCalls       int
	}{
		{name: "discoverable", create: true, address: "192.0.2.1", wantCalls: 1},
		{name: "discoverable with pending sources", create: true, pending: true, address: "192.0.2.1", wantCalls: 1},
		{name: "unavailable", create: true, resolveError: discovery.ErrUnavailable, wantSummary: "Manual commissioning required", wantCalls: 1},
		{name: "discovery timeout", create: true, resolveError: context.DeadlineExceeded, wantSummary: "Host discovery unavailable", wantCalls: 1},
		{name: "discovery failure", create: true, resolveError: errors.New("Avahi is not installed"), wantSummary: "Host discovery unavailable", wantCalls: 1},
		{name: "empty address", create: true, wantSummary: "Manual commissioning required", wantCalls: 1},
		{name: "unknown hostname", create: true, unknownHostname: true, wantSummary: "Manual commissioning required"},
		{name: "unconfigured provider", create: true, unconfigured: true, wantSummary: "Manual commissioning required"},
		{name: "existing host", address: "192.0.2.1"},
		{name: "destroy", destroy: true, address: "192.0.2.1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &MachineResource{}
			resolver := &planResolver{address: tc.address, err: tc.resolveError}
			if !tc.unconfigured {
				r.client = &Client{Resolver: resolver}
			}
			state := hostState(t, r)
			plan := tfsdk.Plan(state)
			if tc.unknownHostname {
				if diagnostics := plan.SetAttribute(t.Context(), path.Root("host_name"), types.StringUnknown()); diagnostics.HasError() {
					t.Fatal(diagnostics)
				}
			}
			if tc.pending {
				if diagnostics := plan.SetAttribute(t.Context(), path.Root("sources"), types.StringUnknown()); diagnostics.HasError() {
					t.Fatal(diagnostics)
				}
			}
			state.Raw = plan.Raw
			if tc.create {
				state.RemoveResource(t.Context())
			}
			if tc.destroy {
				plan.Raw = tftypes.NewValue(plan.Raw.Type(), nil)
			}
			response := resource.ModifyPlanResponse{Plan: plan}
			r.ModifyPlan(t.Context(), resource.ModifyPlanRequest{Config: tfsdk.Config(plan), Plan: plan, State: state}, &response)
			if resolver.calls != tc.wantCalls {
				t.Fatalf("discovery calls = %d, want %d", resolver.calls, tc.wantCalls)
			}
			if tc.wantSummary == "" {
				if len(response.Diagnostics) != 0 {
					t.Fatalf("unexpected diagnostics: %v", response.Diagnostics)
				}
				return
			}
			if len(response.Diagnostics) != 1 || response.Diagnostics[0].Severity() != diag.SeverityWarning {
				t.Fatalf("expected one commissioning warning: %v", response.Diagnostics)
			}
			warning := response.Diagnostics[0]
			if warning.Summary() != tc.wantSummary {
				t.Fatalf("unexpected summary: %s", warning.Summary())
			}
			if tc.wantSummary != "Manual commissioning required" {
				if !strings.Contains(warning.Detail(), "Host discovery will be retried during apply") {
					t.Fatalf("missing discovery failure details: %s", warning.Detail())
				}
				return
			}
			for _, text := range []string{"reconciles its configuration", "boot a Guix System", "mDNS", "SSH", "create timeout"} {
				if !strings.Contains(warning.Detail(), text) {
					t.Fatalf("warning missing %q: %s", text, warning.Detail())
				}
			}
			if !tc.unknownHostname && !strings.Contains(warning.Detail(), "node.local") {
				t.Fatalf("warning missing hostname: %s", warning.Detail())
			}
		})
	}
}

func TestConsumerSchemas(t *testing.T) {
	for _, r := range []resource.Resource{&MachineResource{}, &ImageResource{}} {
		var response resource.SchemaResponse
		r.Schema(t.Context(), resource.SchemaRequest{}, &response)
		if !response.Schema.Attributes["channels"].IsRequired() {
			t.Fatal("channels must be required")
		}
		if response.Schema.Attributes["system"] == nil {
			t.Fatal("leaf architecture is missing")
		}
		for _, name := range []string{"blueprint", "configuration", "source_files", "bootstrap_image", "bootstrap_image_path"} {
			if _, exists := response.Schema.Attributes[name]; exists {
				t.Fatalf("legacy host input %q is still present", name)
			}
		}
	}
}

func TestMachineDeployOnlyLifecycle(t *testing.T) {
	for _, legacyRoot := range []bool{false, true} {
		t.Run(fmt.Sprint("legacy root=", legacyRoot), func(t *testing.T) {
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
			source, _, _ := model.source()
			backend.observed = desired(source)
			// Guix, not a provider-side build, determines the deployed system path.
			backend.observedAfterDeploy = "/gnu/store/11111111111111111111111111111111-system"
			root := filepath.Join(client.ArtifactDirectory, "machines", "node.local", "system")
			if legacyRoot {
				if err := os.MkdirAll(filepath.Dir(root), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink("/legacy-system", root); err != nil {
					t.Fatal(err)
				}
			}
			created := resource.CreateResponse{State: tfsdk.State{Schema: state.Schema}}
			r.Create(t.Context(), resource.CreateRequest{Plan: tfsdk.Plan(state)}, &created)
			if created.Diagnostics.HasError() {
				t.Fatal(created.Diagnostics)
			}
			if d := created.State.Get(t.Context(), &model); d.HasError() {
				t.Fatal(d)
			}
			if backend.deployments != 1 || model.DeployedSystem.ValueString() != backend.observedAfterDeploy || !model.SystemPath.Equal(model.DeployedSystem) {
				t.Fatalf("create did not deploy and record the observed system: deployments=%d model=%+v", backend.deployments, model)
			}
			plan := tfsdk.Plan(created.State)
			if d := plan.SetAttribute(t.Context(), path.Root("os"), types.StringValue("updated OS")); d.HasError() {
				t.Fatal(d)
			}
			planned := resource.ModifyPlanResponse{Plan: plan}
			r.ModifyPlan(t.Context(), resource.ModifyPlanRequest{Plan: plan, State: created.State}, &planned)
			updated := resource.UpdateResponse{State: created.State}
			r.Update(t.Context(), resource.UpdateRequest{Plan: planned.Plan, State: created.State}, &updated)
			if updated.Diagnostics.HasError() || backend.deployments != 2 {
				t.Fatalf("public input change did not deploy: %v, deployments=%d", updated.Diagnostics, backend.deployments)
			}
			var deleted resource.DeleteResponse
			r.Delete(t.Context(), resource.DeleteRequest{State: updated.State}, &deleted)
			if deleted.Diagnostics.HasError() || backend.deployments != 2 {
				t.Fatalf("destroy performed machine operations: %v", deleted.Diagnostics)
			}
			if legacyRoot {
				if target, err := os.Readlink(root); err != nil || target != "/legacy-system" {
					t.Fatalf("machine lifecycle touched the legacy root: target=%q err=%v", target, err)
				}
			} else if entries, err := os.ReadDir(client.ArtifactDirectory); err != nil || len(entries) != 0 {
				t.Fatalf("machine lifecycle created local artifacts: entries=%v err=%v", entries, err)
			}
		})
	}
}

func TestMachineRefreshDoesNotScheduleDeployment(t *testing.T) {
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
	source, _, _ := model.source()
	model.DeploymentRevision = types.StringValue(source.Digest())
	if d := state.Set(t.Context(), &model); d.HasError() {
		t.Fatal(d)
	}
	refreshed := resource.ReadResponse{State: state}
	r.Read(t.Context(), resource.ReadRequest{State: state}, &refreshed)
	if refreshed.Diagnostics.HasError() {
		t.Fatal(refreshed.Diagnostics)
	}
	if d := refreshed.State.Get(t.Context(), &model); d.HasError() {
		t.Fatal(d)
	}
	if model.SystemPath.ValueString() != backend.observed || model.DeployedSystem.ValueString() != "desired" {
		t.Fatalf("refresh did not preserve the observed and last-deployed paths: %+v", model)
	}
	plan := tfsdk.Plan(refreshed.State)
	planned := resource.ModifyPlanResponse{Plan: plan}
	r.ModifyPlan(t.Context(), resource.ModifyPlanRequest{Plan: plan, State: refreshed.State}, &planned)
	if planned.Diagnostics.HasError() || !planned.Plan.Raw.Equal(refreshed.State.Raw) {
		t.Fatalf("observed system change scheduled reconciliation: %v", planned.Diagnostics)
	}
	updated := resource.UpdateResponse{State: refreshed.State}
	r.Update(t.Context(), resource.UpdateRequest{Plan: planned.Plan, State: refreshed.State}, &updated)
	if updated.Diagnostics.HasError() || backend.deployments != 0 {
		t.Fatalf("unchanged inputs triggered deployment: %v, deployments=%d", updated.Diagnostics, backend.deployments)
	}
}
