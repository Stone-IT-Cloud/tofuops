package docscheck

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/Stone-IT-Cloud/tofuops/internal/check"
)

// securityDoc is the document that owns the bootstrap permission tables.
const securityDoc = "docs/user/security.md"

// checkBootstrapDoc requires the security guide to describe both profiles, the
// check, and every action and family the code can send.
func checkBootstrapDoc(root string) error {
	doc, err := readDoc(root, securityDoc)
	if err != nil {
		return err
	}
	var errs []error
	for _, want := range []string{"## Bootstrap permissions", "IAM-001", "Bootstrap admin", "Steady state"} {
		if !strings.Contains(doc, want) {
			errs = append(errs, fmt.Errorf("%s does not mention %q", securityDoc, want))
		}
	}
	for _, family := range check.AllBootstrapFamilies() {
		if !strings.Contains(doc, family.Name) {
			errs = append(errs, fmt.Errorf("%s does not mention %q", securityDoc, family.Name))
		}
	}
	for _, action := range check.AllBootstrapActionNames() {
		if !strings.Contains(doc, action) {
			errs = append(errs, fmt.Errorf("%s does not mention %q", securityDoc, action))
		}
	}
	return errors.Join(errs...)
}

func TestSecurityDocListsBootstrapPermissions(t *testing.T) {
	mustPass(t, checkBootstrapDoc(repoRoot(t)))
}

func TestSecurityDocDriftFailsOnAMissingBootstrapAction(t *testing.T) {
	root := repoRoot(t)
	doc := readRepo(t, root, securityDoc)
	action := check.AllBootstrapActionNames()[0]
	mutated := strings.ReplaceAll(doc, action, "s3:Removed")
	if mutated == doc {
		t.Fatalf("fixture mutation did not remove %s", action)
	}
	requireErrorContaining(t, checkBootstrapDoc(writeTree(t, map[string]string{securityDoc: mutated})), action)
}
