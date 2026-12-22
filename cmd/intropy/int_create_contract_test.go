package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/integrio-intropy/intropy-cli/internal/contracts"
	"github.com/integrio-intropy/intropy-cli/internal/system"
	"github.com/integrio-intropy/intropy-cli/internal/template"
	"github.com/integrio-intropy/intropy-cli/internal/xregistry"
)

const ordersExport = `{
  "messagegroups": {"io.example.orders": {"messagegroupid": "io.example.orders", "messages": {
    "io.example.orders.created": {"messageid": "io.example.orders.created", "versions": {"1": {
      "versionid": "1", "isdefault": true,
      "dataschemaxid": "/schemagroups/io.example.orders/schemas/order-created.v1"}}}}}},
  "schemagroups": {"io.example.orders": {"schemagroupid": "io.example.orders", "schemas": {
    "order-created.v1": {"schemaid": "order-created.v1", "versions": {
      "1": {"versionid": "1", "isdefault": false, "xid": "/schemagroups/io.example.orders/schemas/order-created.v1/versions/1", "format": "JsonSchema/draft/2020-12", "schema": {"type": "object"}},
      "2": {"versionid": "2", "isdefault": true, "xid": "/schemagroups/io.example.orders/schemas/order-created.v1/versions/2", "format": "JsonSchema/draft/2020-12", "schema": {"type": "object", "required": ["id"]}}}}}}}
}`

const pinV2 = "/schemagroups/io.example.orders/schemas/order-created.v1/versions/2"

// fakeReader is a Reader over a fixed document, or one that fails.
type fakeReader struct {
	doc     string
	err     error
	fetches *int
}

func (f fakeReader) Export(context.Context) (*xregistry.Export, error) {
	if f.fetches != nil {
		*f.fetches++
	}
	if f.err != nil {
		return nil, f.err
	}
	var doc xregistry.Export
	if err := json.Unmarshal([]byte(f.doc), &doc); err != nil {
		return nil, err
	}
	return &doc, nil
}

func (fakeReader) Source() string        { return "https://registry.example" }
func (fakeReader) URL(xid string) string { return "https://registry.example" + xid }

// fakeRegistry serves ordersExport and counts fetches.
func fakeRegistry(t *testing.T, fetches *int) xregistry.Reader {
	t.Helper()
	return fakeReader{doc: ordersExport, fetches: fetches}
}

// workspace writes scaffold records under a fresh system folder: a
// contracts project, and an extractor per published message.
func workspace(t *testing.T, withContracts bool, publishes ...string) string {
	t.Helper()
	root := t.TempDir()
	if withContracts {
		if err := template.WriteScaffold(filepath.Join(root, "Contracts"), template.Scaffold{
			SchemaVersion: template.ScaffoldSchemaVersion, Template: "shared-contracts",
			Role: template.RoleSharedLibrary, Values: map[string]any{"name": "Contracts"},
		}); err != nil {
			t.Fatal(err)
		}
	}
	for i, m := range publishes {
		if err := template.WriteScaffold(filepath.Join(root, "extractor"+string(rune('a'+i))), template.Scaffold{
			SchemaVersion: template.ScaffoldSchemaVersion, Template: "extractor",
			BlockKind: template.BlockKindExtractor, Values: map[string]any{"appId": "x", "publishes": m},
		}); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func add(t *testing.T, root, message string, load xregistry.Reader) (string, error) {
	t.Helper()
	var stderr bytes.Buffer
	err := addMessage(context.Background(), &stderr, message, "", root, load, time.Now())
	return stderr.String(), err
}

func resolveIn(t *testing.T, root, message, direction string) (*messageOrigin, string, error) {
	t.Helper()
	facts, _ := system.LoadWorkspaceFacts(root)
	var stderr bytes.Buffer
	o, err := resolveMessageOrigin(&stderr, message, direction, root, facts)
	return o, stderr.String(), err
}

func TestMessageAddPinsTheDefaultVersion(t *testing.T) {
	fetches := 0
	root := workspace(t, true)
	stderr, err := add(t, root, "io.example.orders.created", fakeRegistry(t, &fetches))
	if err != nil {
		t.Fatal(err)
	}
	lock, _ := contracts.Load(filepath.Join(root, "Contracts"))
	e, ok := lock.Entry("io.example.orders.created")
	if !ok || e.SchemaVersion != pinV2 || e.Contract != "IoExampleOrdersCreated" || e.Group != "io.example.orders" {
		t.Fatalf("lock entry = %+v", e)
	}
	doc, _ := os.ReadFile(filepath.Join(root, "Contracts", filepath.FromSlash(e.File)))
	if !strings.Contains(string(doc), `"required"`) {
		t.Errorf("vendored %q, want version 2", doc)
	}
	if !strings.Contains(stderr, "pinned io.example.orders.created @ "+pinV2) {
		t.Errorf("stderr = %q", stderr)
	}

	stderr, err = add(t, root, "io.example.orders.created", fakeRegistry(t, &fetches))
	if err != nil || !strings.Contains(stderr, "is pinned by this system @ "+pinV2) || strings.Contains(stderr, "vendored") {
		t.Errorf("second add: err=%v stderr=%q, want the current pin kept", err, stderr)
	}
}

// ordersExportV3 is ordersExport after the registry released version 3 of
// the schema and made it the default.
var ordersExportV3 = strings.NewReplacer(
	`"2": {"versionid": "2", "isdefault": true`, `"2": {"versionid": "2", "isdefault": false`,
	`"required": ["id"]}}}}}}}`, `"required": ["id"]}},
      "3": {"versionid": "3", "isdefault": true, "xid": "/schemagroups/io.example.orders/schemas/order-created.v1/versions/3", "format": "JsonSchema/draft/2020-12", "schema": {"type": "object", "required": ["id", "total"]}}}}}}}`,
).Replace(ordersExport)

const pinV3 = "/schemagroups/io.example.orders/schemas/order-created.v1/versions/3"

func TestMessageAddRepinsToTheNewDefaultVersion(t *testing.T) {
	root := workspace(t, true)
	var stderr bytes.Buffer
	if err := addMessage(context.Background(), &stderr, "io.example.orders.created", "OrderCreated", root, fakeRegistry(t, nil), time.Now()); err != nil {
		t.Fatal(err)
	}
	stderr.Reset()
	if err := addMessage(context.Background(), &stderr, "io.example.orders.created", "", root, fakeReader{doc: ordersExportV3}, time.Now()); err != nil {
		t.Fatal(err)
	}
	lock, _ := contracts.Load(filepath.Join(root, "Contracts"))
	e, _ := lock.Entry("io.example.orders.created")
	if e.SchemaVersion != pinV3 || e.Contract != "OrderCreated" {
		t.Fatalf("lock entry = %+v, want version 3 with the contract kept", e)
	}
	doc, _ := os.ReadFile(filepath.Join(root, "Contracts", filepath.FromSlash(e.File)))
	if !strings.Contains(string(doc), `"total"`) {
		t.Errorf("vendored %q, want version 3", doc)
	}
	for _, want := range []string{"re-pinned io.example.orders.created @ " + pinV3 + " (was " + pinV2 + ")", "intropy sys update"} {
		if !strings.Contains(stderr.String(), want) {
			t.Errorf("stderr missing %q:\n%s", want, stderr.String())
		}
	}
}

func TestMessageAddRefusesToRenameAPinsContract(t *testing.T) {
	root := workspace(t, true)
	if _, err := add(t, root, "io.example.orders.created", fakeRegistry(t, nil)); err != nil {
		t.Fatal(err)
	}
	fetches := 0
	var stderr bytes.Buffer
	err := addMessage(context.Background(), &stderr, "io.example.orders.created", "OrderCreated", root, fakeRegistry(t, &fetches), time.Now())
	if err == nil || !strings.Contains(err.Error(), "conflicts with the pin's contract IoExampleOrdersCreated") || fetches != 0 {
		t.Errorf("err=%v fetches=%d, want a refusal before reading the registry", err, fetches)
	}
}

func TestMessageAddNamesTheContract(t *testing.T) {
	fetches := 0
	root := workspace(t, true)
	var stderr bytes.Buffer
	if err := addMessage(context.Background(), &stderr, "io.example.orders.created", "OrderCreated", root, fakeRegistry(t, &fetches), time.Now()); err != nil {
		t.Fatal(err)
	}
	lock, _ := contracts.Load(filepath.Join(root, "Contracts"))
	if e, _ := lock.Entry("io.example.orders.created"); e.Contract != "OrderCreated" {
		t.Errorf("contract = %q, want OrderCreated", e.Contract)
	}
}

func TestMessageAddBeforeTheContractsProjectExists(t *testing.T) {
	fetches := 0
	root := t.TempDir()
	if _, err := add(t, root, "io.example.orders.created", fakeRegistry(t, &fetches)); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "Contracts")
	if !contracts.PinsOnly(dir) {
		t.Fatal("want the pins in Contracts/ and nothing else")
	}
	if got := contractsProject(root); got != dir {
		t.Errorf("contractsProject = %q, want the pins folder", got)
	}
}

func TestMessageAddNamesTheNearestMessages(t *testing.T) {
	fetches := 0
	_, err := add(t, workspace(t, true), "io.example.orders.creatd", fakeRegistry(t, &fetches))
	if err == nil || !strings.Contains(err.Error(), "not found in https://registry.example") || !strings.Contains(err.Error(), "closest: io.example.orders.created") {
		t.Errorf("err = %v", err)
	}
}

func TestMessageAddReadsAnExportFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "export.json")
	if err := os.WriteFile(path, []byte(ordersExport), 0o644); err != nil {
		t.Fatal(err)
	}
	load, err := registryReader(path, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := add(t, workspace(t, true), "io.example.orders.created", load); err != nil {
		t.Fatal(err)
	}
	if _, err := registryReader(path, "https://registry.example"); err == nil {
		t.Error("--from with --registry-url must be refused")
	}
}

func TestMessageAddReportsAnUnreadableSource(t *testing.T) {
	broken := fakeReader{err: errors.New("connection refused")}
	if _, err := add(t, workspace(t, true), "io.example.orders.created", broken); err == nil || !strings.Contains(err.Error(), "connection refused") {
		t.Errorf("err = %v", err)
	}
}

func TestIntCreateResolvesAPinnedMessageLocally(t *testing.T) {
	fetches := 0
	root := workspace(t, true)
	if _, err := add(t, root, "io.example.orders.created", fakeRegistry(t, &fetches)); err != nil {
		t.Fatal(err)
	}
	o, stderr, err := resolveIn(t, root, "io.example.orders.created", template.MessageDirectionSubscribe)
	if err != nil || o.pinned == nil {
		t.Fatalf("origin=%+v err=%v", o, err)
	}
	if !strings.Contains(stderr, "is pinned by this system @ "+pinV2) {
		t.Errorf("stderr = %q", stderr)
	}
	rv := o.renderValues()[template.ReservedRegistryMessageKey].(map[string]any)
	if rv["schemaVersion"] != pinV2 || rv["contract"] != "IoExampleOrdersCreated" {
		t.Errorf("render values = %v", rv)
	}
	fixed, err := o.fixedValues(map[string]any{})
	if err != nil || fixed["payloadType"] != "IoExampleOrdersCreated" {
		t.Errorf("fixed = %v err = %v, want the pinned contract as the payload type", fixed, err)
	}
	if _, err := o.fixedValues(map[string]any{"payloadType": "IoExampleOrdersCreated"}); err != nil {
		t.Errorf("the pinned type set explicitly: %v", err)
	}
	if _, err := o.fixedValues(map[string]any{"payloadType": "Mine"}); err == nil {
		t.Error("a different payload type must be refused: the pin names the type")
	}
}

func TestIntCreateAsksForTheTopicOfAnotherSystemsMessage(t *testing.T) {
	fetches := 0
	root := workspace(t, true)
	if _, err := add(t, root, "io.example.orders.created", fakeRegistry(t, &fetches)); err != nil {
		t.Fatal(err)
	}
	o, _, err := resolveIn(t, root, "io.example.orders.created", template.MessageDirectionSubscribe)
	if err != nil {
		t.Fatal(err)
	}
	if err := o.requireChannel(map[string]any{}); err == nil || !strings.Contains(err.Error(), "--set channel=<topic>") {
		t.Errorf("err = %v, want the topic asked for", err)
	}
	if err := o.requireChannel(map[string]any{"channel": "order-events"}); err != nil {
		t.Errorf("named topic: %v", err)
	}

	// A workspace publisher knows the topic; a publication names its own.
	withPublisher := workspace(t, true, "io.example.orders.created")
	if _, err := add(t, withPublisher, "io.example.orders.created", fakeRegistry(t, &fetches)); err != nil {
		t.Fatal(err)
	}
	sibling, _, _ := resolveIn(t, withPublisher, "io.example.orders.created", template.MessageDirectionSubscribe)
	if sibling.pinned == nil {
		t.Fatal("want the pinned origin")
	}
	if err := sibling.requireChannel(map[string]any{}); err != nil {
		t.Errorf("workspace publisher: %v", err)
	}
	pub, _, _ := resolveIn(t, root, "io.example.orders.created", template.MessageDirectionPublish)
	if err := pub.requireChannel(map[string]any{}); err != nil {
		t.Errorf("publication: %v", err)
	}
}

func TestIntCreateFallsBackToTheWorkspace(t *testing.T) {
	o, _, err := resolveIn(t, workspace(t, true, "orders"), "orders", template.MessageDirectionSubscribe)
	if err != nil || o.pinned != nil || o.renderValues() != nil {
		t.Fatalf("origin=%+v err=%v, want an internal subscription", o, err)
	}
}

func TestIntCreateDeclaresANewInternalPublication(t *testing.T) {
	o, _, err := resolveIn(t, workspace(t, true), "invoices", template.MessageDirectionPublish)
	if err != nil || o.pinned != nil {
		t.Fatalf("origin=%+v err=%v", o, err)
	}
}

func TestIntCreateFailsForASubscriptionFoundNowhere(t *testing.T) {
	for name, withContracts := range map[string]bool{"with a contracts project": true, "without one": false} {
		_, _, err := resolveIn(t, workspace(t, withContracts), "io.example.orders.created", template.MessageDirectionSubscribe)
		if err == nil {
			t.Fatalf("%s: want an error", name)
		}
		var usage *usageError
		if !errors.As(err, &usage) {
			t.Errorf("%s: err %T, want a usage error", name, err)
		}
		for _, want := range []string{"message io.example.orders.created not found", "no component publishes it", "use 'intropy message add io.example.orders.created'"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%s: error %q lacks %q", name, err, want)
			}
		}
	}
}

func TestMessageAddRefusesAFolderThatIsNotASystem(t *testing.T) {
	system := workspace(t, true, "io.example.orders.created")
	if err := checkSystemFolder(system); err != nil {
		t.Errorf("system folder: %v", err)
	}
	if err := checkSystemFolder(t.TempDir()); err != nil {
		t.Errorf("empty folder, a new system: %v", err)
	}
	if err := checkSystemFolder(filepath.Join(system, "extractora")); err == nil || !strings.Contains(err.Error(), "is a scaffolded project") {
		t.Errorf("component folder: err = %v", err)
	}
	inside := filepath.Join(system, "extractora", "src")
	if err := os.MkdirAll(inside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := checkSystemFolder(inside); err == nil || !strings.Contains(err.Error(), "inside the scaffolded project") {
		t.Errorf("component folder: err = %v", err)
	}
	if err := checkSystemFolder(filepath.Dir(system)); err == nil || !strings.Contains(err.Error(), "not one of its direct children") {
		t.Errorf("folder above the system: err = %v", err)
	}
}
