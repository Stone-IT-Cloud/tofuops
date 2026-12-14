package hclrepo

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"

	"github.com/Stone-IT-Cloud/tofuops/internal/exitcode"
)

// tfvarsSuffix is appended to the environment name to build the file path.
const tfvarsSuffix = ".tfvars"

// Tfvars reads the literal attributes of <tfDir>/<envsDir>/<env>.tfvars.
func (r *Repo) Tfvars(env string) (Tfvars, error) {
	path := filepath.Join(r.Root, r.TFDir, r.EnvsDir, env+tfvarsSuffix)
	out := Tfvars{Path: path, Attributes: map[string]string{}}

	src, err := os.ReadFile(path) //nolint:gosec // the repository path is user supplied by design.
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return out, nil
		}
		return out, exitcode.AWSf("read tfvars %s: %v", path, err)
	}
	out.Exists = true

	file, diags := hclsyntax.ParseConfig(src, path, hcl.Pos{Line: 1, Column: 1})
	if diags.HasErrors() {
		return out, exitcode.Usagef("%s: %v", path, diags.Error())
	}
	body, ok := file.Body.(*hclsyntax.Body)
	if !ok {
		return out, exitcode.Usagef("%s: unexpected body type", path)
	}
	for name, attr := range body.Attributes {
		if value, lit := literalString(attr.Expr.Value(nil)); lit {
			out.Attributes[name] = value
		}
	}
	for _, key := range []string{"stack", "env", "environment"} {
		if value, ok := out.Attributes[key]; ok {
			out.StackValue = value
			break
		}
	}
	return out, nil
}
