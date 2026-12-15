// Package hclrepo parses an OpenTofu repository without running OpenTofu:
// resources, variables, the backend block, tfvars, version pins, provider
// registry hosts and the encryption block. Only literal values are read; any
// expression that needs evaluation is reported as unknown.
package hclrepo

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"

	"github.com/Stone-IT-Cloud/tofuops/internal/exitcode"
)

// Defaults used when the caller does not know the repository layout.
const (
	defaultTFDir    = "tf"
	defaultEnvsDir  = "envs"
	tfFileSuffix    = ".tf"
	s3BackendType   = "s3"
	remoteBackend   = "remote"
	cloudBackend    = "cloud"
	terraformBlock  = "terraform"
	resourceBlock   = "resource"
	variableBlock   = "variable"
	backendBlock    = "backend"
	encryptionBlock = "encryption"
	requiredVersion = "required_version"
	encryptionState = "state"
	encryptionPlan  = "plan"
	labelSeparator  = "/"
	ignoreComment   = "#"
	literalTrue     = "true"
)

// Repo is the parsed view of an OpenTofu repository.
type Repo struct {
	Root            string
	TFDir           string
	EnvsDir         string
	Backend         Backend
	RequiredVersion string
	Resources       []ResourceDecl
	Variables       []VariableDecl
	Encryption      EncryptionDecl
	LockHosts       []string
	Gitignore       []string
}

// Backend describes the declared OpenTofu backend.
type Backend struct {
	Found              bool
	Remote             bool
	Bucket             string
	Key                string
	Region             string
	WorkspaceKeyPrefix string
	UseLockfile        bool
	Encrypt            bool
	SourceFile         string
}

// ResourceDecl is one resource block.
type ResourceDecl struct {
	Type        string
	Name        string
	Address     string
	HasCount    bool
	HasForEach  bool
	ForEachKeys []string
	Literal     map[string]string
	// Template holds the text of every quoted string attribute that contains an
	// interpolation, with the surrounding quotes removed. The caller substitutes
	// each.key or count.index into it when it expands the declaration.
	Template   map[string]string
	SourceFile string
	Line       int
}

// VariableDecl is one variable block.
type VariableDecl struct {
	Name       string
	Sensitive  bool
	HasDefault bool
	HasType    bool
	DefaultRaw string
}

// EncryptionDecl describes the terraform encryption block.
type EncryptionDecl struct {
	HasBlock bool
	HasState bool
	HasPlan  bool
	Enforced bool
}

// Tfvars is the literal view of one environment tfvars file.
type Tfvars struct {
	Path       string
	Exists     bool
	Attributes map[string]string
	StackValue string
}

// Load parses every *.tf file of the repository at repoRoot.
func Load(repoRoot, tfDir, tfvarsDir string) (*Repo, error) {
	if tfDir == "" {
		tfDir = defaultTFDir
	}
	if tfvarsDir == "" {
		tfvarsDir = defaultEnvsDir
	}
	repo := &Repo{Root: repoRoot, TFDir: tfDir, EnvsDir: tfvarsDir}

	entries, err := os.ReadDir(filepath.Join(repoRoot, tfDir))
	if err != nil {
		return nil, exitcode.Usagef("read tf directory of %s: %v", repoRoot, err)
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), tfFileSuffix) {
			continue
		}
		if err := parseFile(repo, filepath.Join(repoRoot, tfDir, entry.Name()), entry.Name()); err != nil {
			return nil, err
		}
	}
	repo.LockHosts = readLockHosts(filepath.Join(repoRoot, tfDir, ".terraform.lock.hcl"))
	repo.Gitignore = readGitignore(filepath.Join(repoRoot, ".gitignore"))
	return repo, nil
}

func parseFile(repo *Repo, path, name string) error {
	src, err := os.ReadFile(path) //nolint:gosec // the repository path is user supplied by design.
	if err != nil {
		return exitcode.Usagef("read %s: %v", path, err)
	}
	file, diags := hclsyntax.ParseConfig(src, name, hcl.Pos{Line: 1, Column: 1})
	if diags.HasErrors() {
		return exitcode.Usagef("%s: %v", path, diags.Error())
	}
	body, ok := file.Body.(*hclsyntax.Body)
	if !ok {
		return exitcode.Usagef("%s: unexpected body type", path)
	}
	for _, block := range body.Blocks {
		switch block.Type {
		case terraformBlock:
			parseTerraformBlock(repo, block, name)
		case resourceBlock:
			parseResourceBlock(repo, block, src, name)
		case variableBlock:
			parseVariableBlock(repo, block)
		}
	}
	return nil
}

func parseTerraformBlock(repo *Repo, block *hclsyntax.Block, name string) {
	if attr, ok := block.Body.Attributes[requiredVersion]; ok {
		if value, lit := literalString(attr.Expr.Value(nil)); lit {
			repo.RequiredVersion = value
		}
	}
	for _, nested := range block.Body.Blocks {
		switch nested.Type {
		case backendBlock:
			parseBackendBlock(repo, nested, name)
		case encryptionBlock:
			parseEncryptionBlock(repo, nested)
		}
	}
}

func parseBackendBlock(repo *Repo, block *hclsyntax.Block, name string) {
	if len(block.Labels) == 0 {
		return
	}
	backend := Backend{Found: true, SourceFile: name}
	switch block.Labels[0] {
	case s3BackendType:
		attrs := literalAttributes(block.Body)
		backend.Bucket = attrs["bucket"]
		backend.Key = attrs["key"]
		backend.Region = attrs["region"]
		backend.WorkspaceKeyPrefix = attrs["workspace_key_prefix"]
		backend.UseLockfile = attrs["use_lockfile"] == literalTrue
		backend.Encrypt = attrs["encrypt"] == literalTrue
	case remoteBackend, cloudBackend:
		backend.Remote = true
	default:
		return
	}
	repo.Backend = backend
}

func parseEncryptionBlock(repo *Repo, block *hclsyntax.Block) {
	repo.Encryption.HasBlock = true
	if attrs := literalAttributes(block.Body); attrs["enforced"] == literalTrue {
		repo.Encryption.Enforced = true
	}
	for _, nested := range block.Body.Blocks {
		switch nested.Type {
		case encryptionState:
			repo.Encryption.HasState = true
		case encryptionPlan:
			repo.Encryption.HasPlan = true
		}
	}
}

func parseResourceBlock(repo *Repo, block *hclsyntax.Block, src []byte, name string) {
	if len(block.Labels) < 2 {
		return
	}
	decl := ResourceDecl{
		Type:       block.Labels[0],
		Name:       block.Labels[1],
		Address:    block.Labels[0] + "." + block.Labels[1],
		Literal:    literalAttributes(block.Body),
		Template:   templateAttributes(block.Body, src),
		SourceFile: name,
		Line:       block.TypeRange.Start.Line,
	}
	if _, ok := block.Body.Attributes["count"]; ok {
		decl.HasCount = true
	}
	if attr, ok := block.Body.Attributes["for_each"]; ok {
		decl.HasForEach = true
		decl.ForEachKeys = forEachKeys(attr.Expr)
	}
	repo.Resources = append(repo.Resources, decl)
}

func parseVariableBlock(repo *Repo, block *hclsyntax.Block) {
	if len(block.Labels) == 0 {
		return
	}
	decl := VariableDecl{Name: block.Labels[0]}
	if attr, ok := block.Body.Attributes["sensitive"]; ok {
		if value, lit := literalString(attr.Expr.Value(nil)); lit {
			decl.Sensitive = value == literalTrue
		}
	}
	if _, ok := block.Body.Attributes["type"]; ok {
		decl.HasType = true
	}
	if attr, ok := block.Body.Attributes["default"]; ok {
		if raw, lit := literalJSON(attr.Expr.Value(nil)); lit {
			decl.HasDefault = true
			decl.DefaultRaw = raw
		}
	}
	repo.Variables = append(repo.Variables, decl)
}

// literalAttributes returns the literal string, number and bool attributes of a
// body, formatted as text. Expressions that are not literals are left out.
func literalAttributes(body *hclsyntax.Body) map[string]string {
	out := make(map[string]string, len(body.Attributes))
	for name, attr := range body.Attributes {
		if value, lit := literalString(attr.Expr.Value(nil)); lit {
			out[name] = value
		}
	}
	return out
}

func literalString(value cty.Value, diags hcl.Diagnostics) (string, bool) {
	if diags.HasErrors() || value.IsNull() || !value.IsKnown() {
		return "", false
	}
	switch {
	case value.Type() == cty.String:
		return value.AsString(), true
	case value.Type() == cty.Bool:
		return strconv.FormatBool(value.True()), true
	case value.Type() == cty.Number:
		return value.AsBigFloat().Text('f', -1), true
	default:
		return "", false
	}
}

// templateAttributes returns the text of every quoted attribute that carries an
// interpolation, with the surrounding quotes removed. The outer quotes are kept
// in the source so a heredoc or a bare expression is never mistaken for a
// template string.
func templateAttributes(body *hclsyntax.Body, src []byte) map[string]string {
	var out map[string]string
	for name, attr := range body.Attributes {
		r := attr.Expr.Range()
		if r.Start.Byte < 0 || r.End.Byte > len(src) || r.Start.Byte >= r.End.Byte {
			continue
		}
		raw := strings.TrimSpace(string(src[r.Start.Byte:r.End.Byte]))
		if len(raw) < 2 || !strings.HasPrefix(raw, `"`) || !strings.HasSuffix(raw, `"`) {
			continue
		}
		inner := raw[1 : len(raw)-1]
		if !strings.Contains(inner, "${") {
			continue
		}
		if out == nil {
			out = map[string]string{}
		}
		out[name] = inner
	}
	return out
}

// literalJSON renders a literal value as JSON, which is how a variable default
// is shown back to the operator.
func literalJSON(value cty.Value, diags hcl.Diagnostics) (string, bool) {
	text, ok := literalString(value, diags)
	if !ok {
		return "", false
	}
	if value.Type() != cty.String {
		return text, true
	}
	encoded, err := json.Marshal(text)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

// forEachKeys returns the literal keys of a for_each expression, unwrapping the
// toset()/tolist() conversions OpenTofu configurations use.
func forEachKeys(expr hclsyntax.Expression) []string {
	if call, ok := expr.(*hclsyntax.FunctionCallExpr); ok && len(call.Args) == 1 {
		expr = call.Args[0]
	}
	value, diags := expr.Value(nil)
	if diags.HasErrors() || value.IsNull() || !value.IsKnown() {
		return nil
	}
	switch {
	case value.Type().IsTupleType(), value.Type().IsListType(), value.Type().IsSetType():
		var keys []string
		for _, item := range value.AsValueSlice() {
			if item.Type() == cty.String {
				keys = append(keys, item.AsString())
			}
		}
		return keys
	case value.Type().IsObjectType(), value.Type().IsMapType():
		var keys []string
		for iterator := value.ElementIterator(); iterator.Next(); {
			key, _ := iterator.Element()
			if key.Type() == cty.String {
				keys = append(keys, key.AsString())
			}
		}
		sort.Strings(keys)
		return keys
	default:
		return nil
	}
}

// SensitiveVariables returns the sorted names of the sensitive variables.
func (r *Repo) SensitiveVariables() []string {
	var names []string
	for _, variable := range r.Variables {
		if variable.Sensitive {
			names = append(names, variable.Name)
		}
	}
	slices.Sort(names)
	return names
}

// DeclaredTypes returns the sorted unique resource types of the repository.
func (r *Repo) DeclaredTypes() []string {
	seen := map[string]bool{}
	for _, resource := range r.Resources {
		seen[resource.Type] = true
	}
	types := make([]string, 0, len(seen))
	for resourceType := range seen {
		types = append(types, resourceType)
	}
	slices.Sort(types)
	return types
}

// ResourceByAddress looks a resource up by its "type.name" address.
func (r *Repo) ResourceByAddress(address string) (ResourceDecl, bool) {
	for _, resource := range r.Resources {
		if resource.Address == address {
			return resource, true
		}
	}
	return ResourceDecl{}, false
}

func readLockHosts(path string) []string {
	src, err := os.ReadFile(path) //nolint:gosec // the lockfile path is user supplied by design.
	if err != nil {
		return nil
	}
	file, diags := hclsyntax.ParseConfig(src, ".terraform.lock.hcl", hcl.Pos{Line: 1, Column: 1})
	if diags.HasErrors() {
		return nil
	}
	body, ok := file.Body.(*hclsyntax.Body)
	if !ok {
		return nil
	}
	seen := map[string]bool{}
	var hosts []string
	for _, block := range body.Blocks {
		if block.Type != "provider" || len(block.Labels) == 0 {
			continue
		}
		host, _, _ := strings.Cut(block.Labels[0], labelSeparator)
		if host != "" && !seen[host] {
			seen[host] = true
			hosts = append(hosts, host)
		}
	}
	slices.Sort(hosts)
	return hosts
}

func readGitignore(path string) []string {
	src, err := os.ReadFile(path) //nolint:gosec // the gitignore path is user supplied by design.
	if err != nil {
		return nil
	}
	var patterns []string
	for _, line := range strings.Split(string(src), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, ignoreComment) {
			continue
		}
		patterns = append(patterns, trimmed)
	}
	return patterns
}
