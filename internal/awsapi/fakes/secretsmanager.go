package fakes

import (
	"context"
	"fmt"

	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi"
)

// FakeSecretsManager is an in-memory SecretsManagerAPI. A missing secret
// answers ErrNotFound and a second CreateSecret answers ErrAlreadyExists.
type FakeSecretsManager struct {
	Recorder
	ErrorInjector
	// Account and Region name the account and region the fake ARNs use.
	Account string
	Region  string
	secrets map[string]*fakeSecret
}

// fakeSecret is the stored state of one secret.
type fakeSecret struct {
	meta      awsapi.Secret
	value     awsapi.SecretValue
	versionNo int
}

// SeedSecret stores a secret with its first value and returns its metadata.
func (f *FakeSecretsManager) SeedSecret(name, value string) awsapi.Secret {
	f.ensure()
	secret := awsapi.Secret{ARN: f.secretARN(name), Name: name}
	f.secrets[name] = &fakeSecret{
		meta:      secret,
		value:     awsapi.SecretValue{ARN: secret.ARN, Name: name, VersionID: "version-1", Value: value},
		versionNo: 1,
	}
	return secret
}

// GetSecretValue returns the current value of a secret, found by name or ARN.
func (f *FakeSecretsManager) GetSecretValue(ctx context.Context, secretID string) (awsapi.SecretValue, error) {
	f.Record("GetSecretValue", secretID)
	if err := f.injected("GetSecretValue"); err != nil {
		return awsapi.SecretValue{}, err
	}
	stored, err := f.secret(secretID)
	if err != nil {
		return awsapi.SecretValue{}, err
	}
	return stored.value, nil
}

// DescribeSecret returns the metadata of a secret, never its value.
func (f *FakeSecretsManager) DescribeSecret(ctx context.Context, secretID string) (awsapi.Secret, error) {
	f.Record("DescribeSecret", secretID)
	if err := f.injected("DescribeSecret"); err != nil {
		return awsapi.Secret{}, err
	}
	stored, err := f.secret(secretID)
	if err != nil {
		return awsapi.Secret{}, err
	}
	return stored.meta, nil
}

// CreateSecret creates a secret with its first value.
func (f *FakeSecretsManager) CreateSecret(ctx context.Context, secret awsapi.Secret, value string) (awsapi.Secret, error) {
	f.Record("CreateSecret", secret.Name)
	if err := f.injected("CreateSecret"); err != nil {
		return awsapi.Secret{}, err
	}
	f.ensure()
	if _, exists := f.secrets[secret.Name]; exists {
		return awsapi.Secret{}, awsapi.ErrAlreadyExists
	}
	created := awsapi.Secret{ARN: f.secretARN(secret.Name), Name: secret.Name, Description: secret.Description}
	f.secrets[secret.Name] = &fakeSecret{
		meta:      created,
		value:     awsapi.SecretValue{ARN: created.ARN, Name: secret.Name, VersionID: "version-1", Value: value},
		versionNo: 1,
	}
	return created, nil
}

// PutSecretValue stores a new version of an existing secret.
func (f *FakeSecretsManager) PutSecretValue(ctx context.Context, secretID, value string) (awsapi.SecretValue, error) {
	f.Record("PutSecretValue", secretID)
	if err := f.injected("PutSecretValue"); err != nil {
		return awsapi.SecretValue{}, err
	}
	stored, err := f.secret(secretID)
	if err != nil {
		return awsapi.SecretValue{}, err
	}
	stored.versionNo++
	stored.value = awsapi.SecretValue{
		ARN:       stored.meta.ARN,
		Name:      stored.meta.Name,
		VersionID: fmt.Sprintf("version-%d", stored.versionNo),
		Value:     value,
	}
	return stored.value, nil
}

// ensure initialises the map of a zero-value fake.
func (f *FakeSecretsManager) ensure() {
	if f.secrets == nil {
		f.secrets = map[string]*fakeSecret{}
	}
}

// secret returns the stored secret, found by name or ARN, or ErrNotFound.
func (f *FakeSecretsManager) secret(secretID string) (*fakeSecret, error) {
	if stored, ok := f.secrets[secretID]; ok {
		return stored, nil
	}
	for _, stored := range f.secrets {
		if stored.meta.ARN == secretID {
			return stored, nil
		}
	}
	return nil, awsapi.ErrNotFound
}

// secretARN synthesises the ARN of a secret of the fake account.
func (f *FakeSecretsManager) secretARN(name string) string {
	return fmt.Sprintf("arn:aws:secretsmanager:%s:%s:secret:%s", regionOrDefault(f.Region), accountOrDefault(f.Account), name)
}
