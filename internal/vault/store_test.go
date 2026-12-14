package vault

import (
	"errors"
	"strings"
	"testing"

	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi"
	"github.com/Stone-IT-Cloud/tofuops/internal/awsapi/fakes"
	"github.com/Stone-IT-Cloud/tofuops/internal/config"
)

const testConfigSSM = `schema_version: 1
project: tofuops
account_id: "123456789012"
region: us-east-1
state:
  prefix: tofuops
envs: [dev, prod]
secrets:
  kind: ssm
  prefix: linia/tf
github:
  org: Stone-IT-Cloud
  repo: tofuops
`

const testConfigSM = `schema_version: 1
project: tofuops
account_id: "123456789012"
region: us-east-1
state:
  prefix: tofuops
envs: [dev, prod]
secrets:
  kind: sm
  prefix: linia/tf
github:
  org: Stone-IT-Cloud
  repo: tofuops
`

const testConfigGitHub = `schema_version: 1
project: tofuops
account_id: "123456789012"
region: us-east-1
state:
  prefix: tofuops
envs: [dev, prod]
secrets:
  kind: github
github:
  org: Stone-IT-Cloud
  repo: tofuops
`

const testConfigNone = `schema_version: 1
project: tofuops
account_id: "123456789012"
region: us-east-1
state:
  prefix: tofuops
envs: [dev, prod]
github:
  org: Stone-IT-Cloud
  repo: tofuops
`

func loadTestConfig(t *testing.T, document string) *config.Config {
	t.Helper()
	cfg, err := config.LoadBytes([]byte(document), "tofuops.yaml")
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	return cfg
}

// fakeClients satisfies Clients with the in-memory fakes.
type fakeClients struct {
	ssm awsapi.SSMAPI
	sm  awsapi.SecretsManagerAPI
}

func (f fakeClients) SSM() awsapi.SSMAPI                       { return f.ssm }
func (f fakeClients) SecretsManager() awsapi.SecretsManagerAPI { return f.sm }

func countCalls(calls []string, method string) int {
	count := 0
	for _, call := range calls {
		if strings.HasPrefix(call, method+" ") {
			count++
		}
	}
	return count
}

func TestNewStoreRejectsAnUnconfiguredStore(t *testing.T) {
	_, err := NewStore(loadTestConfig(t, testConfigNone), nil, nil)

	if !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("NewStore error = %v, want ErrNotConfigured", err)
	}
}

func TestNewStoreValidatesTheStoreConfiguration(t *testing.T) {
	cases := []struct {
		name     string
		cfg      *config.Config
		clients  Clients
		wantText string
	}{
		{
			name:     "ssm without prefix",
			cfg:      &config.Config{Secrets: config.Secrets{Kind: KindSSM}},
			clients:  fakeClients{ssm: &fakes.FakeSSM{}},
			wantText: "secrets.prefix",
		},
		{
			name:     "ssm without a client",
			cfg:      &config.Config{Secrets: config.Secrets{Kind: KindSSM, Prefix: "linia/tf"}},
			wantText: "SSM",
		},
		{
			name:     "sm without a client",
			cfg:      &config.Config{Secrets: config.Secrets{Kind: KindSM, Prefix: "linia/tf"}},
			wantText: "Secrets Manager",
		},
		{
			name:     "unknown kind",
			cfg:      &config.Config{Secrets: config.Secrets{Kind: "vault"}},
			wantText: "vault",
		},
	}
	for _, tc := range cases {
		_, err := NewStore(tc.cfg, tc.clients, nil)
		if err == nil || !strings.Contains(err.Error(), tc.wantText) {
			t.Errorf("%s: error = %v, want it to name %q", tc.name, err, tc.wantText)
		}
	}
}

func TestNewStoreRequiresGitHubOrgAndRepo(t *testing.T) {
	t.Setenv("GITHUB_TOKEN", "test-auth-value")

	_, err := NewStore(&config.Config{Secrets: config.Secrets{Kind: KindGitHub}}, nil, nil)

	if err == nil || !strings.Contains(err.Error(), "github.org") {
		t.Fatalf("NewStore error = %v, want it to name github.org", err)
	}
}
