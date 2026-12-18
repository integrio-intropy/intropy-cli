package topology

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

const validRecord = `{
  "apiVersion": "topology.intropy.io/v1",
  "kind": "SystemTopology",
  "system": "distribution",
  "components": [
    {
      "name": "extractor",
      "kind": "extractor",
      "subscribes": [],
      "publishes": [
        {"pubsub": "price-pubsub", "topic": "price-b2c"},
        {"pubsub": "price-pubsub", "topic": "price-b2b"}
      ],
      "ports": [{"port": "price-master", "direction": "in"}]
    },
    {
      "name": "erp-loader",
      "kind": "loader",
      "subscribes": [{"pubsub": "price-pubsub", "topic": "price-b2b"}],
      "ports": [{"port": "erp", "direction": "out"}]
    }
  ],
  "topics": [
    {"pubsub": "price-pubsub", "topic": "price-b2b", "contract": "Price.Contracts.B2BPrice",
     "publishers": ["extractor"], "subscribers": ["erp-loader"]},
    {"pubsub": "price-pubsub", "topic": "price-b2c", "contract": "Price.Contracts.B2CPrice",
     "publishers": ["extractor"], "subscribers": ["wms-loader"]}
  ],
  "ports": [
    {"name": "erp", "externalSystem": "erp",
     "directions": ["out"], "usedBy": ["erp-loader"]},
    {"name": "price-master", "externalSystem": "price-master",
     "directions": ["in"], "usedBy": ["extractor"]}
  ],
  "contracts": [
    {"name": "Price.Contracts.B2BPrice", "kind": "event", "shortName": "B2BPrice",
     "mediaType": "application/json", "fingerprint": "sha256:9f2a41c803de11ab",
     "schema": {"type": "object",
                "properties": {"sku": {"type": "string"}},
                "required": ["sku"]}}
  ]
}`

func TestDecodeValid(t *testing.T) {
	got, err := Decode(strings.NewReader(validRecord))
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if got.System != "distribution" {
		t.Errorf("system = %q, want %q", got.System, "distribution")
	}
	if got.Kind != Kind {
		t.Errorf("kind = %q, want %q", got.Kind, Kind)
	}
	if len(got.Components) != 2 || len(got.Topics) != 2 || len(got.Ports) != 2 {
		t.Fatalf("entity counts = %d/%d/%d, want 2/2/2",
			len(got.Components), len(got.Topics), len(got.Ports))
	}
	if c := got.Components[0]; c.Kind != "extractor" || len(c.Publishes) != 2 {
		t.Fatalf("extractor = %+v", c)
	}
	if p := got.Components[0].Publishes[0]; p.PubSub != "price-pubsub" || p.Topic != "price-b2c" {
		t.Errorf("publish = %+v", p)
	}
	if u := got.Components[0].Ports[0]; u.Port != "price-master" || u.Direction != "in" {
		t.Errorf("port use = %+v", u)
	}
	if s := got.Components[1].Subscribes[0]; s.PubSub != "price-pubsub" || s.Topic != "price-b2b" {
		t.Errorf("subscribe = %+v", s)
	}
	if tp := got.Topics[0]; tp.Topic != "price-b2b" || tp.Contract != "Price.Contracts.B2BPrice" {
		t.Errorf("topic = %+v", tp)
	}
	if cn := got.Ports[1]; cn.Name != "price-master" || cn.ExternalSystem != "price-master" {
		t.Errorf("port = %+v", cn)
	}
	if len(got.Contracts) != 1 {
		t.Fatalf("contracts = %d, want 1", len(got.Contracts))
	}
	if c := got.Contracts[0]; c.Name != "Price.Contracts.B2BPrice" || c.Kind != "event" ||
		c.ShortName != "B2BPrice" || c.Fingerprint != "sha256:9f2a41c803de11ab" {
		t.Errorf("contract = %+v", c)
	}
	// The schema is passed through verbatim, not interpreted.
	if s := string(got.Contracts[0].Schema); !strings.Contains(s, `"required"`) {
		t.Errorf("schema not preserved: %s", s)
	}
}

// A record carrying a development section (graph --development) decodes its
// file resolutions; one without it leaves Development nil. The compatibility
// direction is one-way: an old host emitting no section decodes exactly as
// before, and the new field is absent, not defaulted.
func TestDecodeDevelopment(t *testing.T) {
	withDev := strings.Replace(validRecord, `
}`, `,
  "development": {
    "files": [
      {"port": "price-master", "rootPath": "./test/price-master"}
    ]
  }
}`, 1)
	got, err := Decode(strings.NewReader(withDev))
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if got.Development == nil || len(got.Development.Files) != 1 {
		t.Fatalf("development = %+v, want one file resolution", got.Development)
	}
	if f := got.Development.Files[0]; f.Port != "price-master" || f.RootPath != "./test/price-master" {
		t.Errorf("file resolution = %+v", f)
	}

	without, err := Decode(strings.NewReader(validRecord))
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if without.Development != nil {
		t.Errorf("development = %+v, want nil", without.Development)
	}
}

// A record without contracts[] still decodes; the section is
// simply absent.
func TestDecodeWithoutContracts(t *testing.T) {
	got, err := Decode(strings.NewReader(`{"apiVersion": "topology.intropy.io/v1", "system": "x"}`))
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if got.Contracts != nil {
		t.Errorf("contracts = %+v, want nil", got.Contracts)
	}
}

func TestDecodeMalformed(t *testing.T) {
	if _, err := Decode(strings.NewReader("{not json")); err == nil ||
		!strings.Contains(err.Error(), "parse topology record") {
		t.Fatalf("err = %v, want parse error", err)
	}
}

// A host that prints build noise before the JSON violates the stdout contract
// and must be rejected, not guessed at.
func TestDecodeLeadingNoiseIsRejected(t *testing.T) {
	if _, err := Decode(strings.NewReader("Restoring packages...\n" + validRecord)); err == nil {
		t.Fatal("expected error for non-JSON prefix, got nil")
	}
}

// An unknown apiVersion is surfaced as an error, not guessed at.
func TestDecodeUnsupportedAPIVersion(t *testing.T) {
	if _, err := Decode(strings.NewReader(`{"apiVersion": "topology.intropy.io/v99", "system": "x"}`)); err == nil ||
		!strings.Contains(err.Error(), "unsupported topology apiVersion") {
		t.Fatalf("err = %v, want unsupported apiVersion error", err)
	}
}

// An old-schema record (integer schemaVersion, system as an object) is
// rejected rather than mis-parsed. It fails at unmarshal (system is not a
// string) before the apiVersion check, which is still a rejection — the
// guarantee is that Decode never silently accepts it.
func TestDecodeOldSchemaIsRejected(t *testing.T) {
	if _, err := Decode(strings.NewReader(`{"schemaVersion": 1, "system": {"name": "x"}}`)); err == nil {
		t.Fatal("expected error for old-schema record, got nil")
	}
}

// The messagegroup section is preserved opaquely: decode and re-encode
// must be lossless so the record reaches the frontend exactly as the host
// emitted it.
func TestDecodeMessagegroupsRoundTrip(t *testing.T) {
	raw := `{
  "apiVersion": "topology.intropy.io/v1",
  "system": "order-flow",
  "messagegroups": [
    {"name": "product-exported", "type": "product-exported", "contract": "ProductExported"},
    {"name": "external-event", "type": "io.registry/export", "dataschema": "/schemagroups/g/schemas/s"}
  ],
  "components": [{"name": "loader", "kind": "loader"}]
}`
	tt, err := Decode(strings.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	if len(tt.MessageGroups) != 2 {
		t.Fatalf("messagegroups = %s", tt.MessageGroups)
	}
	var got []map[string]any
	if err := json.Unmarshal([]byte("["+strings.Join(rawJSON(tt.MessageGroups), ",")+"]"), &got); err != nil {
		t.Fatal(err)
	}
	if got[0]["contract"] != "ProductExported" || got[1]["dataschema"] != "/schemagroups/g/schemas/s" {
		t.Errorf("messagegroups decoded = %#v", got)
	}

	out, err := json.Marshal(tt)
	if err != nil {
		t.Fatal(err)
	}
	var again Topology
	if err := json.Unmarshal(out, &again); err != nil {
		t.Fatal(err)
	}
	var orig, rt []map[string]any
	if err := json.Unmarshal([]byte("["+strings.Join(rawJSON(tt.MessageGroups), ",")+"]"), &orig); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte("["+strings.Join(rawJSON(again.MessageGroups), ",")+"]"), &rt); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(orig, rt) {
		t.Errorf("round-trip changed the section: %#v vs %#v", orig, rt)
	}
}

// A record without the section — every host older than message wiring —
// decodes identically to before the field existed.
func TestDecodeWithoutMessagegroups(t *testing.T) {
	raw := `{"apiVersion": "topology.intropy.io/v1", "system": "s", "components": []}`
	tt, err := Decode(strings.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	if tt.MessageGroups != nil {
		t.Errorf("messagegroups = %s, want nil", tt.MessageGroups)
	}
	if len(tt.Components) != 0 {
		t.Errorf("components = %+v", tt.Components)
	}
}

func rawJSON(rs []json.RawMessage) []string {
	out := make([]string, len(rs))
	for i, r := range rs {
		out[i] = string(r)
	}
	return out
}

func TestDecodeSubscriptionRoutes(t *testing.T) {
	got, err := Decode(strings.NewReader(routedRecord))
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	want := TopicRef{
		PubSub: "pubsub",
		Topic:  "orders",
		Routes: []Route{
			{Message: "fluxia.orders.order-placed",
				Match: "event.type == 'fluxia.orders.order-placed'", Path: "/fluxia.orders.order-placed"},
			{Message: "fluxia.orders.order-cancelled", When: "event.data.reason != 'fraud-review'",
				Match: "event.type == 'fluxia.orders.order-cancelled' && (event.data.reason != 'fraud-review')",
				Path:  "/fluxia.orders.order-cancelled"},
		},
		Default:     DefaultIgnore,
		Resource:    "order-loader-subscription",
		DefaultPath: "/unhandled",
		Bulk:        &Bulk{MaxMessagesCount: 100, MaxAwaitDurationMs: 2000},
	}
	if s := got.Components[1].Subscribes[0]; !reflect.DeepEqual(s, want) {
		t.Errorf("subscribe = %+v, want %+v", s, want)
	}
	if p := got.Components[0].Publishes[0]; p.Message != "fluxia.orders.order-placed" {
		t.Errorf("publish message = %q", p.Message)
	}
	if tp := got.Topics[0]; !reflect.DeepEqual(tp.Messages,
		[]string{"fluxia.orders.order-cancelled", "fluxia.orders.order-placed"}) || tp.Contract != "" {
		t.Errorf("topic = %+v", tp)
	}
}

func TestMessagesReadsEveryGroup(t *testing.T) {
	got, err := Decode(strings.NewReader(routedRecord))
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	msgs := got.Messages()
	if len(msgs) != 2 {
		t.Fatalf("messages = %+v", msgs)
	}
	m, ok := got.Message("fluxia.orders.order-cancelled")
	if !ok || m.Contract != "Contracts.OrderCancellation" ||
		m.Channel != (Channel{PubSub: "pubsub", Topic: "orders"}) ||
		!reflect.DeepEqual(m.Subscribers, []string{"cancellation-loader", "order-loader"}) {
		t.Errorf("message = %+v, %v", m, ok)
	}
	if _, ok := got.Message("fluxia.orders.order-shipped"); ok {
		t.Error("found an undeclared message")
	}
}

func TestTopicContracts(t *testing.T) {
	routed, err := Decode(strings.NewReader(routedRecord))
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if got := routed.TopicContracts("pubsub", "orders"); !reflect.DeepEqual(got,
		[]string{"Contracts.Order", "Contracts.OrderCancellation"}) {
		t.Errorf("routed contracts = %v", got)
	}
	if got := routed.TopicContracts("pubsub", "other"); got != nil {
		t.Errorf("unknown topic contracts = %v", got)
	}

	// A record older than message wiring gives the topic its one contract.
	older, err := Decode(strings.NewReader(validRecord))
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if got := older.TopicContracts("price-pubsub", "price-b2b"); !reflect.DeepEqual(got,
		[]string{"Price.Contracts.B2BPrice"}) {
		t.Errorf("older contracts = %v", got)
	}
}

// routedRecord is a host's record with message wiring: publications name their
// message, subscriptions route by message, topics list their messages, and
// each message's contract is in messagegroups.
const routedRecord = `{
  "apiVersion": "topology.intropy.io/v1",
  "kind": "SystemTopology",
  "system": "order-flow",
  "components": [
    {
      "name": "order-extractor",
      "kind": "extractor",
      "publishes": [{"pubsub": "pubsub", "topic": "orders", "message": "fluxia.orders.order-placed"}]
    },
    {
      "name": "order-loader",
      "kind": "loader",
      "subscribes": [{
        "pubsub": "pubsub", "topic": "orders",
        "routes": [
          {"message": "fluxia.orders.order-placed",
           "match": "event.type == 'fluxia.orders.order-placed'", "path": "/fluxia.orders.order-placed"},
          {"message": "fluxia.orders.order-cancelled", "when": "event.data.reason != 'fraud-review'",
           "match": "event.type == 'fluxia.orders.order-cancelled' && (event.data.reason != 'fraud-review')",
           "path": "/fluxia.orders.order-cancelled"}
        ],
        "default": "ignore",
        "resource": "order-loader-subscription",
        "defaultPath": "/unhandled",
        "bulk": {"maxMessagesCount": 100, "maxAwaitDurationMs": 2000}
      }]
    }
  ],
  "topics": [
    {"pubsub": "pubsub", "topic": "orders",
     "messages": ["fluxia.orders.order-cancelled", "fluxia.orders.order-placed"],
     "publishers": ["cancellation-extractor", "order-extractor"],
     "subscribers": ["cancellation-loader", "order-loader"]}
  ],
  "messagegroups": [
    {"name": "order-flow", "messages": [
      {"name": "fluxia.orders.order-cancelled", "contract": "Contracts.OrderCancellation",
       "channel": {"pubsub": "pubsub", "topic": "orders"},
       "publishers": ["cancellation-extractor"], "subscribers": ["cancellation-loader", "order-loader"]},
      {"name": "fluxia.orders.order-placed", "contract": "Contracts.Order",
       "channel": {"pubsub": "pubsub", "topic": "orders"},
       "publishers": ["order-extractor"], "subscribers": ["order-loader"]}
    ]}
  ]
}`

func TestDecodeReadsAMessagesSchemaPin(t *testing.T) {
	record := `{"apiVersion":"` + APIVersion + `","messagegroups":[{"messages":[` +
		`{"name":"io.example.orders.created","contract":"Contracts.OrderCreated","schema":"/schemagroups/g/schemas/s/versions/1","channel":{"pubsub":"p","topic":"t"}},` +
		`{"name":"internal","contract":"Contracts.Internal","channel":{"pubsub":"p","topic":"t"}}]}]}`
	topo, err := Decode(strings.NewReader(record))
	if err != nil {
		t.Fatal(err)
	}
	if m, _ := topo.Message("io.example.orders.created"); m.Schema != "/schemagroups/g/schemas/s/versions/1" {
		t.Errorf("schema = %q", m.Schema)
	}
	if m, _ := topo.Message("internal"); m.Schema != "" {
		t.Errorf("an unpinned message's schema = %q", m.Schema)
	}
}
