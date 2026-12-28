package registryauth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// idp is a registry's metadata and the identity provider it names, in one
// server. Token answers are taken from the queue.
type idp struct {
	*httptest.Server
	providers string
	device    string
	issuer    string
	answers   []string
	forms     []map[string]string
}

func newIDP(t *testing.T) *idp {
	i := &idp{}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/oauth-protected-resource", func(w http.ResponseWriter, _ *http.Request) {
		if i.providers == "" {
			http.NotFound(w, nil)
			return
		}
		fmt.Fprint(w, i.providers)
	})
	mux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintf(w, `{"issuer":%q,"device_authorization_endpoint":%q,"token_endpoint":%q}`, i.issuer, i.URL+"/device", i.URL+"/token")
	})
	form := func(r *http.Request) {
		_ = r.ParseForm()
		f := map[string]string{}
		for k := range r.PostForm {
			f[k] = r.PostForm.Get(k)
		}
		i.forms = append(i.forms, f)
	}
	mux.HandleFunc("POST /device", func(w http.ResponseWriter, r *http.Request) { form(r); fmt.Fprint(w, i.device) })
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		form(r)
		a := i.answers[0]
		i.answers = i.answers[1:]
		if strings.Contains(a, `"error"`) {
			w.WriteHeader(400)
		}
		fmt.Fprint(w, a)
	})
	i.Server = httptest.NewServer(mux)
	t.Cleanup(i.Close)
	i.issuer = i.URL
	i.device = fmt.Sprintf(`{"device_code":"dev","user_code":"ABC","verification_uri":"%s/go","expires_in":60,"interval":2}`, i.URL)
	return i
}

func newTestStore(t *testing.T) (*Store, *time.Time, *[]time.Duration) {
	t.Setenv(EnvToken, "")
	s := NewStore(filepath.Join(t.TempDir(), "intropy"))
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var slept []time.Duration
	s.now = func() time.Time { return now }
	s.sleep = func(_ context.Context, d time.Duration) error { slept = append(slept, d); now = now.Add(d); return nil }
	return s, &now, &slept
}

var ctx = context.Background()

func TestProviders(t *testing.T) {
	s, _, _ := newTestStore(t)
	i := newIDP(t)
	if _, err := s.Providers(ctx, i.URL); !errors.Is(err, ErrNoLogin) {
		t.Errorf("err = %v, want ErrNoLogin", err)
	}
	i.providers = `{"intropy_cli":[]}`
	if _, err := s.Providers(ctx, i.URL); err == nil || !strings.Contains(err.Error(), EnvToken) {
		t.Errorf("err = %v, want the token variable offered", err)
	}
	i.providers = `{"intropy_cli":[{"name":"acme","issuer":"https://idp","client_id":"c","scope":"s"}]}`
	p, err := s.Providers(ctx, i.URL+"/")
	if err != nil || len(p) != 1 || p[0] != (Provider{"acme", "https://idp", "c", "s"}) {
		t.Errorf("providers = %+v, %v", p, err)
	}
}

func TestLogin(t *testing.T) {
	s, now, slept := newTestStore(t)
	i := newIDP(t)
	i.answers = []string{`{"error":"authorization_pending"}`, `{"error":"slow_down"}`, `{"access_token":"a1","refresh_token":"r1","expires_in":3600}`}
	shown := 0
	c, err := s.Login(ctx, Provider{Issuer: i.URL, ClientID: "cli", Scope: "read"}, func(d DeviceCode) {
		shown++
		if d.UserCode != "ABC" || d.URL != i.URL+"/go" {
			t.Errorf("code = %+v", d)
		}
	})
	if err != nil || shown != 1 || c.AccessToken != "a1" || c.RefreshToken != "r1" || !c.Expires.Equal(now.Add(time.Hour)) {
		t.Fatalf("credential = %+v, %v", c, err)
	}
	if fmt.Sprint(*slept) != "[2s 2s 7s]" {
		t.Errorf("waits = %v", *slept)
	}
	if f := i.forms[0]; f["client_id"] != "cli" || f["scope"] != "read offline_access" {
		t.Errorf("device request = %v", f)
	}
	if f := i.forms[1]; f["device_code"] != "dev" || f["grant_type"] != "urn:ietf:params:oauth:grant-type:device_code" {
		t.Errorf("token request = %v", f)
	}
}

func TestLoginRefusals(t *testing.T) {
	s, _, _ := newTestStore(t)
	i := newIDP(t)
	login := func() error {
		_, err := s.Login(ctx, Provider{Issuer: i.URL, ClientID: "cli", Scope: "read"}, func(DeviceCode) {})
		return err
	}
	i.answers = []string{`{"error":"access_denied","error_description":"No.\nTrace: 1"}`}
	if err := login(); err == nil || err.Error() != "access_denied: No." {
		t.Errorf("err = %v", err)
	}
	i.answers = nil
	for range 40 {
		i.answers = append(i.answers, `{"error":"authorization_pending"}`)
	}
	if err := login(); !errors.Is(err, errCodeExpired) {
		t.Errorf("err = %v, want the code expired", err)
	}
	i.device = `{"device_code":"d","user_code":"u","verification_uri":"http://phish.example"}`
	if err := login(); err == nil || !strings.Contains(err.Error(), "phish.example") {
		t.Errorf("err = %v, want a page without https refused", err)
	}
	i.issuer = "https://someone.else"
	if err := login(); err == nil || !strings.Contains(err.Error(), "another issuer") {
		t.Errorf("err = %v", err)
	}
	if _, err := s.Login(ctx, Provider{Issuer: "http://idp.example"}, nil); err == nil {
		t.Error("an issuer without https was accepted")
	}
}

func TestToken(t *testing.T) {
	s, now, _ := newTestStore(t)
	i := newIDP(t)
	const registry = "https://registry.example.com"
	if token, err := s.Token(ctx, registry); token != "" || err != nil {
		t.Errorf("without a login: %q, %v", token, err)
	}
	c := Credential{ClientID: "cli", Scope: "read", TokenEndpoint: i.URL + "/token", AccessToken: "a1", RefreshToken: "r1", Expires: now.Add(time.Hour)}
	if err := s.Save(registry+"/", c); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(s.path()); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("credentials file: %v, %v, want it private", info.Mode(), err)
	}
	token := func() (string, error) { return s.Token(ctx, registry) }
	if got, err := token(); got != "a1" || err != nil {
		t.Errorf("token = %q, %v", got, err)
	}
	if got, _ := s.Token(ctx, "https://other.example.com"); got != "" {
		t.Error("another registry got the token")
	}

	*now = now.Add(time.Hour - 30*time.Second)
	i.answers = []string{`{"access_token":"a2","refresh_token":"r2","expires_in":3600}`}
	if got, err := token(); got != "a2" || err != nil {
		t.Errorf("renewed token = %q, %v", got, err)
	}
	if f := i.forms[0]; f["refresh_token"] != "r1" || f["client_id"] != "cli" {
		t.Errorf("request = %v", f)
	}
	if got, err := token(); got != "a2" || err != nil || len(i.forms) != 1 {
		t.Errorf("the renewed token was not kept: %q, %v", got, err)
	}
	*now = now.Add(2 * time.Hour)
	i.answers = []string{`{"error":"invalid_grant"}`, `{"error":"temporarily_unavailable"}`}
	if _, err := token(); !errors.Is(err, ErrExpired) || !strings.Contains(err.Error(), "intropy login --registry-url "+registry) {
		t.Errorf("err = %v, want a pointer to login", err)
	}
	if _, err := token(); err == nil || errors.Is(err, ErrExpired) {
		t.Errorf("err = %v, want an outage not taken for an expired login", err)
	}

	t.Setenv(EnvToken, " from-env\n")
	if got, err := token(); got != "from-env" || err != nil {
		t.Errorf("token = %q, %v", got, err)
	}
	if _, err := s.Token(ctx, "http://registry.example.com"); err == nil {
		t.Error("a token was given out for plain http")
	}
	if got, err := s.Token(ctx, "http://127.0.0.1:8787"); got == "" || err != nil {
		t.Errorf("this machine: %q, %v", got, err)
	}

	if removed, err := s.Delete(registry); !removed || err != nil {
		t.Errorf("Delete = %v, %v", removed, err)
	}
	if removed, _ := s.Delete(registry); removed {
		t.Error("deleted twice")
	}
	if data, _ := os.ReadFile(s.path()); !json.Valid(data) || strings.Contains(string(data), "r2") {
		t.Errorf("file after logout = %s", data)
	}
}

func TestPrintable(t *testing.T) {
	if got := Printable("a\x1b[2J\u009bb\nå"); got != "a[2Jbå" {
		t.Errorf("Printable = %q", got)
	}
}
