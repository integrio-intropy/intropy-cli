package main

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// runRoot runs a top-level command with the login flags reset.
func runRoot(t *testing.T, args ...string) (string, error) {
	t.Helper()
	loginOpts.registryURL, loginOpts.provider, logoutOpts.registryURL = "", "", ""
	stdout, stderr := &bytes.Buffer{}, &bytes.Buffer{}
	resetRootIO(t, stdout, stderr)
	rootCmd.SetArgs(args)
	err := rootCmd.Execute()
	if stdout.Len() != 0 {
		t.Errorf("%v: stdout = %q", args, stdout)
	}
	return stderr.String(), err
}

// lockedRegistry requires the token its own identity provider issues.
func lockedRegistry(t *testing.T, providers int) string {
	t.Helper()
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/oauth-protected-resource":
			var list []string
			for i := range providers {
				list = append(list, fmt.Sprintf(`{"name":"p%d","issuer":%q,"client_id":"c","scope":"s"}`, i+1, srv.URL))
			}
			fmt.Fprintf(w, `{"intropy_cli":[%s]}`, strings.Join(list, ","))
		case "/.well-known/openid-configuration":
			fmt.Fprintf(w, `{"issuer":%q,"device_authorization_endpoint":%q,"token_endpoint":%q}`, srv.URL, srv.URL+"/device", srv.URL+"/token")
		case "/device":
			fmt.Fprintf(w, `{"device_code":"d","user_code":"ABC-DEF","verification_uri":%q,"interval":1}`, srv.URL+"/go")
		case "/token":
			fmt.Fprint(w, `{"access_token":"good","expires_in":3600}`)
		default:
			if r.Header.Get("Authorization") != "Bearer good" {
				w.WriteHeader(401)
				fmt.Fprint(w, `{"title":"a bearer token is required"}`)
				return
			}
			fmt.Fprint(w, ordersExport)
		}
	}))
	t.Cleanup(srv.Close)
	t.Setenv("INTROPY_REGISTRY_URL", srv.URL)
	t.Setenv("INTROPY_REGISTRY_TOKEN", "")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Chdir(t.TempDir())
	return srv.URL
}

func TestLoginOpensALockedRegistry(t *testing.T) {
	url := lockedRegistry(t, 1)
	if _, _, err := tryMessage(t, "list"); err == nil || !strings.Contains(err.Error(), "401 Unauthorized: a bearer token is required\nrun 'intropy login --registry-url "+url) {
		t.Fatalf("err = %v, want a pointer to login", err)
	}
	stderr, err := runRoot(t, "login")
	if err != nil {
		t.Fatal(err)
	}
	wantAll(t, "login", stderr, "open    "+url+"/go", "enter   ABC-DEF", "logged in to "+url)
	if strings.Contains(stderr, "good") {
		t.Error("the token was printed")
	}
	stdout, _ := runMessage(t, "list")
	wantAll(t, "list", stdout.String(), "io.example.orders.created")

	if stderr, err = runRoot(t, "logout"); err != nil || !strings.Contains(stderr, "logged out of "+url) {
		t.Errorf("logout = %q, %v", stderr, err)
	}
	if _, _, err := tryMessage(t, "list"); err == nil {
		t.Error("the registry still answers after logout")
	}
	t.Setenv("INTROPY_REGISTRY_TOKEN", "good")
	runMessage(t, "list")
	t.Setenv("INTROPY_REGISTRY_TOKEN", "bad")
	if _, _, err := tryMessage(t, "list"); err == nil || !strings.Contains(err.Error(), "INTROPY_REGISTRY_TOKEN") {
		t.Errorf("err = %v, want the variable named", err)
	}
}

func TestLoginChoosesNoProviderByGuess(t *testing.T) {
	lockedRegistry(t, 2)
	for _, args := range [][]string{{"login"}, {"login", "--provider", "nope"}} {
		if _, err := runRoot(t, args...); exitCode(err) != 2 || !strings.Contains(err.Error(), "p1, p2") {
			t.Errorf("%v: err = %v, want a usage error naming the providers", args, err)
		}
	}
	if _, err := runRoot(t, "login", "--provider", "p2"); err != nil {
		t.Error(err)
	}
	if _, err := runRoot(t, "login", "--registry-url", "http://registry.example.com"); exitCode(err) != 2 {
		t.Errorf("err = %v, want plain http refused", err)
	}
}

// A sign-in the registry refuses must not replace one that works.
func TestLoginKeepsNothingTheRegistryRefuses(t *testing.T) {
	lockedRegistry(t, 1)
	idp := os.Getenv("INTROPY_REGISTRY_URL")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/.well-known/") {
			fmt.Fprintf(w, `{"intropy_cli":[{"name":"p","issuer":%q,"client_id":"c","scope":"s"}]}`, idp)
			return
		}
		w.WriteHeader(403)
	}))
	defer srv.Close()
	if _, err := runRoot(t, "login", "--registry-url", srv.URL); err == nil || !strings.Contains(err.Error(), "ask its owner") {
		t.Errorf("err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "intropy", "credentials.json")); err == nil {
		t.Error("the refused login was kept")
	}
}
