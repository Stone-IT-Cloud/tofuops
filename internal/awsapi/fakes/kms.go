package fakes

import (
	"context"
	"fmt"
	"slices"

	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi"
)

// FakeKMS is an in-memory KMSAPI. A missing key, alias or key policy answers
// ErrNotFound, and every created key is enabled with the spec the test passed.
type FakeKMS struct {
	Recorder
	ErrorInjector
	// Account and Region name the account and region the fake ARNs use.
	Account string
	Region  string
	keys    map[string]*fakeKey
	aliases map[string]string
}

// fakeKey is the stored state of one KMS key.
type fakeKey struct {
	meta     awsapi.KeyMetadata
	policies map[string]string
	tags     map[string]string
	rotation bool
}

// SeedKey stores key metadata without recording a call.
func (f *FakeKMS) SeedKey(meta awsapi.KeyMetadata) {
	f.ensure()
	f.keys[meta.KeyID] = &fakeKey{meta: meta, policies: map[string]string{}, tags: map[string]string{}}
}

// SeedAlias points alias at keyID without recording a call.
func (f *FakeKMS) SeedAlias(alias, keyID string) {
	f.ensure()
	f.aliases[alias] = keyID
}

// SeedKeyRotation sets the rotation state of a key without recording a call.
func (f *FakeKMS) SeedKeyRotation(keyID string, enabled bool) {
	if stored, ok := f.keys[keyID]; ok {
		stored.rotation = enabled
	}
}

// KeyRotationEnabled reports whether rotation is on for keyID.
func (f *FakeKMS) KeyRotationEnabled(keyID string) bool {
	stored, ok := f.keys[keyID]
	return ok && stored.rotation
}

// KeyPolicy returns the stored policy document of a key without recording a
// call, or an empty string when none is stored.
func (f *FakeKMS) KeyPolicy(keyID, policyName string) string {
	stored, ok := f.keys[keyID]
	if !ok {
		return ""
	}
	return stored.policies[policyName]
}

// KeyTags returns the tags TagResource and CreateKey stored on a key.
func (f *FakeKMS) KeyTags(keyID string) map[string]string {
	stored, ok := f.keys[keyID]
	if !ok {
		return nil
	}
	return copyTags(stored.tags)
}

// DescribeKey returns the metadata of a key.
func (f *FakeKMS) DescribeKey(ctx context.Context, keyID string) (awsapi.KeyMetadata, error) {
	f.Record("DescribeKey", keyID)
	if err := f.injected("DescribeKey"); err != nil {
		return awsapi.KeyMetadata{}, err
	}
	stored, err := f.key(keyID)
	if err != nil {
		return awsapi.KeyMetadata{}, err
	}
	return stored.meta, nil
}

// CreateKey creates a key with a sequential ID and the ARN of the fake account.
func (f *FakeKMS) CreateKey(ctx context.Context, description string, spec awsapi.KeySpec, tags map[string]string) (awsapi.KeyMetadata, error) {
	f.Record("CreateKey", description)
	if err := f.injected("CreateKey"); err != nil {
		return awsapi.KeyMetadata{}, err
	}
	f.ensure()
	keyID := fmt.Sprintf("key-%d", len(f.keys)+1)
	meta := awsapi.KeyMetadata{
		KeyID:       keyID,
		ARN:         f.keyARN(keyID),
		Description: description,
		Spec:        spec,
		Enabled:     true,
		KeyState:    "Enabled",
	}
	f.keys[keyID] = &fakeKey{meta: meta, policies: map[string]string{}, tags: copyTags(tags)}
	return meta, nil
}

// EnableKey turns a disabled key back on.
func (f *FakeKMS) EnableKey(ctx context.Context, keyID string) error {
	f.Record("EnableKey", keyID)
	if err := f.injected("EnableKey"); err != nil {
		return err
	}
	stored, err := f.key(keyID)
	if err != nil {
		return err
	}
	stored.meta.Enabled = true
	return nil
}

// EnableKeyRotation turns rotation on for a key.
func (f *FakeKMS) EnableKeyRotation(ctx context.Context, keyID string) error {
	f.Record("EnableKeyRotation", keyID)
	if err := f.injected("EnableKeyRotation"); err != nil {
		return err
	}
	stored, err := f.key(keyID)
	if err != nil {
		return err
	}
	stored.rotation = true
	return nil
}

// GetKeyRotationStatus reports whether rotation is on for a key.
func (f *FakeKMS) GetKeyRotationStatus(ctx context.Context, keyID string) (bool, error) {
	f.Record("GetKeyRotationStatus", keyID)
	if err := f.injected("GetKeyRotationStatus"); err != nil {
		return false, err
	}
	stored, err := f.key(keyID)
	if err != nil {
		return false, err
	}
	return stored.rotation, nil
}

// ListKeys returns the sorted IDs of every stored key.
func (f *FakeKMS) ListKeys(ctx context.Context) ([]string, error) {
	f.Record("ListKeys")
	if err := f.injected("ListKeys"); err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(f.keys))
	for id := range f.keys {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids, nil
}

// GetAlias returns the key ID an alias points to.
func (f *FakeKMS) GetAlias(ctx context.Context, alias string) (string, error) {
	f.Record("GetAlias", alias)
	if err := f.injected("GetAlias"); err != nil {
		return "", err
	}
	keyID, ok := f.aliases[alias]
	if !ok {
		return "", awsapi.ErrNotFound
	}
	return keyID, nil
}

// PutAlias points an alias at a key, creating the alias or moving it.
func (f *FakeKMS) PutAlias(ctx context.Context, alias, keyID string) error {
	f.Record("PutAlias", alias)
	if err := f.injected("PutAlias"); err != nil {
		return err
	}
	if _, err := f.key(keyID); err != nil {
		return err
	}
	f.ensure()
	f.aliases[alias] = keyID
	return nil
}

// GetKeyPolicy returns the named key policy.
func (f *FakeKMS) GetKeyPolicy(ctx context.Context, keyID, policyName string) (string, error) {
	f.Record("GetKeyPolicy", keyID)
	if err := f.injected("GetKeyPolicy"); err != nil {
		return "", err
	}
	stored, err := f.key(keyID)
	if err != nil {
		return "", err
	}
	policy, ok := stored.policies[policyName]
	if !ok {
		return "", awsapi.ErrNotFound
	}
	return policy, nil
}

// PutKeyPolicy replaces the named key policy.
func (f *FakeKMS) PutKeyPolicy(ctx context.Context, keyID, policyName, policy string) error {
	f.Record("PutKeyPolicy", keyID)
	if err := f.injected("PutKeyPolicy"); err != nil {
		return err
	}
	stored, err := f.key(keyID)
	if err != nil {
		return err
	}
	stored.policies[policyName] = policy
	return nil
}

// TagResource adds tags to a key.
func (f *FakeKMS) TagResource(ctx context.Context, keyID string, tags map[string]string) error {
	f.Record("TagResource", keyID)
	if err := f.injected("TagResource"); err != nil {
		return err
	}
	stored, err := f.key(keyID)
	if err != nil {
		return err
	}
	for key, value := range tags {
		stored.tags[key] = value
	}
	return nil
}

// ensure initialises the maps of a zero-value fake.
func (f *FakeKMS) ensure() {
	if f.keys == nil {
		f.keys = map[string]*fakeKey{}
	}
	if f.aliases == nil {
		f.aliases = map[string]string{}
	}
}

// key returns the stored key, or ErrNotFound.
func (f *FakeKMS) key(keyID string) (*fakeKey, error) {
	stored, ok := f.keys[keyID]
	if !ok {
		return nil, awsapi.ErrNotFound
	}
	return stored, nil
}

// keyARN synthesises the ARN of a key of the fake account.
func (f *FakeKMS) keyARN(keyID string) string {
	return fmt.Sprintf("arn:aws:kms:%s:%s:key/%s", regionOrDefault(f.Region), accountOrDefault(f.Account), keyID)
}
