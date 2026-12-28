package system

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/integrio-intropy/intropy-cli/internal/command"
	"github.com/integrio-intropy/intropy-cli/internal/contracts"
	"github.com/integrio-intropy/intropy-cli/internal/template"
)

const (
	shipped   = "io.example.orders.shipped"
	shippedV1 = "/schemagroups/io.example.orders/schemas/order-shipped/versions/1"
	shippedV2 = "/schemagroups/io.example.orders/schemas/order-shipped/versions/2"
)

// checkWorkspace is a system folder with a host whose record carries the
// message at recorded, and a contracts project. It returns both paths.
func checkWorkspace(t *testing.T, recorded string) (host, lib string) {
	t.Helper()
	ws := t.TempDir()
	host, lib = filepath.Join(ws, "order-flow"), filepath.Join(ws, "Contracts")
	message := map[string]any{template.KeyName: shipped}
	if recorded != "" {
		message[template.KeySchema] = recorded
	}
	scaffold(t, host, template.Scaffold{Role: template.RoleSystemHost, Values: map[string]any{"messages": []any{message}}})
	scaffold(t, lib, template.Scaffold{Role: template.RoleSharedLibrary, Values: map[string]any{template.KeyName: "Contracts"}})
	return host, lib
}

func scaffold(t *testing.T, dir string, s template.Scaffold) {
	t.Helper()
	if err := template.WriteScaffold(dir, s); err != nil {
		t.Fatal(err)
	}
}

func lockShipped(t *testing.T, lib, version string) {
	t.Helper()
	lock := &contracts.Lock{Messages: []contracts.Entry{
		{Message: shipped, SchemaVersion: version, Contract: "OrderShipped", File: "schemas/shipped.json"},
		{Message: "io.example.orders.unused", SchemaVersion: shippedV1, Contract: "Unused", File: "schemas/unused.json"},
	}}
	if err := lock.Save(lib); err != nil {
		t.Fatal(err)
	}
}

// fakeDotnet puts a dotnet on PATH that runs script, so the check goes
// through the real graph runner without an SDK.
func fakeDotnet(t *testing.T, script string) {
	t.Helper()
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "dotnet"), []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// fakeGraph makes the host's graph verb print these messagegroups.
func fakeGraph(t *testing.T, groups string) {
	t.Helper()
	fakeDotnet(t, `[ "$1" = build ] && exit 0
cat <<'JSON'
{"apiVersion":"topology.intropy.io/v1","system":"order-flow","messagegroups":`+groups+`}
JSON`)
}

func declaring(schema string) string {
	if schema != "" {
		schema = `,"schema":"` + schema + `"`
	}
	return `[{"messages":[{"name":"` + shipped + `"` + schema + `},{"name":"internal"}]}]`
}

func runCheck(t *testing.T, dir string) (stdout, stderr string, err error) {
	t.Helper()
	var out, errOut bytes.Buffer
	err = Check(t.Context(), CheckOptions{StartDir: dir, Stdout: &out, Stderr: &errOut})
	return out.String(), errOut.String(), err
}

func snapshot(t *testing.T, root string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(p)
		files[p] = string(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func TestCheckPassesWhenThePinsMatch(t *testing.T) {
	host, lib := checkWorkspace(t, shippedV2)
	lockShipped(t, lib, shippedV2)
	fakeGraph(t, declaring(shippedV2))
	stdout, stderr, err := runCheck(t, host)
	if err != nil {
		t.Fatalf("Check: %v\n%s", err, stderr)
	}
	if want := "ok: 1 registry pin(s) match contracts.lock.json\n"; stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
}

func TestCheckFailsOnDrift(t *testing.T) {
	const update, byHand = "intropy sys update", "edited by hand"
	for name, tc := range map[string]struct {
		recorded, locked, declared string
		line, hint, notHint        string
	}{
		"lock re-pinned": {
			recorded: shippedV1, locked: shippedV2, declared: shippedV1,
			line: "host declares " + shipped + " @ " + shippedV1 + "; the system pins " + shippedV2 + " in contracts.lock.json",
			hint: update, notHint: byHand,
		},
		"host edited to another version": {
			recorded: shippedV2, locked: shippedV2, declared: shippedV1,
			line: "host declares " + shipped + " @ " + shippedV1 + "; the system pins " + shippedV2 + " in contracts.lock.json",
			hint: byHand, notHint: update,
		},
		"declared without its pin": {
			recorded: shippedV2, locked: shippedV2, declared: "",
			line: "host declares " + shipped + " without its pin; the system pins " + shippedV2 + " in contracts.lock.json",
			hint: byHand, notHint: update,
		},
		"missing lock": {
			recorded: shippedV2, declared: shippedV2,
			line: "host declares " + shipped + " @ " + shippedV2 + ", which contracts.lock.json does not pin",
			hint: "intropy sys update --message <message>", notHint: byHand,
		},
	} {
		t.Run(name, func(t *testing.T) {
			host, lib := checkWorkspace(t, tc.recorded)
			if tc.locked != "" {
				lockShipped(t, lib, tc.locked)
			}
			fakeGraph(t, declaring(tc.declared))
			before := snapshot(t, filepath.Dir(host))
			stdout, stderr, err := runCheck(t, host)
			if err == nil {
				t.Fatal("Check passed on drift")
			}
			if stdout != "" {
				t.Errorf("stdout = %q, want nothing", stdout)
			}
			if strings.Count(stderr, tc.line+"\n") != 1 {
				t.Errorf("stderr = %q, want the line %q once", stderr, tc.line)
			}
			if !strings.Contains(err.Error(), tc.hint) || strings.Contains(err.Error(), tc.notHint) {
				t.Errorf("error = %q, want a hint with %q and not %q", err, tc.hint, tc.notHint)
			}
			after := snapshot(t, filepath.Dir(host))
			if len(after) != len(before) {
				t.Errorf("files changed: %d before, %d after", len(before), len(after))
			}
			for p, data := range before {
				if after[p] != data {
					t.Errorf("%s changed", p)
				}
			}
		})
	}
}

func TestCheckPassesWithoutALockWhenTheHostDeclaresNoPins(t *testing.T) {
	host, _ := checkWorkspace(t, "")
	fakeGraph(t, declaring(""))
	stdout, _, err := runCheck(t, host)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(stdout, "ok: 0 ") {
		t.Errorf("stdout = %q", stdout)
	}
}

func TestCheckRefusesAnotherLockVersion(t *testing.T) {
	host, lib := checkWorkspace(t, shippedV2)
	if err := os.WriteFile(filepath.Join(lib, contracts.LockFileName), []byte(`{"lockVersion":99,"messages":[]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	fakeGraph(t, declaring(shippedV2))
	if _, _, err := runCheck(t, host); err == nil || !strings.Contains(err.Error(), "lockVersion is 99") {
		t.Errorf("error = %v, want the lock version refused", err)
	}
}

func TestCheckFailsWhenItCannotReadTheGraph(t *testing.T) {
	for name, tc := range map[string]struct{ script, want string }{
		"build fails": {`echo "error CS1002: ; expected"; exit 1`, "CS1002"},
		"graph fails": {`[ "$1" = build ] && exit 0; echo "no such verb" >&2; exit 3`, "no such verb"},
	} {
		t.Run(name, func(t *testing.T) {
			host, lib := checkWorkspace(t, shippedV2)
			lockShipped(t, lib, shippedV2)
			fakeDotnet(t, tc.script)
			stdout, _, err := runCheck(t, host)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %v, want %q", err, tc.want)
			}
			if stdout != "" {
				t.Errorf("stdout = %q", stdout)
			}
		})
	}
	t.Run("undecodable message group", func(t *testing.T) {
		host, lib := checkWorkspace(t, shippedV2)
		lockShipped(t, lib, shippedV2)
		fakeGraph(t, `[{"messages":{"`+shipped+`":{}}}]`)
		if _, _, err := runCheck(t, host); err == nil || !strings.Contains(err.Error(), "messagegroups[0]") {
			t.Errorf("error = %v, want the group refused", err)
		}
	})
	t.Run("dotnet missing", func(t *testing.T) {
		host, _ := checkWorkspace(t, "")
		t.Setenv("PATH", t.TempDir())
		if _, _, err := runCheck(t, host); !errors.Is(err, command.ErrNotInstalled) {
			t.Errorf("error = %v, want ErrNotInstalled", err)
		}
	})
	t.Run("interrupted", func(t *testing.T) {
		host, _ := checkWorkspace(t, "")
		fakeGraph(t, declaring(""))
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		var out bytes.Buffer
		if err := Check(ctx, CheckOptions{StartDir: host, Stdout: &out, Stderr: &out}); !errors.Is(err, context.Canceled) {
			t.Errorf("error = %v, want context.Canceled", err)
		}
	})
}

func TestCheckRefusesAWorkspaceItCannotJudge(t *testing.T) {
	t.Run("several contracts projects", func(t *testing.T) {
		host, lib := checkWorkspace(t, shippedV2)
		scaffold(t, lib+"2", template.Scaffold{Role: template.RoleSharedLibrary})
		if _, _, err := runCheck(t, host); err == nil || !strings.Contains(err.Error(), "2 shared contract projects") {
			t.Errorf("error = %v", err)
		}
	})
	t.Run("unreadable contracts record", func(t *testing.T) {
		host, lib := checkWorkspace(t, "")
		if err := os.WriteFile(filepath.Join(lib, template.ScaffoldRelPath), []byte("{"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, _, err := runCheck(t, host); err == nil || !strings.Contains(err.Error(), "no contracts project found") {
			t.Errorf("error = %v", err)
		}
	})
	t.Run("not a host", func(t *testing.T) {
		host, lib := checkWorkspace(t, "")
		for _, dir := range []string{lib, filepath.Dir(host)} {
			if _, _, err := runCheck(t, dir); err == nil || !strings.Contains(err.Error(), "from the system host directory") {
				t.Errorf("%s: error = %v", dir, err)
			}
		}
	})
}
