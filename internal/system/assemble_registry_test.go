package system

import (
	"strings"
	"testing"

	"github.com/integrio-intropy/intropy-cli/internal/contracts"
	"github.com/integrio-intropy/intropy-cli/internal/template"
)

// contractsProject is a shared-library record whose project pins messages.
func contractsProject(t *testing.T, messages ...string) template.ScaffoldEntry {
	t.Helper()
	dir := t.TempDir()
	for _, m := range messages {
		_, _, err := contracts.Vendor(dir, contracts.Pin{
			Message:       m,
			Group:         "io.example.orders",
			Schema:        "/schemagroups/io.example.orders/schemas/order.v1",
			SchemaID:      "order.v1",
			SchemaVersion: "/schemagroups/io.example.orders/schemas/order.v1/versions/1",
			Format:        "JsonSchema/draft/2020-12",
			Contract:      template.PascalCase(m) + "Pinned",
			Document:      []byte("{}"),
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return template.ScaffoldEntry{Path: dir, Scaffold: template.Scaffold{
		Role:   template.RoleSharedLibrary,
		Values: map[string]any{template.KeyName: "Contracts"},
	}}
}

// pinnedLoader subscribes to another system's message on the topic its
// publisher uses, named in the record as it must be.
func pinnedLoader(appID, message, topic string) template.ScaffoldEntry {
	l := loader(appID, appID, message)
	l.Values[template.KeyChannel] = topic
	return l
}

func TestAssembleSubscribesToAPinnedRegistryMessage(t *testing.T) {
	model, err := Assemble([]template.ScaffoldEntry{
		contractsProject(t, "io.example.orders.created"),
		pinnedLoader("order-loader", "io.example.orders.created", "order-events"),
	}, discardWarnf)
	if err != nil {
		t.Fatal(err)
	}
	c := model.Components[0]
	if c.Topic == nil || c.Topic.Name != "order-events" || c.Topic.Pubsub != "" {
		t.Errorf("topic = %+v, want the recorded topic on the system's own pubsub", c.Topic)
	}
	if len(model.Messages) != 1 {
		t.Fatalf("messages = %+v", model.Messages)
	}
	m := model.Messages[0]
	if m.Name != "io.example.orders.created" || m.Contract != "IoExampleOrdersCreatedPinned" || m.Publisher != "" || m.Topic != "order-events" {
		t.Errorf("message = %+v, want the pin's contract and no publisher in this system", m)
	}
	if len(model.Topics) != 1 || model.Topics[0].Contract != "IoExampleOrdersCreatedPinned" {
		t.Errorf("topics = %+v", model.Topics)
	}
}

func TestAssembleRoutesPinnedMessagesOnTheRecordedChannel(t *testing.T) {
	l := loader("order-loader", "order-loader", "io.example.orders.created")
	l.Values[template.KeyChannel] = "order-events"
	l.Values[template.KeyRoutes] = []any{
		map[string]any{template.KeyMessage: "io.example.orders.created"},
		map[string]any{template.KeyMessage: "io.example.orders.cancelled"},
	}
	model, err := Assemble([]template.ScaffoldEntry{
		contractsProject(t, "io.example.orders.created", "io.example.orders.cancelled"),
		l,
	}, discardWarnf)
	if err != nil {
		t.Fatal(err)
	}
	if got := model.Components[0].Topic.Name; got != "order-events" {
		t.Errorf("topic = %q, want the recorded channel", got)
	}
	if len(model.Messages) != 2 {
		t.Fatalf("messages = %+v, want both routed registry messages", model.Messages)
	}
	for _, m := range model.Messages {
		if m.Topic != "order-events" {
			t.Errorf("%s travels on %q", m.Name, m.Topic)
		}
	}
}

func TestAssembleRefusesAPinnedSubscriptionWithoutATopic(t *testing.T) {
	_, err := Assemble([]template.ScaffoldEntry{
		contractsProject(t, "io.example.orders.created"),
		loader("order-loader", "order-loader", "io.example.orders.created"),
	}, discardWarnf)
	if err == nil || !strings.Contains(err.Error(), "names no topic") {
		t.Fatalf("err = %v, want the topic asked for, not guessed", err)
	}
}

func TestAssembleRefusesAnUnpinnedMessageWithoutAPublisher(t *testing.T) {
	_, err := Assemble([]template.ScaffoldEntry{
		contractsProject(t, "io.example.orders.created"),
		loader("order-loader", "order-loader", "io.example.orders.shipped"),
	}, discardWarnf)
	if err == nil || !strings.Contains(err.Error(), "pins no registry message by that name") {
		t.Fatalf("err = %v", err)
	}
}

func TestAssembleKeepsAWorkspacePublisherOverAPin(t *testing.T) {
	model, err := Assemble([]template.ScaffoldEntry{
		contractsProject(t, "io.example.orders.created"),
		extractor("order-extractor", "order-extractor", "io.example.orders.created"),
		loader("order-loader", "order-loader", "io.example.orders.created"),
	}, discardWarnf)
	if err != nil {
		t.Fatal(err)
	}
	if len(model.Messages) != 1 || model.Messages[0].Publisher != "order-extractor" {
		t.Errorf("messages = %+v, want the workspace publisher's entry", model.Messages)
	}
}

const pinnedOrderSchema = "/schemagroups/io.example.orders/schemas/order.v1/versions/1"

func TestAssembleDeclaresThePinnedSchemaVersion(t *testing.T) {
	model, err := Assemble([]template.ScaffoldEntry{
		contractsProject(t, "io.example.orders.created", "io.example.orders.shipped"),
		extractor("order-extractor", "order-extractor", "io.example.orders.shipped"),
		pinnedLoader("order-loader", "io.example.orders.created", "order-events"),
	}, discardWarnf)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range model.Messages {
		if m.Schema != pinnedOrderSchema {
			t.Errorf("%s schema = %q, want the pin's version", m.Name, m.Schema)
		}
		if got := MessageEntry(m)[template.KeySchema]; got != pinnedOrderSchema {
			t.Errorf("%s record entry schema = %v", m.Name, got)
		}
	}
}

func TestAssembleLeavesAnUnpinnedMessageWithoutASchema(t *testing.T) {
	model, err := Assemble([]template.ScaffoldEntry{
		extractor("order-extractor", "order-extractor", "io.example.orders.created"),
	}, discardWarnf)
	if err != nil {
		t.Fatal(err)
	}
	if m := model.Messages[0]; m.Schema != "" {
		t.Errorf("schema = %q, want none", m.Schema)
	}
	if _, ok := MessageEntry(model.Messages[0])[template.KeySchema]; ok {
		t.Error("record entry has a schema key for an unpinned message")
	}
}

// An extractor that publishes several messages declares them all on its one
// topic, each typed by its pin when the system pins it, and a loader may
// subscribe to any of them.
func TestAssembleAnExtractorPublishingSeveralMessages(t *testing.T) {
	e := extractor("edi-extractor", "edi-extractor", "io.example.orders.received")
	e.Values[template.KeyChannel] = "edi-events"
	e.Values[template.KeyAlsoPublishes] = []any{"io.example.orders.confirmed", "io.example.invoices.sent"}
	model, err := Assemble([]template.ScaffoldEntry{
		contractsProject(t, "io.example.orders.received", "io.example.orders.confirmed"),
		e,
		loader("confirm-loader", "confirm-loader", "io.example.orders.confirmed"),
	}, discardWarnf)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"io.example.orders.received":  "IoExampleOrdersReceivedPinned",
		"io.example.orders.confirmed": "IoExampleOrdersConfirmedPinned",
		"io.example.invoices.sent":    "IoExampleInvoicesSent",
	}
	if len(model.Messages) != len(want) {
		t.Fatalf("messages = %+v", model.Messages)
	}
	for _, m := range model.Messages {
		if want[m.Name] != m.Contract || m.Publisher != "edi-extractor" || m.Topic != "edi-events" {
			t.Errorf("message = %+v, want contract %q published by edi-extractor on edi-events", m, want[m.Name])
		}
		pinned := m.Name != "io.example.invoices.sent"
		if (m.Schema != "") != pinned {
			t.Errorf("%s schema = %q, pinned %v", m.Name, m.Schema, pinned)
		}
	}
	for _, c := range model.Components {
		if c.AppID == "confirm-loader" && (c.Topic == nil || c.Topic.Name != "edi-events") {
			t.Errorf("loader topic = %+v, want the extractor's", c.Topic)
		}
		if c.AppID == "edi-extractor" {
			entry := ComponentEntry(c)
			also, _ := entry[template.KeyAlsoPublishes].([]any)
			if entry[template.KeyPublishes] != "io.example.orders.received" || len(also) != 2 {
				t.Errorf("host entry = %+v", entry)
			}
		}
	}
}

func TestAssembleRefusesAMalformedAlsoPublishes(t *testing.T) {
	for name, value := range map[string]any{
		"not a list":           "io.example.orders.confirmed",
		"the publishes again":  []any{"io.example.orders.received"},
		"a message twice":      []any{"io.example.a", "io.example.a"},
		"an element not named": []any{""},
	} {
		t.Run(name, func(t *testing.T) {
			e := extractor("edi-extractor", "edi-extractor", "io.example.orders.received")
			e.Values[template.KeyAlsoPublishes] = value
			if _, err := Assemble([]template.ScaffoldEntry{e}, discardWarnf); err == nil || !strings.Contains(err.Error(), template.KeyAlsoPublishes) {
				t.Errorf("err = %v, want one naming %s", err, template.KeyAlsoPublishes)
			}
		})
	}
}
