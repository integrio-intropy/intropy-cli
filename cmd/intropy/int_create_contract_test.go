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

// sourceOf is a pin source over reader.
func sourceOf(reader xregistry.Reader) *pinSource {
	return &pinSource{open: func() (xregistry.Reader, error) { return reader, nil }}
}

const orders = "io.example.orders.created"

// resolverFor resolves messages in the system at root against reader.
func resolverFor(root string, reader xregistry.Reader) (*messageResolver, *bytes.Buffer) {
	facts, _ := system.LoadWorkspaceFacts(root)
	var stderr bytes.Buffer
	return &messageResolver{stderr: &stderr, systemDir: root, facts: facts, source: sourceOf(reader), now: time.Now()}, &stderr
}

// pinIn pins the orders message in the system at root.
func pinIn(t *testing.T, root string) {
	t.Helper()
	pin, err := sourceOf(fakeReader{doc: ordersExport}).resolve(context.Background(), &bytes.Buffer{}, messageRef{name: orders}, "IoExampleOrdersCreated", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := contracts.Vendor(filepath.Join(root, "Contracts"), pin); err != nil {
		t.Fatal(err)
	}
}

func pinnedVersion(t *testing.T, root string) string {
	t.Helper()
	lock, err := contracts.Load(filepath.Join(root, "Contracts"))
	if err != nil {
		t.Fatal(err)
	}
	e, _ := lock.Entry(orders)
	return e.SchemaVersion
}

func resolveIn(t *testing.T, root, message, direction string) (*messageOrigin, string, error) {
	t.Helper()
	r, stderr := resolverFor(root, fakeReader{err: errors.New("the registry was read")})
	o, err := r.resolve(context.Background(), messageRef{name: message}, direction, "")
	return o, stderr.String(), err
}

func TestIntCreatePinsAMessageTheSystemDoesNotUseYet(t *testing.T) {
	for name, withContracts := range map[string]bool{"with a contracts project": true, "without one": false} {
		fetches := 0
		root := workspace(t, withContracts)
		r, stderr := resolverFor(root, fakeRegistry(t, &fetches))
		var origins []*messageOrigin
		for _, direction := range []string{template.MessageDirectionPublish, template.MessageDirectionSubscribe} {
			o, err := r.resolve(context.Background(), messageRef{name: orders}, direction, "OrderCreated")
			if err != nil || o.pin == nil {
				t.Fatalf("%s: origin=%+v err=%v", name, o, err)
			}
			origins = append(origins, o)
		}
		if fetches != 1 {
			t.Errorf("%s: the registry was read %d times, want once", name, fetches)
		}
		if pinnedVersion(t, root) != "" {
			t.Errorf("%s: resolving wrote the pin before the component exists", name)
		}
		rv := origins[0].renderValues()[template.ReservedRegistryMessageKey].(map[string]any)
		if rv["schemaVersion"] != pinV2 || rv["contract"] != "OrderCreated" {
			t.Errorf("%s: render values = %v", name, rv)
		}
		if err := r.writePins(origins[:1]); err != nil {
			t.Fatal(err)
		}
		lock, _ := contracts.Load(filepath.Join(root, "Contracts"))
		e, _ := lock.Entry(orders)
		if e.SchemaVersion != pinV2 || e.Contract != "OrderCreated" || e.Group != "io.example.orders" {
			t.Errorf("%s: entry = %+v", name, e)
		}
		if doc, _ := os.ReadFile(filepath.Join(root, "Contracts", filepath.FromSlash(e.File))); !strings.Contains(string(doc), `"required"`) {
			t.Errorf("%s: stored %q, want version 2", name, doc)
		}
		wantAll(t, name, stderr.String(), "pinned "+orders+" @ "+pinV2, "stored ", "order-created.v1.schema.json")
	}
}

func TestIntCreatePinsANamedVersion(t *testing.T) {
	root := workspace(t, true)
	r, _ := resolverFor(root, fakeRegistry(t, nil))
	o, err := r.resolve(context.Background(), messageRef{orders, "1"}, template.MessageDirectionPublish, "")
	if err != nil || !strings.HasSuffix(o.pinned.SchemaVersion, "/versions/1") {
		t.Fatalf("origin=%+v err=%v", o, err)
	}
	if _, err := r.resolve(context.Background(), messageRef{orders, "9"}, template.MessageDirectionPublish, ""); err == nil || !strings.Contains(err.Error(), "versions: 1, 2") {
		t.Errorf("err = %v, want the versions there are", err)
	}
	pinIn(t, root)
	if _, err := r.resolve(context.Background(), messageRef{orders, "2"}, template.MessageDirectionPublish, ""); err != nil {
		t.Errorf("the pinned version named: %v", err)
	}
	if _, err := r.resolve(context.Background(), messageRef{orders, "1"}, template.MessageDirectionPublish, ""); exitCode(err) != 2 || !strings.Contains(err.Error(), "sys update --message "+orders+"@1") {
		t.Errorf("err = %v, want the command that moves the pin", err)
	}
}

func TestIntCreateFailsForAMessageFoundNowhere(t *testing.T) {
	r, _ := resolverFor(workspace(t, true), fakeRegistry(t, nil))
	for _, direction := range []string{template.MessageDirectionPublish, template.MessageDirectionSubscribe} {
		_, err := r.resolve(context.Background(), messageRef{name: "io.example.orders.creatd"}, direction, "")
		if exitCode(err) != 2 {
			t.Fatalf("err = %v, want a usage error", err)
		}
		wantAll(t, "error", err.Error(), "not found in https://registry.example", "closest: "+orders, "intropy message create", "--local")
	}
	r, _ = resolverFor(workspace(t, true), fakeReader{err: errors.New("connection refused")})
	if _, err := r.resolve(context.Background(), messageRef{name: orders}, template.MessageDirectionPublish, ""); exitCode(err) != 1 || !strings.Contains(err.Error(), "connection refused") {
		t.Errorf("err = %v", err)
	}
}

func TestIntCreateWithoutARegistryOffersLocal(t *testing.T) {
	r, _ := resolverFor(workspace(t, true), nil)
	r.source.open = func() (xregistry.Reader, error) { return nil, newUsageErrorf("no registry configured") }
	_, err := r.resolve(context.Background(), messageRef{name: orders}, template.MessageDirectionPublish, "")
	if exitCode(err) != 2 {
		t.Fatalf("err = %v, want a usage error", err)
	}
	wantAll(t, "error", err.Error(), "no registry configured", "--local")
}

func TestIntCreateLocal(t *testing.T) {
	ctx, publish := context.Background(), template.MessageDirectionPublish
	local := func(root string, reader xregistry.Reader) (*messageResolver, *bytes.Buffer) {
		r, stderr := resolverFor(root, reader)
		r.local = true
		return r, stderr
	}
	r, _ := local(workspace(t, true), fakeRegistry(t, nil))
	if o, err := r.resolve(ctx, messageRef{name: "order-validated"}, publish, ""); err != nil || o.pinned != nil || o.renderValues() != nil {
		t.Errorf("origin=%+v err=%v, want a private message", o, err)
	}
	if _, err := r.resolve(ctx, messageRef{name: orders}, publish, ""); exitCode(err) != 2 || !strings.Contains(err.Error(), "cannot be private") {
		t.Errorf("err = %v, want a shared message's name refused", err)
	}
	if _, err := r.resolve(ctx, messageRef{"order-validated", "1"}, publish, ""); exitCode(err) != 2 {
		t.Errorf("err = %v, want a version refused", err)
	}

	pinned := workspace(t, true)
	pinIn(t, pinned)
	r, _ = local(pinned, fakeReader{err: errors.New("read")})
	if _, err := r.resolve(ctx, messageRef{name: orders}, publish, ""); exitCode(err) != 2 || !strings.Contains(err.Error(), "this system pins") {
		t.Errorf("err = %v, want a pinned name refused", err)
	}

	// Private messages must work without a registry.
	r, stderr := local(workspace(t, true), fakeReader{err: errors.New("connection refused")})
	if _, err := r.resolve(ctx, messageRef{name: "order-validated"}, publish, ""); err != nil || !strings.Contains(stderr.String(), "not checked whether") {
		t.Errorf("unreachable: err=%v stderr=%q", err, stderr)
	}
	r, stderr = local(workspace(t, true), nil)
	r.source.open = func() (xregistry.Reader, error) { return nil, newUsageErrorf("no registry configured") }
	if _, err := r.resolve(ctx, messageRef{name: "order-validated"}, publish, ""); err != nil || stderr.Len() != 0 {
		t.Errorf("unconfigured: err=%v stderr=%q", err, stderr)
	}
}

func TestIntCreateUsesAPrivateMessageASubscriberDeclares(t *testing.T) {
	root := workspace(t, true)
	if err := template.WriteScaffold(filepath.Join(root, "loader"), template.Scaffold{
		SchemaVersion: template.ScaffoldSchemaVersion, Template: "loader", BlockKind: template.BlockKindLoader,
		Values: map[string]any{"appId": "l", "subscribes": "order-validated", "payloadType": "Validated"},
	}); err != nil {
		t.Fatal(err)
	}
	if o, _, err := resolveIn(t, root, "order-validated", template.MessageDirectionPublish); err != nil || o.pinned != nil {
		t.Errorf("origin=%+v err=%v, want the private message", o, err)
	}
	if c, ok := declaredMessage(root, "order-validated"); !ok || c != "Validated" {
		t.Errorf("declared = %q %v", c, ok)
	}
}

func TestIntCreateMessageFlags(t *testing.T) {
	for name, f := range map[string]createFlags{
		"both directions":      {subscribe: "a", publishes: []string{"b"}},
		"local alone":          {local: true},
		"no version after @":   {subscribe: "a@"},
		"no message before @":  {publishes: []string{"@1"}},
		"a path for a message": {subscribe: "/messagegroups/g/messages/m"},
	} {
		if _, _, err := f.messageRefs(); exitCode(err) != 2 {
			t.Errorf("%s: err = %v, want a usage error", name, err)
		}
	}
	refs, direction, err := createFlags{publishes: []string{"a@2", "b"}}.messageRefs()
	subscribe, publish, also := messageOptions(refs, direction)
	if err != nil || refs[0].version != "2" || subscribe != "" || publish != "a" || len(also) != 1 || also[0] != "b" {
		t.Errorf("refs=%v %q %q %v err=%v", refs, subscribe, publish, also, err)
	}
}

func TestMessageAddNamesItsReplacement(t *testing.T) {
	_, _, err := tryMessage(t, "add", orders, "--contract", "OrderCreated")
	if exitCode(err) != 2 {
		t.Fatalf("err = %v, want a usage error", err)
	}
	wantAll(t, "error", err.Error(), "int create", "sys update --message")
}

// ordersExportV3 is ordersExport after the registry released version 3 of
// the schema and made it the default.
var ordersExportV3 = strings.NewReplacer(
	`"2": {"versionid": "2", "isdefault": true`, `"2": {"versionid": "2", "isdefault": false`,
	`"required": ["id"]}}}}}}}`, `"required": ["id"]}},
      "3": {"versionid": "3", "isdefault": true, "xid": "/schemagroups/io.example.orders/schemas/order-created.v1/versions/3", "format": "JsonSchema/draft/2020-12", "schema": {"type": "object", "required": ["id", "total"]}}}}}}}`,
).Replace(ordersExport)

const pinV3 = "/schemagroups/io.example.orders/schemas/order-created.v1/versions/3"

func TestIntCreateResolvesAPinnedMessageLocally(t *testing.T) {
	root := workspace(t, true)
	pinIn(t, root)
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

func TestDefaultTopicOfARegistryMessageIsItsGroup(t *testing.T) {
	topicIn := func(root, direction string) string {
		t.Helper()
		r, _ := resolverFor(root, fakeReader{doc: ordersExport})
		o, err := r.resolve(context.Background(), messageRef{name: orders}, direction, "")
		if err != nil {
			t.Fatal(err)
		}
		return r.defaultTopic(o)
	}
	pinned := workspace(t, true)
	pinIn(t, pinned)
	for _, direction := range []string{template.MessageDirectionPublish, template.MessageDirectionSubscribe} {
		if got := topicIn(workspace(t, true), direction); got != "io.example.orders" {
			t.Errorf("%s, new pin: topic = %q, want the message group", direction, got)
		}
		if got := topicIn(pinned, direction); got != "io.example.orders" {
			t.Errorf("%s, held pin: topic = %q, want the message group", direction, got)
		}
	}

	// A publisher in the system settles the topic, whatever the group is.
	for channel, want := range map[string]string{"orders": "orders", "": orders} {
		root := workspace(t, true)
		pinIn(t, root)
		values := map[string]any{"appId": "x", "publishes": "io.example.orders.first", "alsoPublishes": []any{orders}}
		if channel == "" {
			values = map[string]any{"appId": "x", "publishes": orders}
		} else {
			values["channel"] = channel
		}
		if err := template.WriteScaffold(filepath.Join(root, "intake"), template.Scaffold{
			SchemaVersion: template.ScaffoldSchemaVersion, Template: "extractor", BlockKind: template.BlockKindExtractor, Values: values,
		}); err != nil {
			t.Fatal(err)
		}
		if got := topicIn(root, template.MessageDirectionSubscribe); got != want {
			t.Errorf("publisher on channel %q: topic = %q, want %q", channel, got, want)
		}
	}
}

func TestPrivateMessagesKeepTheTemplatesTopic(t *testing.T) {
	root := workspace(t, true, "orders")
	r, _ := resolverFor(root, fakeReader{err: errors.New("the registry was read")})
	o, err := r.resolve(context.Background(), messageRef{name: "orders"}, template.MessageDirectionSubscribe, "")
	if err != nil {
		t.Fatal(err)
	}
	if got := r.defaultTopic(o); got != "" {
		t.Errorf("topic = %q, want none", got)
	}
}

func TestReportTopic(t *testing.T) {
	pin := &contracts.Entry{Group: "io.example.orders"}
	for name, tc := range map[string]struct {
		origin messageOrigin
		topic  string
		want   string
	}{
		"subscriber of another system":    {messageOrigin{message: orders, direction: template.MessageDirectionSubscribe, pinned: pin}, "io.example.orders", "listening on topic io.example.orders"},
		"subscriber beside its publisher": {messageOrigin{message: orders, direction: template.MessageDirectionSubscribe, pinned: pin, published: true}, "orders", ""},
		"publisher on the default":        {messageOrigin{message: orders, direction: template.MessageDirectionPublish, pinned: pin}, "io.example.orders", ""},
		"publisher on another topic":      {messageOrigin{message: orders, direction: template.MessageDirectionPublish, pinned: pin}, "orders", "--set topic=orders"},
		"private message":                 {messageOrigin{message: "orders", direction: template.MessageDirectionPublish}, "other", ""},
		"template without a channel":      {messageOrigin{message: orders, direction: template.MessageDirectionSubscribe, pinned: pin}, "", ""},
	} {
		var stderr bytes.Buffer
		reportTopic(&stderr, []*messageOrigin{&tc.origin}, tc.topic)
		if got := stderr.String(); (tc.want == "") != (got == "") || !strings.Contains(got, tc.want) {
			t.Errorf("%s: stderr = %q, want %q", name, got, tc.want)
		}
	}
}

func TestIntCreateRefusesTheDerivedChannel(t *testing.T) {
	derives := &template.Template{}
	derives.Spec.Values = map[string]string{"channel": "{{ .topic }}"}
	set := map[string]any{"channel": "orders"}
	if err := refuseChannel(set)(derives); !isUsageError(err) || !strings.Contains(err.Error(), "--set topic=<topic>") {
		t.Errorf("err = %v, want a usage error naming topic", err)
	}
	if err := refuseChannel(map[string]any{"topic": "orders"})(derives); err != nil {
		t.Errorf("topic: %v", err)
	}
	if err := refuseChannel(set)(&template.Template{}); err != nil {
		t.Errorf("a template that takes channel as a parameter: %v", err)
	}
}

func TestIntCreateFallsBackToTheWorkspace(t *testing.T) {
	o, _, err := resolveIn(t, workspace(t, true, "orders"), "orders", template.MessageDirectionSubscribe)
	if err != nil || o.pinned != nil || o.renderValues() != nil {
		t.Fatalf("origin=%+v err=%v, want an internal subscription", o, err)
	}
}

func TestCheckSystemFolder(t *testing.T) {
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
