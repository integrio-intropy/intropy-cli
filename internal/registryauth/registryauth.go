// Package registryauth gets and keeps the bearer token a message registry
// asks for.
//
// The registry signs nobody in: it trusts tokens from an identity provider
// and says which one in its OAuth protected resource metadata (RFC 9728). A
// person signs in there with the device flow (RFC 8628), which needs no
// browser on this machine. The result is kept per registry in a file only the
// user can read, beside the configuration and never in it: the configuration
// is written to be shared.
package registryauth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// EnvToken holds a bearer token to send as it is, ahead of any sign-in: for
// CI, and for registries with tokens of their own.
const EnvToken = "INTROPY_REGISTRY_TOKEN"

const (
	fileName     = "credentials.json"
	metadataPath = ".well-known/oauth-protected-resource"
	httpTimeout  = 15 * time.Second
	maxBodyBytes = 1 << 20
	// expiryMargin renews a token before a request could outlive it.
	expiryMargin = time.Minute
)

var (
	// ErrNoLogin is a registry that asks for no token.
	ErrNoLogin = errors.New("the registry requires no login")
	// ErrExpired is a sign-in that can no longer be renewed.
	ErrExpired = errors.New("the login has expired")
)

// Provider is a place to sign in for one registry.
type Provider struct {
	Name     string `json:"name"`
	Issuer   string `json:"issuer"`
	ClientID string `json:"client_id"`
	Scope    string `json:"scope"`
}

// Credential is a completed sign-in.
type Credential struct {
	Issuer        string    `json:"issuer"`
	ClientID      string    `json:"clientId"`
	Scope         string    `json:"scope"`
	TokenEndpoint string    `json:"tokenEndpoint"`
	AccessToken   string    `json:"accessToken"`
	RefreshToken  string    `json:"refreshToken,omitempty"`
	Expires       time.Time `json:"expires,omitzero"`
}

// Store keeps credentials in one directory.
type Store struct {
	dir    string
	client *http.Client
	now    func() time.Time
	sleep  func(context.Context, time.Duration) error
}

// NewStore keeps credentials in dir, the CLI's configuration directory.
func NewStore(dir string) *Store {
	return &Store{
		dir: dir,
		now: time.Now,
		sleep: func(ctx context.Context, d time.Duration) error {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(d):
				return nil
			}
		},
		client: &http.Client{
			Timeout: httpTimeout,
			// Codes and tokens go where discovery said, and nowhere that
			// points to.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

func key(registry string) string { return strings.TrimSuffix(registry, "/") }

// CheckSecure refuses a URL a token must not travel to: anything but https,
// or this machine.
func CheckSecure(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return err
	}
	ip := net.ParseIP(u.Hostname())
	if u.Host != "" && (u.Scheme == "https" || u.Scheme == "http" && (u.Hostname() == "localhost" || ip != nil && ip.IsLoopback())) {
		return nil
	}
	return fmt.Errorf("%s is not an https URL: a token sent there could be read on the way", raw)
}

// Token returns the bearer token for a registry, renewed when it is about to
// expire, or "" when there is none.
func (s *Store) Token(ctx context.Context, registry string) (string, error) {
	if token := strings.TrimSpace(os.Getenv(EnvToken)); token != "" {
		return token, CheckSecure(registry)
	}
	all, err := s.load()
	if err != nil {
		return "", err
	}
	c, ok := all[key(registry)]
	if !ok {
		return "", nil
	}
	if err := CheckSecure(registry); err != nil {
		return "", err
	}
	if c.Expires.IsZero() || s.now().Before(c.Expires.Add(-expiryMargin)) {
		return c.AccessToken, nil
	}
	if c.RefreshToken == "" {
		return "", fmt.Errorf("%w\n%s", ErrExpired, LoginHint(registry))
	}
	form := url.Values{"grant_type": {"refresh_token"}, "client_id": {c.ClientID}, "refresh_token": {c.RefreshToken}, "scope": {c.Scope}}
	renewed, err := s.token(ctx, c.TokenEndpoint, form)
	var refused *oauthError
	if errors.As(err, &refused) && (refused.Code == "invalid_grant" || refused.Code == "interaction_required") {
		return "", fmt.Errorf("%w\n%s", ErrExpired, LoginHint(registry))
	}
	if err != nil {
		return "", fmt.Errorf("renew the login: %w", err)
	}
	c.AccessToken, c.Expires = renewed.AccessToken, s.expiry(renewed)
	// A provider may rotate the refresh token, or leave the old one valid.
	if renewed.RefreshToken != "" {
		c.RefreshToken = renewed.RefreshToken
	}
	return c.AccessToken, s.Save(registry, c)
}

// LoginHint is the command that signs in to a registry.
func LoginHint(registry string) string {
	return "run 'intropy login --registry-url " + key(registry) + "'"
}

// Rejected adds to a refused request what the caller can do about it, or
// nothing for a status that is not about access.
func Rejected(status int, registry string) string {
	switch {
	case status == http.StatusUnauthorized && os.Getenv(EnvToken) != "":
		return "\nthe registry does not accept the token in " + EnvToken
	case status == http.StatusUnauthorized:
		return "\n" + LoginHint(registry)
	case status == http.StatusForbidden:
		return "\nthe account is signed in but may not read this registry; ask its owner for access"
	}
	return ""
}

// Save keeps a credential for a registry.
func (s *Store) Save(registry string, c Credential) error {
	all, err := s.load()
	if err != nil {
		return err
	}
	all[key(registry)] = c
	return s.write(all)
}

// Delete forgets a registry's credential and reports whether there was one.
func (s *Store) Delete(registry string) (bool, error) {
	all, err := s.load()
	if err != nil {
		return false, err
	}
	if _, ok := all[key(registry)]; !ok {
		return false, nil
	}
	delete(all, key(registry))
	return true, s.write(all)
}

func (s *Store) path() string { return filepath.Join(s.dir, fileName) }

func (s *Store) load() (map[string]Credential, error) {
	all := map[string]Credential{}
	data, err := os.ReadFile(s.path())
	if errors.Is(err, fs.ErrNotExist) {
		return all, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, &all); err != nil {
		return nil, fmt.Errorf("parse %s: %w\ndelete the file and log in again", s.path(), err)
	}
	return all, nil
}

func (s *Store) write(all map[string]Credential) error {
	data, err := json.MarshalIndent(all, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return err
	}
	// CreateTemp makes the file 0600, and the rename keeps that whatever was
	// there before.
	tmp, err := os.CreateTemp(s.dir, ".credentials-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(append(data, '\n'))
	if err = errors.Join(err, tmp.Close()); err != nil {
		return fmt.Errorf("write %s: %w", s.path(), err)
	}
	return os.Rename(tmp.Name(), s.path())
}

// Providers asks a registry where to sign in.
func (s *Store) Providers(ctx context.Context, registry string) ([]Provider, error) {
	u, err := url.Parse(key(registry))
	if err != nil {
		return nil, err
	}
	endpoint := u.JoinPath(metadataPath).String()
	var meta struct {
		CLI []Provider `json:"intropy_cli"`
	}
	status, err := s.get(ctx, endpoint, &meta)
	if err != nil {
		return nil, err
	}
	switch status {
	case http.StatusOK:
	case http.StatusNotFound:
		return nil, ErrNoLogin
	default:
		return nil, fmt.Errorf("the registry does not say where to sign in: GET %s returned %d\nset %s to a token instead", endpoint, status, EnvToken)
	}
	if len(meta.CLI) == 0 {
		return nil, fmt.Errorf("the registry requires a login but offers none for the CLI\nset %s to a token instead", EnvToken)
	}
	return meta.CLI, nil
}

// DeviceCode is what the user takes to a browser.
type DeviceCode struct {
	Code      string `json:"device_code"`
	UserCode  string `json:"user_code"`
	URL       string `json:"verification_uri"`
	ExpiresIn int    `json:"expires_in"`
	Interval  int    `json:"interval"`
}

type oauthError struct {
	Code        string `json:"error"`
	Description string `json:"error_description"`
}

func (e *oauthError) Error() string {
	line, _, _ := strings.Cut(e.Description, "\n")
	if line = Printable(line); line == "" {
		return Printable(e.Code)
	}
	return Printable(e.Code) + ": " + line
}

type tokenAnswer struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int    `json:"expires_in"`
}

// Login signs in at p. show is called once with what the user has to do, and
// Login then waits until it is done, refused or too late.
func (s *Store) Login(ctx context.Context, p Provider, show func(DeviceCode)) (Credential, error) {
	if err := CheckSecure(p.Issuer); err != nil {
		return Credential{}, err
	}
	var discovery struct {
		Issuer string `json:"issuer"`
		Device string `json:"device_authorization_endpoint"`
		Token  string `json:"token_endpoint"`
	}
	endpoint := strings.TrimSuffix(p.Issuer, "/") + "/.well-known/openid-configuration"
	status, err := s.get(ctx, endpoint, &discovery)
	if err != nil {
		return Credential{}, err
	}
	if status != http.StatusOK {
		return Credential{}, fmt.Errorf("GET %s returned %d", endpoint, status)
	}
	if discovery.Issuer != p.Issuer {
		return Credential{}, fmt.Errorf("%s names another issuer, %s", endpoint, Printable(discovery.Issuer))
	}
	if discovery.Device == "" {
		return Credential{}, fmt.Errorf("%s offers no sign-in with a code", p.Issuer)
	}
	for _, u := range []string{discovery.Device, discovery.Token} {
		if err := CheckSecure(u); err != nil {
			return Credential{}, err
		}
	}

	// offline_access asks for the refresh token.
	scope := p.Scope + " offline_access"
	var code DeviceCode
	if err := s.post(ctx, discovery.Device, url.Values{"client_id": {p.ClientID}, "scope": {scope}}, &code); err != nil {
		return Credential{}, err
	}
	if code.Code == "" || code.UserCode == "" {
		return Credential{}, fmt.Errorf("%s answered without a code", discovery.Device)
	}
	if err := CheckSecure(code.URL); err != nil {
		return Credential{}, err
	}
	show(code)

	interval := time.Duration(max(code.Interval, 0)) * time.Second
	if interval == 0 {
		interval = 5 * time.Second // RFC 8628's default
	}
	lifetime := time.Duration(code.ExpiresIn) * time.Second
	if lifetime <= 0 {
		lifetime = 15 * time.Minute
	}
	deadline := s.now().Add(lifetime)
	form := url.Values{"grant_type": {"urn:ietf:params:oauth:grant-type:device_code"}, "client_id": {p.ClientID}, "device_code": {code.Code}}
	for s.now().Before(deadline) {
		if err := s.sleep(ctx, interval); err != nil {
			return Credential{}, err
		}
		answer, err := s.token(ctx, discovery.Token, form)
		var pending *oauthError
		if errors.As(err, &pending) {
			switch pending.Code {
			case "authorization_pending":
				continue
			case "slow_down":
				interval += 5 * time.Second
				continue
			case "expired_token":
				return Credential{}, errCodeExpired
			}
		}
		if err != nil {
			return Credential{}, err
		}
		return Credential{
			Issuer: p.Issuer, ClientID: p.ClientID, Scope: scope, TokenEndpoint: discovery.Token,
			AccessToken: answer.AccessToken, RefreshToken: answer.RefreshToken, Expires: s.expiry(answer),
		}, nil
	}
	return Credential{}, errCodeExpired
}

var errCodeExpired = errors.New("the code expired before it was used\nlog in again for a new one")

// Check asks the registry whether it accepts the credential, so that a
// missing role shows at login and not at the first command.
func (s *Store) Check(ctx context.Context, registry string, c Credential) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, key(registry)+"/", nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+c.AccessToken)
	resp, err := s.client.Do(req)
	if err != nil {
		return 0, err
	}
	resp.Body.Close()
	return resp.StatusCode, nil
}

func (s *Store) expiry(a tokenAnswer) time.Time {
	if a.ExpiresIn <= 0 {
		return time.Time{}
	}
	return s.now().Add(time.Duration(a.ExpiresIn) * time.Second)
}

func (s *Store) token(ctx context.Context, endpoint string, form url.Values) (tokenAnswer, error) {
	var a tokenAnswer
	if err := s.post(ctx, endpoint, form, &a); err != nil {
		return a, err
	}
	if a.AccessToken == "" {
		return a, fmt.Errorf("%s answered without a token", endpoint)
	}
	return a, nil
}

func (s *Store) get(ctx context.Context, endpoint string, out any) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return 0, err
	}
	return s.do(req, out)
}

func (s *Store) post(ctx context.Context, endpoint string, form url.Values, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	var refused oauthError
	var raw json.RawMessage
	status, err := s.do(req, &raw)
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		if json.Unmarshal(raw, &refused) == nil && refused.Code != "" {
			return &refused
		}
		return fmt.Errorf("POST %s returned %d", endpoint, status)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("parse %s: %w", endpoint, err)
	}
	return nil
}

// do sends a request and decodes a JSON answer into out. An answer that is
// not JSON is an error only on success: a refusal's status says enough.
func (s *Store) do(req *http.Request, out any) (int, error) {
	req.Header.Set("Accept", "application/json")
	resp, err := s.client.Do(req)
	if err != nil {
		return 0, err // names the method and URL; the body holds the secrets
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
	if err != nil {
		return 0, fmt.Errorf("read %s: %w", req.URL, err)
	}
	if err := json.Unmarshal(data, out); err != nil && resp.StatusCode == http.StatusOK {
		return 0, fmt.Errorf("parse %s: %w", req.URL, err)
	}
	return resp.StatusCode, nil
}

// Printable drops control characters: names and codes come from servers, and
// a terminal obeys what it is sent.
func Printable(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r >= 0x7f && r < 0xa0 {
			return -1
		}
		return r
	}, s)
}
