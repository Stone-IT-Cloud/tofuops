package fakes

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi"
)

// FakeIAM is an in-memory IAMAPI. Missing providers, roles, inline policies and
// managed policies answer ErrNotFound, and a second Create answers
// ErrAlreadyExists.
type FakeIAM struct {
	Recorder
	ErrorInjector
	// Account names the account the fake ARNs use.
	Account          string
	providers        map[string]awsapi.OpenIDProvider
	roles            map[string]*fakeRole
	policies         map[string]string
	instanceProfiles []string
	simulation       map[string]bool
}

// fakeRole is the stored state of one role.
type fakeRole struct {
	role     awsapi.Role
	inline   map[string]string
	attached []string
}

// SeedOpenIDProvider registers a provider without recording a call. The URL
// is stored in the AWS shape IAM reports: without scheme or trailing slash.
func (f *FakeIAM) SeedOpenIDProvider(provider awsapi.OpenIDProvider) {
	f.ensure()
	provider.URL = awsShapeURL(provider.URL)
	f.providers[provider.ARN] = provider
}

// awsShapeURL returns url the way IAM reports an OIDC provider URL: without
// scheme or trailing slash.
func awsShapeURL(rawURL string) string {
	trimmed := strings.TrimPrefix(rawURL, "https://")
	trimmed = strings.TrimPrefix(trimmed, "http://")
	return strings.TrimSuffix(trimmed, "/")
}

// SeedRole stores a role with an empty inline policy set.
func (f *FakeIAM) SeedRole(role awsapi.Role) {
	f.ensure()
	f.roles[role.Name] = &fakeRole{role: role, inline: map[string]string{}}
}

// SeedManagedPolicy stores the document GetPolicyVersion returns for an ARN.
func (f *FakeIAM) SeedManagedPolicy(policyARN, document string) {
	f.ensure()
	f.policies[policyARN] = document
}

// AllowActions seeds actions SimulatePrincipalPolicy reports as allowed.
func (f *FakeIAM) AllowActions(actions ...string) {
	f.ensure()
	for _, action := range actions {
		f.simulation[action] = true
	}
}

// DenyActions seeds actions SimulatePrincipalPolicy reports as denied.
func (f *FakeIAM) DenyActions(actions ...string) {
	f.ensure()
	for _, action := range actions {
		f.simulation[action] = false
	}
}

// GetOpenIDConnectProvider returns the provider registered under an ARN.
func (f *FakeIAM) GetOpenIDConnectProvider(ctx context.Context, providerARN string) (awsapi.OpenIDProvider, error) {
	f.Record("GetOpenIDConnectProvider", providerARN)
	if err := f.injected("GetOpenIDConnectProvider"); err != nil {
		return awsapi.OpenIDProvider{}, err
	}
	provider, ok := f.providers[providerARN]
	if !ok {
		return awsapi.OpenIDProvider{}, awsapi.ErrNotFound
	}
	return provider, nil
}

// ListOpenIDConnectProviders returns the sorted ARNs of every provider.
func (f *FakeIAM) ListOpenIDConnectProviders(ctx context.Context) ([]string, error) {
	f.Record("ListOpenIDConnectProviders")
	if err := f.injected("ListOpenIDConnectProviders"); err != nil {
		return nil, err
	}
	arns := make([]string, 0, len(f.providers))
	for arn := range f.providers {
		arns = append(arns, arn)
	}
	slices.Sort(arns)
	return arns, nil
}

// CreateOpenIDConnectProvider registers a provider and returns its ARN, which
// is derived from the URL the way IAM derives it.
func (f *FakeIAM) CreateOpenIDConnectProvider(ctx context.Context, provider awsapi.OpenIDProvider) (string, error) {
	f.Record("CreateOpenIDConnectProvider", provider.URL)
	if err := f.injected("CreateOpenIDConnectProvider"); err != nil {
		return "", err
	}
	arn := fmt.Sprintf("arn:aws:iam::%s:oidc-provider/%s", accountOrDefault(f.Account), awsShapeURL(provider.URL))
	if _, exists := f.providers[arn]; exists {
		return "", awsapi.ErrAlreadyExists
	}
	provider.ARN = arn
	f.SeedOpenIDProvider(provider)
	return arn, nil
}

// GetRole returns the role with its trust policy, boundary and tags.
func (f *FakeIAM) GetRole(ctx context.Context, roleName string) (awsapi.Role, error) {
	f.Record("GetRole", roleName)
	if err := f.injected("GetRole"); err != nil {
		return awsapi.Role{}, err
	}
	stored, err := f.role(roleName)
	if err != nil {
		return awsapi.Role{}, err
	}
	return stored.role, nil
}

// CreateRole creates a role and returns it with the ARN and ID IAM assigns.
func (f *FakeIAM) CreateRole(ctx context.Context, role awsapi.Role) (awsapi.Role, error) {
	f.Record("CreateRole", role.Name)
	if err := f.injected("CreateRole"); err != nil {
		return awsapi.Role{}, err
	}
	f.ensure()
	if _, exists := f.roles[role.Name]; exists {
		return awsapi.Role{}, awsapi.ErrAlreadyExists
	}
	created := role
	created.ARN = f.roleARN(role.Name)
	created.ID = fmt.Sprintf("AROA%06d", len(f.roles)+1)
	created.Tags = copyTags(role.Tags)
	f.roles[role.Name] = &fakeRole{role: created, inline: map[string]string{}}
	return created, nil
}

// UpdateAssumeRolePolicy replaces the trust policy of a role.
func (f *FakeIAM) UpdateAssumeRolePolicy(ctx context.Context, roleName, policy string) error {
	f.Record("UpdateAssumeRolePolicy", roleName)
	if err := f.injected("UpdateAssumeRolePolicy"); err != nil {
		return err
	}
	stored, err := f.role(roleName)
	if err != nil {
		return err
	}
	stored.role.AssumeRolePolicy = policy
	return nil
}

// PutRolePermissionsBoundary sets the permissions boundary of a role.
func (f *FakeIAM) PutRolePermissionsBoundary(ctx context.Context, roleName, policyARN string) error {
	f.Record("PutRolePermissionsBoundary", roleName)
	if err := f.injected("PutRolePermissionsBoundary"); err != nil {
		return err
	}
	stored, err := f.role(roleName)
	if err != nil {
		return err
	}
	stored.role.PermissionsBoundary = policyARN
	return nil
}

// ListRolePolicies returns the sorted names of the inline policies of a role.
func (f *FakeIAM) ListRolePolicies(ctx context.Context, roleName string) ([]string, error) {
	f.Record("ListRolePolicies", roleName)
	if err := f.injected("ListRolePolicies"); err != nil {
		return nil, err
	}
	stored, err := f.role(roleName)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(stored.inline))
	for name := range stored.inline {
		names = append(names, name)
	}
	slices.Sort(names)
	return names, nil
}

// GetRolePolicy returns the document of one inline policy.
func (f *FakeIAM) GetRolePolicy(ctx context.Context, roleName, policyName string) (string, error) {
	f.Record("GetRolePolicy", roleName, policyName)
	if err := f.injected("GetRolePolicy"); err != nil {
		return "", err
	}
	stored, err := f.role(roleName)
	if err != nil {
		return "", err
	}
	document, ok := stored.inline[policyName]
	if !ok {
		return "", awsapi.ErrNotFound
	}
	return document, nil
}

// PutRolePolicy writes one inline policy document.
func (f *FakeIAM) PutRolePolicy(ctx context.Context, roleName, policyName, policy string) error {
	f.Record("PutRolePolicy", roleName, policyName)
	if err := f.injected("PutRolePolicy"); err != nil {
		return err
	}
	stored, err := f.role(roleName)
	if err != nil {
		return err
	}
	stored.inline[policyName] = policy
	return nil
}

// ListAttachedRolePolicies returns the sorted ARNs attached to a role.
func (f *FakeIAM) ListAttachedRolePolicies(ctx context.Context, roleName string) ([]string, error) {
	f.Record("ListAttachedRolePolicies", roleName)
	if err := f.injected("ListAttachedRolePolicies"); err != nil {
		return nil, err
	}
	stored, err := f.role(roleName)
	if err != nil {
		return nil, err
	}
	attached := slices.Clone(stored.attached)
	slices.Sort(attached)
	return attached, nil
}

// AttachRolePolicy attaches a managed policy to a role once; attaching it again
// is a no-op, the way IAM treats it.
func (f *FakeIAM) AttachRolePolicy(ctx context.Context, roleName, policyARN string) error {
	f.Record("AttachRolePolicy", roleName, policyARN)
	if err := f.injected("AttachRolePolicy"); err != nil {
		return err
	}
	stored, err := f.role(roleName)
	if err != nil {
		return err
	}
	if !slices.Contains(stored.attached, policyARN) {
		stored.attached = append(stored.attached, policyARN)
	}
	return nil
}

// GetPolicyVersion returns the document of the default version of a managed
// policy.
func (f *FakeIAM) GetPolicyVersion(ctx context.Context, policyARN string) (string, error) {
	f.Record("GetPolicyVersion", policyARN)
	if err := f.injected("GetPolicyVersion"); err != nil {
		return "", err
	}
	document, ok := f.policies[policyARN]
	if !ok {
		return "", awsapi.ErrNotFound
	}
	return document, nil
}

// SimulatePrincipalPolicy returns one simulated decision per action. An action
// without a seeded decision is allowed, so a test seeds only the denied ones.
func (f *FakeIAM) SimulatePrincipalPolicy(ctx context.Context, policySourceARN string, actions []string) ([]awsapi.SimulationResult, error) {
	f.Record("SimulatePrincipalPolicy", policySourceARN)
	if err := f.injected("SimulatePrincipalPolicy"); err != nil {
		return nil, err
	}
	f.ensure()
	results := make([]awsapi.SimulationResult, 0, len(actions))
	for _, action := range actions {
		allowed, seeded := f.simulation[action]
		if !seeded {
			allowed = true
		}
		decision := "implicitDeny"
		if allowed {
			decision = "allowed"
		}
		results = append(results, awsapi.SimulationResult{Action: action, Allowed: allowed, Decision: decision})
	}
	return results, nil
}

// ensure initialises the maps of a zero-value fake.
func (f *FakeIAM) ensure() {
	if f.providers == nil {
		f.providers = map[string]awsapi.OpenIDProvider{}
	}
	if f.roles == nil {
		f.roles = map[string]*fakeRole{}
	}
	if f.policies == nil {
		f.policies = map[string]string{}
	}
	if f.simulation == nil {
		f.simulation = map[string]bool{}
	}
}

// role returns the stored role, or ErrNotFound.
func (f *FakeIAM) role(roleName string) (*fakeRole, error) {
	stored, ok := f.roles[roleName]
	if !ok {
		return nil, awsapi.ErrNotFound
	}
	return stored, nil
}

// roleARN synthesises the ARN of a role of the fake account.
func (f *FakeIAM) roleARN(roleName string) string {
	return fmt.Sprintf("arn:aws:iam::%s:role/%s", accountOrDefault(f.Account), roleName)
}
