package awsapi

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Stone-IT-Cloud/tofuops/internal/exitcode"
)

// Compile-time proof that every real adapter satisfies its port.
var (
	_ STSAPI            = (*RealSTS)(nil)
	_ BucketAPI         = (*RealBucket)(nil)
	_ KMSAPI            = (*RealKMS)(nil)
	_ IAMAPI            = (*RealIAM)(nil)
	_ DynamoAPI         = (*RealDynamo)(nil)
	_ SSMAPI            = (*RealSSM)(nil)
	_ SecretsManagerAPI = (*RealSecretsManager)(nil)
)

// isolateCredentials strips every ambient AWS setting so the default chain has
// nothing to resolve and no call can reach the network.
func isolateCredentials(t *testing.T) {
	t.Helper()
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		if strings.HasPrefix(key, "AWS_") {
			t.Setenv(key, "")
		}
	}
	tmp := t.TempDir()
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(tmp, "config"))
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(tmp, "credentials"))
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)
}

func TestNewWithoutCredentialsFailsCallerIdentity(t *testing.T) {
	isolateCredentials(t)

	clients, err := New(context.Background(), "us-east-1")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	identity, err := clients.STS().CallerIdentity(context.Background())
	if err == nil {
		t.Fatalf("CallerIdentity returned %+v without credentials, want an error", identity)
	}
	var exitErr *exitcode.Error
	if !errors.As(err, &exitErr) || exitErr.Code != exitcode.AWS {
		t.Errorf("CallerIdentity error = %v, want an exit code %d error", err, exitcode.AWS)
	}
	if identity != (Identity{}) {
		t.Errorf("identity = %+v, want the zero value", identity)
	}
}

func TestNewWiresEveryPort(t *testing.T) {
	isolateCredentials(t)

	clients, err := New(context.Background(), "us-east-1")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ports := map[string]any{
		"STS":            clients.STS(),
		"Bucket":         clients.Bucket(),
		"KMS":            clients.KMS(),
		"IAM":            clients.IAM(),
		"Dynamo":         clients.Dynamo(),
		"SSM":            clients.SSM(),
		"SecretsManager": clients.SecretsManager(),
		"Discovery":      clients.Discovery(),
	}
	for name, port := range ports {
		if port == nil {
			t.Errorf("Clients.%s() returned nil", name)
		}
	}
}
