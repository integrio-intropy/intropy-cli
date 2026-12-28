package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/pflag"
)

func TestSysUpdateOutputValidation(t *testing.T) {
	var stdout, stderr bytes.Buffer
	resetRootIO(t, &stdout, &stderr)
	t.Chdir(t.TempDir())
	t.Cleanup(func() { sysUpdateFlagValues = sysUpdateFlags{} })

	rootCmd.SetArgs([]string{"sys", "update", "--output", "yaml"})
	err := rootCmd.Execute()
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !strings.Contains(err.Error(), "invalid output format") {
		t.Errorf("unexpected error: %v", err)
	}
	if exitCode(err) != 2 {
		t.Errorf("exitCode = %d, want 2", exitCode(err))
	}
}

func TestSysUpdateRegistered(t *testing.T) {
	cmd, _, err := rootCmd.Find([]string{"sys", "update"})
	if err != nil {
		t.Fatalf("sys update not registered: %v", err)
	}
	if cmd != sysUpdateCmd {
		t.Errorf("sys update resolves to %q, want the sys update command", cmd.CommandPath())
	}
	for _, flag := range []string{"output", "dry-run", "force", "template-version", "template-repo"} {
		if cmd.Flags().Lookup(flag) == nil {
			t.Errorf("flag --%s not registered", flag)
		}
	}
}

// trySysUpdate runs sys update in the system at root against export.
func trySysUpdate(t *testing.T, root, export string, args ...string) (string, error) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(export)) }))
	defer srv.Close()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("INTROPY_REGISTRY_URL", srv.URL)
	t.Setenv("INTROPY_REGISTRY_TOKEN", "")
	t.Chdir(root)
	sysUpdateFlagValues = sysUpdateFlags{}
	// A string array flag appends to what an earlier run in this test set.
	_ = sysUpdateCmd.Flags().Lookup("message").Value.(pflag.SliceValue).Replace(nil)
	sysUpdateCmd.Flags().Lookup("message").Changed = false
	t.Cleanup(func() { sysUpdateFlagValues = sysUpdateFlags{} })
	var stdout, stderr bytes.Buffer
	resetRootIO(t, &stdout, &stderr)
	rootCmd.SetArgs(append([]string{"sys", "update"}, args...))
	err := rootCmd.Execute()
	return stderr.String(), err
}

func TestSysUpdateMovesPinsWithoutAHost(t *testing.T) {
	root := workspace(t, true, orders)
	pinIn(t, root)
	stderr, err := trySysUpdate(t, root, ordersExportV3, "--message", orders, "--dry-run")
	if err != nil || pinnedVersion(t, root) != pinV2 || !strings.Contains(stderr, "would pin "+orders+" @ "+pinV3) {
		t.Fatalf("dry run: err=%v pinned=%s stderr=%s", err, pinnedVersion(t, root), stderr)
	}
	if stderr, err = trySysUpdate(t, root, ordersExportV3, "--message", "*"); err != nil {
		t.Fatal(err)
	}
	wantAll(t, "stderr", stderr, "no system host to update", "re-pinned "+orders+" @ "+pinV3+" (was "+pinV2+")", "next: rebuild the components that use IoExampleOrdersCreated")
	if got := pinnedVersion(t, root); got != pinV3 {
		t.Errorf("pinned %s, want version 3", got)
	}
	if stderr, err = trySysUpdate(t, root, ordersExportV3, "--message", orders); err != nil || !strings.Contains(stderr, "already pinned") || strings.Contains(stderr, "rebuild") {
		t.Errorf("second run: err=%v stderr=%s", err, stderr)
	}
	if _, err = trySysUpdate(t, root, ordersExportV3, "--message", orders+"@1"); err != nil || !strings.HasSuffix(pinnedVersion(t, root), "/versions/1") {
		t.Errorf("named version: err=%v pinned=%s", err, pinnedVersion(t, root))
	}
}

func TestSysUpdatePinsAPrivateMessageTheRegistryNowHolds(t *testing.T) {
	root := workspace(t, true, orders)
	source := filepath.Join(root, "Contracts", "IoExampleOrdersCreated.cs")
	if err := os.WriteFile(source, []byte("record"), 0o644); err != nil {
		t.Fatal(err)
	}
	stderr, err := trySysUpdate(t, root, ordersExport, "--message", orders)
	if err != nil || pinnedVersion(t, root) != pinV2 {
		t.Fatalf("err=%v pinned=%s", err, pinnedVersion(t, root))
	}
	wantAll(t, "stderr", stderr, "pinned "+orders, "delete ", "IoExampleOrdersCreated.cs")
	if _, err := os.Stat(source); err != nil {
		t.Errorf("the hand-written contract is the user's to delete: %v", err)
	}
}

func TestSysUpdateMessageErrors(t *testing.T) {
	root := workspace(t, true, orders)
	pinIn(t, root)
	for name, c := range map[string]struct {
		args []string
		code int
		want string
	}{
		"not used by the system":   {[]string{"--message", "a.b"}, 2, "no component of this system uses a.b"},
		"twice":                    {[]string{"--message", orders, "--message", orders + "@1"}, 2, "twice"},
		"every pin and one":        {[]string{"--message", "*", "--message", orders}, 2, "give it alone"},
		"an unknown version":       {[]string{"--message", orders + "@7"}, 1, "versions: 1, 2"},
		"a registry for no reason": {[]string{"--registry-url", "https://registry.example"}, 2, "need --message"},
	} {
		if _, err := trySysUpdate(t, root, ordersExport, c.args...); exitCode(err) != c.code || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want exit %d and %q", name, err, c.code, c.want)
		}
	}
	if pinnedVersion(t, root) != pinV2 {
		t.Error("a refused update moved the pin")
	}
}
