// SPDX-License-Identifier: MPL-2.0
package provider

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/SpartanWorks/terraform-provider-guix/internal/guix"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func TestSecretsDeclarationEvaluation(t *testing.T) {
	if os.Getenv("GUIX_EVALUATION") != "1" {
		t.Skip("set GUIX_EVALUATION=1 for installed Guix evaluation")
	}
	entryType := types.ObjectType{AttrTypes: map[string]attr.Type{"path": types.StringType, "content": types.StringType, "mode": types.StringType}}
	entry := types.ObjectValueMust(entryType.AttrTypes, map[string]attr.Value{
		"path": types.StringValue("/etc/fixture"), "content": types.StringValue("quoted\"\nλ\x00f\x1bA"), "mode": types.StringValue("0400"),
	})
	m := SecretsModel{Scheme: types.StringNull(), SecretFile: types.ListValueMust(entryType, []attr.Value{entry})}
	if d := secretsExpression(t.Context(), &m); d.HasError() {
		t.Fatal(d)
	}
	directory := t.TempDir()
	declaration := filepath.Join(directory, "private.scm")
	if err := os.WriteFile(declaration, []byte(m.Expression.ValueString()), 0600); err != nil {
		t.Fatal(err)
	}
	check := `(use-modules (guix secrets) (rnrs bytevectors))
(let* ((files (load-secrets ` + guix.SchemeString(declaration) + `)) (entry (car files)))
 (unless (and (= (length files) 1) (string=? (car entry) "/etc/fixture")
              (= (cadr entry) #o400)
              (bytevector=? (caddr entry) #vu8(113 117 111 116 101 100 34 10 206 187 0 102 27 65)))
   (error "structured declaration lost bytes or metadata")))
`
	script := filepath.Join(directory, "check.scm")
	if err := os.WriteFile(script, []byte(check), 0600); err != nil {
		t.Fatal(err)
	}
	_, stderr, err := (guix.ExecRunner{}).Run(t.Context(), "", "guix", "repl", "-L", "../../channel/modules", "--", script)
	if err != nil {
		t.Fatalf("evaluate structured secrets: %v %s", err, stderr)
	}
}
