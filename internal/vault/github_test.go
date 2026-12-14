package vault

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"golang.org/x/crypto/nacl/box"
)

const githubTestAuth = "test-auth-value"

func TestSealSecretRoundTripsWithARealKeypair(t *testing.T) {
	publicKey, privateKey, err := box.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	publicKeyB64 := base64.StdEncoding.EncodeToString(publicKey[:])

	sealedB64, err := SealSecret(publicKeyB64, "value-one")
	if err != nil {
		t.Fatalf("SealSecret: %v", err)
	}
	sealed, err := base64.StdEncoding.DecodeString(sealedB64)
	if err != nil {
		t.Fatalf("sealed value is not base64: %v", err)
	}
	opened, ok := box.OpenAnonymous(nil, sealed, publicKey, privateKey)
	if !ok {
		t.Fatal("OpenAnonymous failed: the sealed value does not decrypt with the test private key")
	}
	if string(opened) != "value-one" {
		t.Errorf("opened = %q, want value-one", opened)
	}
}

func TestSealSecretRejectsAnInvalidPublicKey(t *testing.T) {
	for _, key := range []string{"not base64!", base64.StdEncoding.EncodeToString([]byte("short"))} {
		if _, err := SealSecret(key, "value-one"); err == nil {
			t.Errorf("SealSecret(%q) succeeded, want an error", key)
		}
	}
}

func TestGitHubStoreNeedsAToken(t *testing.T) {
	t.Setenv("GITHUB_TOKEN", "")
	t.Setenv("GH_TOKEN", "")

	_, err := NewStore(loadTestConfig(t, testConfigGitHub), nil, nil)

	if !errors.Is(err, ErrTokenMissing) {
		t.Fatalf("NewStore error = %v, want ErrTokenMissing", err)
	}
}

func TestGitHubStoreFallsBackToGHToken(t *testing.T) {
	t.Setenv("GITHUB_TOKEN", "")
	t.Setenv("GH_TOKEN", githubTestAuth)

	store, err := NewStore(loadTestConfig(t, testConfigGitHub), nil, nil)
	if err != nil {
		t.Fatalf("NewStore error = %v", err)
	}
	if store.Kind() != KindGitHub || store.Entry("dev") != "dev" {
		t.Errorf("Kind()/Entry() = %q/%q, want github/dev", store.Kind(), store.Entry("dev"))
	}
}

func TestGitHubReadIsUnsupported(t *testing.T) {
	t.Setenv("GITHUB_TOKEN", githubTestAuth)

	store, err := NewStore(loadTestConfig(t, testConfigGitHub), nil, nil)
	if err != nil {
		t.Fatalf("NewStore error = %v", err)
	}
	if _, err := store.Read(context.Background(), "dev"); !errors.Is(err, ErrReadUnsupported) {
		t.Fatalf("Read error = %v, want ErrReadUnsupported", err)
	}
}

// githubFixture is one fake GitHub API server. It serves the public key,
// accepts secret PUTs and returns the configured pages of the list endpoint.
type githubFixture struct {
	server *httptest.Server
	mu     sync.Mutex
	puts   map[string]map[string]string
	paths  []string
	auths  []string
}

func newGitHubFixture(t *testing.T, publicKeyB64 string, pages []githubListedPage) *githubFixture {
	t.Helper()
	fixture := &githubFixture{puts: map[string]map[string]string{}}
	fixture.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fixture.mu.Lock()
		defer fixture.mu.Unlock()
		fixture.paths = append(fixture.paths, r.Method+" "+r.URL.Path)
		fixture.auths = append(fixture.auths, r.Header.Get("Authorization"))
		switch {
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/secrets/public-key"):
			_ = json.NewEncoder(w).Encode(map[string]string{"key_id": "key-1", "key": publicKeyB64})
		case r.Method == http.MethodPut && strings.Contains(r.URL.Path, "/secrets/"):
			var body map[string]string
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				http.Error(w, "bad body", http.StatusBadRequest)
				return
			}
			name := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
			fixture.puts[name] = body
			w.WriteHeader(http.StatusCreated)
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/secrets"):
			page := 0
			if r.URL.Query().Get("page") == "2" {
				page = 1
			}
			if page >= len(pages) {
				http.Error(w, "no page", http.StatusNotFound)
				return
			}
			if pages[page].next != "" {
				w.Header().Set("Link", "<"+fixture.server.URL+pages[page].next+`>; rel="next"`)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"secrets": pages[page].names})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(fixture.server.Close)
	t.Setenv("GITHUB_API_URL", fixture.server.URL)
	t.Setenv("GITHUB_TOKEN", githubTestAuth)
	t.Setenv("GH_TOKEN", "")
	return fixture
}

type githubListedPage struct {
	names []map[string]string
	next  string
}

func newGitHubTestStore(t *testing.T, fixture *githubFixture) Store {
	t.Helper()
	store, err := NewStore(loadTestConfig(t, testConfigGitHub), nil, fixture.server.Client())
	if err != nil {
		t.Fatalf("NewStore error = %v", err)
	}
	return store
}

func TestGitHubWriteSealsEveryKey(t *testing.T) {
	publicKey, privateKey, err := box.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	publicKeyB64 := base64.StdEncoding.EncodeToString(publicKey[:])
	fixture := newGitHubFixture(t, publicKeyB64, nil)

	result, err := newGitHubTestStore(t, fixture).Write(
		context.Background(), "dev",
		Payload{"SENTRY_DSN": "value-one", "GRAFANA_AUTH": "value-two"}, false,
	)
	if err != nil {
		t.Fatalf("Write error = %v", err)
	}

	if want := []string{"GRAFANA_AUTH", "SENTRY_DSN"}; !slices.Equal(result.Written, want) {
		t.Errorf("Written = %v, want %v", result.Written, want)
	}
	if len(result.Actions) != 0 {
		t.Errorf("Actions = %v, want none for github", result.Actions)
	}
	if result.Verified {
		t.Error("Verified = true, want false for github")
	}
	assertGitHubRequests(t, fixture)
	assertGitHubPuts(t, fixture, publicKey, privateKey)
}

// assertGitHubRequests proves the write used the public-key endpoint and one
// PUT per key, every call bearing the bearer token.
func assertGitHubRequests(t *testing.T, fixture *githubFixture) {
	t.Helper()
	wantPaths := []string{
		"GET /repos/Stone-IT-Cloud/tofuops/environments/dev/secrets/public-key",
		"PUT /repos/Stone-IT-Cloud/tofuops/environments/dev/secrets/GRAFANA_AUTH",
		"PUT /repos/Stone-IT-Cloud/tofuops/environments/dev/secrets/SENTRY_DSN",
	}
	if !slices.Equal(fixture.paths, wantPaths) {
		t.Errorf("requested paths = %v, want %v", fixture.paths, wantPaths)
	}
	for _, auth := range fixture.auths {
		if auth != "Bearer "+githubTestAuth {
			t.Errorf("Authorization = %q, want the bearer auth header", auth)
		}
	}
}

// assertGitHubPuts decrypts every sealed PUT body back with the test private
// key and compares it with the payload value it came from.
func assertGitHubPuts(t *testing.T, fixture *githubFixture, publicKey, privateKey *[32]byte) {
	t.Helper()
	wantValues := map[string]string{"GRAFANA_AUTH": "value-two", "SENTRY_DSN": "value-one"}
	for name, want := range wantValues {
		body, ok := fixture.puts[name]
		if !ok {
			t.Fatalf("no PUT body recorded for %s", name)
		}
		if body["key_id"] != "key-1" {
			t.Errorf("%s key_id = %q, want key-1", name, body["key_id"])
		}
		if got := unsealSecret(t, body["encrypted_value"], publicKey, privateKey); got != want {
			t.Errorf("%s decrypted to %q, want %q", name, got, want)
		}
	}
}

// unsealSecret opens one base64 sealed box with the test keypair.
func unsealSecret(t *testing.T, sealedB64 string, publicKey, privateKey *[32]byte) string {
	t.Helper()
	sealed, err := base64.StdEncoding.DecodeString(sealedB64)
	if err != nil {
		t.Fatalf("encrypted_value is not base64: %v", err)
	}
	opened, ok := box.OpenAnonymous(nil, sealed, publicKey, privateKey)
	if !ok {
		t.Fatal("encrypted_value does not decrypt with the test private key")
	}
	return string(opened)
}

func TestGitHubWriteIgnoresReplace(t *testing.T) {
	publicKey, _, err := box.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	fixture := newGitHubFixture(t, base64.StdEncoding.EncodeToString(publicKey[:]), nil)

	result, err := newGitHubTestStore(t, fixture).Write(context.Background(), "dev", Payload{"SENTRY_DSN": "value-one"}, true)
	if err != nil {
		t.Fatalf("Write error = %v", err)
	}

	if want := []string{"SENTRY_DSN"}; !slices.Equal(result.Written, want) {
		t.Errorf("Written = %v, want %v", result.Written, want)
	}
	for _, path := range fixture.paths {
		if strings.HasSuffix(path, "/secrets") {
			t.Errorf("github write called the list endpoint: %v", fixture.paths)
		}
	}
}

func TestGitHubListFollowsTheNextLink(t *testing.T) {
	fixture := newGitHubFixture(t, "unused", []githubListedPage{
		{
			names: []map[string]string{{"name": "SENTRY_DSN"}, {"name": "GRAFANA_AUTH"}},
			next:  "/repos/Stone-IT-Cloud/tofuops/environments/dev/secrets?per_page=100&page=2",
		},
		{names: []map[string]string{{"name": "GRAFANA_URL"}}},
	})

	keys, err := newGitHubTestStore(t, fixture).List(context.Background(), "dev")
	if err != nil {
		t.Fatalf("List error = %v", err)
	}

	if want := []string{"GRAFANA_AUTH", "GRAFANA_URL", "SENTRY_DSN"}; !slices.Equal(keys, want) {
		t.Errorf("List = %v, want %v", keys, want)
	}
	wantPaths := []string{
		"GET /repos/Stone-IT-Cloud/tofuops/environments/dev/secrets",
		"GET /repos/Stone-IT-Cloud/tofuops/environments/dev/secrets",
	}
	if !slices.Equal(fixture.paths, wantPaths) {
		t.Errorf("requested paths = %v, want two list calls", fixture.paths)
	}
}

func TestGitHubListDeniedStatesReadPermissionIsMissing(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer server.Close()
	t.Setenv("GITHUB_API_URL", server.URL)
	t.Setenv("GITHUB_TOKEN", githubTestAuth)

	store, err := NewStore(loadTestConfig(t, testConfigGitHub), nil, server.Client())
	if err != nil {
		t.Fatalf("NewStore error = %v", err)
	}
	_, listErr := store.List(context.Background(), "dev")
	if listErr == nil || !strings.Contains(listErr.Error(), "read permission is missing") {
		t.Fatalf("List error = %v, want it to state that read permission is missing", listErr)
	}
}
