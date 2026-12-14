package vault

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"

	"golang.org/x/crypto/nacl/box"

	"github.com/Stone-IT-Cloud/tofuops/internal/config"
	"github.com/Stone-IT-Cloud/tofuops/internal/exitcode"
)

// GitHub REST defaults. GITHUB_API_URL overrides the base URL, which is what
// tests point at an httptest server.
const (
	defaultGitHubAPIURL   = "https://api.github.com"
	gitHubAPIVersion      = "2022-11-28"
	gitHubPublicKeyPath   = "/public-key"
	gitHubListPageQuery   = "?per_page=100"
	gitHubSealedKeyBytes  = 32
	gitHubAuthEnv         = "GITHUB_TOKEN"
	gitHubFallbackAuthEnv = "GH_TOKEN"
)

// githubStore keeps one GitHub environment secret per payload key. GitHub never
// returns a value, so Read is unsupported and a payload cannot be merged.
type githubStore struct {
	cfg     *config.Config
	auth    string
	baseURL string
	client  *http.Client
}

// newGitHubStore builds the GitHub store, refusing to start without a token so
// a missing credential fails before any key is sealed.
func newGitHubStore(cfg *config.Config, httpClient *http.Client) (Store, error) {
	if cfg.GitHub.Org == "" || cfg.GitHub.Repo == "" {
		return nil, exitcode.Usagef("secrets.kind is %s but github.org and github.repo are not configured", KindGitHub)
	}
	auth := os.Getenv(gitHubAuthEnv)
	if auth == "" {
		auth = os.Getenv(gitHubFallbackAuthEnv)
	}
	if auth == "" {
		missing := ErrTokenMissing
		return nil, exitcode.Usagef("github store: set %s or %s: %w", gitHubAuthEnv, gitHubFallbackAuthEnv, missing)
	}
	baseURL := strings.TrimRight(os.Getenv("GITHUB_API_URL"), "/")
	if baseURL == "" {
		baseURL = defaultGitHubAPIURL
	}
	if httpClient == nil {
		httpClient = &http.Client{Timeout: defaultHTTPTimeout}
	}
	return &githubStore{cfg: cfg, auth: auth, baseURL: baseURL, client: httpClient}, nil
}

// Kind returns the configured store kind.
func (g *githubStore) Kind() string { return KindGitHub }

// Entry returns the GitHub environment name, which is env itself.
func (g *githubStore) Entry(env string) string { return g.cfg.SecretEntry(env) }

// Read always fails: GitHub environment secrets cannot be read back.
func (g *githubStore) Read(context.Context, string) (Payload, error) {
	return nil, exitcode.Usagef("the github store keeps one secret per key and never returns a value: %w", ErrReadUnsupported)
}

// Write seals every payload key with the repository environment public key and
// stores it as its own secret. Keys are independent, so replace has no meaning:
// the provided keys are written and no read is attempted.
func (g *githubStore) Write(ctx context.Context, env string, p Payload, _ bool) (WriteResult, error) {
	if err := p.Validate(); err != nil {
		return WriteResult{}, err
	}
	keyID, publicKey, err := g.publicKey(ctx, env)
	if err != nil {
		return WriteResult{}, err
	}
	names := p.Names()
	for _, keyName := range names {
		sealed, err := SealSecret(publicKey, p[keyName])
		if err != nil {
			return WriteResult{}, err
		}
		if err := g.putSecret(ctx, env, keyName, keyID, sealed); err != nil {
			return WriteResult{}, err
		}
	}
	return WriteResult{Actions: []Action{}, Verified: false, Written: names}, nil
}

// List returns the names of every environment secret of env, following the
// Link rel="next" pagination to the last page.
func (g *githubStore) List(ctx context.Context, env string) ([]string, error) {
	path := g.secretsPath(env) + gitHubListPageQuery
	names := []string{}
	for path != "" {
		var page struct {
			Secrets []struct {
				Name string `json:"name"`
			} `json:"secrets"`
		}
		headers, err := g.doJSON(ctx, http.MethodGet, path, nil, &page)
		if err != nil {
			return nil, err
		}
		for _, item := range page.Secrets {
			names = append(names, item.Name)
		}
		path = nextLink(headers.Get("Link"))
	}
	slices.Sort(names)
	return names, nil
}

// SealSecret seals value with a base64 libsodium public key into the base64
// sealed box GitHub expects. The value never appears in an error.
func SealSecret(publicKeyB64, value string) (string, error) {
	raw, err := base64.StdEncoding.DecodeString(publicKeyB64)
	if err != nil {
		return "", exitcode.Usagef("decode the GitHub public key: %v", err)
	}
	if len(raw) != gitHubSealedKeyBytes {
		return "", exitcode.Usagef("the GitHub public key must be %d bytes, got %d", gitHubSealedKeyBytes, len(raw))
	}
	var publicKey [gitHubSealedKeyBytes]byte
	copy(publicKey[:], raw)
	sealed, err := box.SealAnonymous(nil, []byte(value), &publicKey, rand.Reader)
	if err != nil {
		return "", exitcode.AWSf("seal the value with the GitHub public key: %v", err)
	}
	return base64.StdEncoding.EncodeToString(sealed), nil
}

// publicKey fetches the sealing key of the environment of env.
func (g *githubStore) publicKey(ctx context.Context, env string) (keyID, publicKey string, err error) {
	var body struct {
		KeyID string `json:"key_id"`
		Key   string `json:"key"`
	}
	path := g.secretsPath(env) + gitHubPublicKeyPath
	if _, err := g.doJSON(ctx, http.MethodGet, path, nil, &body); err != nil {
		return "", "", err
	}
	if body.KeyID == "" || body.Key == "" {
		return "", "", exitcode.AWSf("github GET %s: the response carries no key", path)
	}
	return body.KeyID, body.Key, nil
}

// putSecret stores one sealed environment secret.
func (g *githubStore) putSecret(ctx context.Context, env, keyName, keyID, sealed string) error {
	body := map[string]string{"encrypted_value": sealed, "key_id": keyID}
	path := g.secretsPath(env) + "/" + url.PathEscape(keyName)
	_, err := g.doJSON(ctx, http.MethodPut, path, body, nil)
	return err
}

// secretsPath is the REST path of the environment secrets of env.
func (g *githubStore) secretsPath(env string) string {
	return "/repos/" + url.PathEscape(g.cfg.GitHub.Org) + "/" + url.PathEscape(g.cfg.GitHub.Repo) +
		"/environments/" + url.PathEscape(env) + "/secrets"
}

// doJSON performs one GitHub REST call, decodes the response into out when it
// is not nil and returns the response headers for the pagination links.
func (g *githubStore) doJSON(ctx context.Context, method, path string, requestBody, out any) (http.Header, error) {
	var body io.Reader
	if requestBody != nil {
		encoded, err := json.Marshal(requestBody)
		if err != nil {
			return nil, exitcode.Usagef("encode the request for %s: %v", path, err)
		}
		body = bytes.NewReader(encoded)
	}
	request, err := http.NewRequestWithContext(ctx, method, g.requestURL(path), body)
	if err != nil {
		return nil, exitcode.Usagef("build the request for %s: %v", path, err)
	}
	request.Header.Set("Authorization", "Bearer "+g.auth)
	request.Header.Set("Accept", "application/vnd.github+json")
	request.Header.Set("X-GitHub-Api-Version", gitHubAPIVersion)
	if requestBody != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := g.client.Do(request)
	if err != nil {
		return nil, exitcode.AWSf("github %s %s: %v", method, path, err)
	}
	defer func() {
		_, _ = io.Copy(io.Discard, response.Body)
		_ = response.Body.Close()
	}()
	if response.StatusCode < 200 || response.StatusCode > 299 {
		return nil, statusError(method, path, response)
	}
	if out == nil {
		return response.Header, nil
	}
	if err := json.NewDecoder(response.Body).Decode(out); err != nil {
		return nil, exitcode.AWSf("github %s %s: decode the response: %v", method, path, err)
	}
	return response.Header, nil
}

// requestURL resolves a REST path or a pagination link against the base URL.
func (g *githubStore) requestURL(path string) string {
	if strings.HasPrefix(path, "http://") || strings.HasPrefix(path, "https://") {
		return path
	}
	return g.baseURL + path
}

// statusError names a refused GitHub call. A 401 or 403 on a read states the
// permission that is missing, because a write-only operator hits it on list.
func statusError(method, path string, response *http.Response) error {
	if response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusForbidden {
		if method == http.MethodGet {
			return exitcode.AWSf("github %s %s: HTTP %d: read permission is missing for the token", method, path, response.StatusCode)
		}
		return exitcode.AWSf("github %s %s: HTTP %d: write permission is missing for the token", method, path, response.StatusCode)
	}
	return exitcode.AWSf("github %s %s: HTTP %d", method, path, response.StatusCode)
}

// nextLink returns the rel="next" target of a Link header, or "" on the last
// page.
func nextLink(header string) string {
	for _, part := range strings.Split(header, ",") {
		fields := strings.Split(strings.TrimSpace(part), ";")
		if len(fields) < 2 {
			continue
		}
		target := strings.Trim(strings.TrimSpace(fields[0]), "<>")
		for _, field := range fields[1:] {
			if strings.TrimSpace(field) == `rel="next"` {
				return target
			}
		}
	}
	return ""
}
