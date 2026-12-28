package system

import (
	"github.com/integrio-intropy/intropy-cli/internal/contracts"
	"github.com/integrio-intropy/intropy-cli/internal/template"
)

// TopicKey identifies a topic within the system: the pub/sub component it
// lives on plus the topic name. Two scaffolds naming the same key declare
// the two halves of one contract. It aliases the canonical type in
// internal/template — there is one "which topic" concept across the CLI,
// shared by assembly and prompt-time facts.
type TopicKey = template.TopicKey

// Topic is one assembled topic: its key and the C# contract type its
// messages carry. The identifier it gets in the generated Topics class is
// derived by the template, not the CLI.
type Topic struct {
	TopicKey
	Contract string `json:"contract"`
}

// The two directions a message wiring can take. Extractors publish; loaders subscribe.
const (
	MessagePublish   = "publish"
	MessageSubscribe = "subscribe"
)

// Message is one message declaration in the system. Name doubles as the
// CloudEvents type; Contract is the .NET shared-project payload type derived
// from the message identity.
type Message struct {
	Name      string `json:"name"`
	Type      string `json:"type,omitempty"`
	Contract  string `json:"contract,omitempty"`
	Publisher string `json:"publisher,omitempty"`
	// Pubsub and Topic are the channel the message travels: its producer's.
	Pubsub string `json:"pubsub,omitempty"`
	Topic  string `json:"topic,omitempty"`
	// Schema is the registry schema version the system pins for the
	// message, as an xid; empty for a message the system does not pin. The
	// host declares it, so its published graph names the contract without
	// the workspace beside it.
	Schema string `json:"schema,omitempty"`
}

// Component is one assembled system block. Its wiring is shape-driven:
// Topic is nil for kinds without one, and Ports carries the named ports in
// the kind's order (From before To for transactional blocks).
//
// Topic is the derived transport channel for the component's message: the
// system pubsub and a topic named after the message. Subscribers receive the
// producer's channel during assembly. Its Pubsub stays empty until
// Model.UsePubsub names the system's.
type Component struct {
	AppID string    `json:"name"` // the Add<Kind> argument in the generated system class
	Kind  string    `json:"kind"` // a key of the blockParsers registry
	Topic *TopicKey `json:"-"`    // nil for kinds without a topic
	// Port is the single port of a topic block; empty for records that
	// predate it. Kept alongside Ports so the --output-json summary stays
	// additive-only.
	Port  string   `json:"port,omitempty"`
	Ports []string `json:"ports,omitempty"` // transactional blocks: exactly [from, to]
	// PortKinds maps each of Ports the block reaches through a client of its
	// own to template.PortKindExternal; a binding port has no entry.
	PortKinds map[string]string `json:"portKinds,omitempty"`
	// Endpoint is the HTTP port a gateway exposes and EndpointPath the path
	// it accepts items on; both empty for every other kind. The endpoint
	// shares the port namespace but is never a file port.
	Endpoint     string `json:"endpoint,omitempty"`
	EndpointPath string `json:"endpointPath,omitempty"`
	Path         string `json:"path"` // scaffold directory, for error messages

	// Message carries the component's message wiring: what it publishes or
	// subscribes by name. A routing subscriber's Message is its first route.
	Message *MessageWiring

	// AlsoPublishes are the other messages a producer publishes, on its
	// Message's topic; see Published.
	AlsoPublishes []MessageWiring `json:"-"`

	// Routes are a subscriber's rules in the order the sidecar evaluates
	// them, and Default what becomes of the events none of them matches.
	Routes  []template.Route
	Default string

	// channel is the topic the record declares it publishes or subscribes
	// on; empty for a record that predates the value.
	channel string

	// topicContract is the contract type of Topic, carried on the
	// component because topics dedupe across components: the model's
	// Topics list needs one contract per key, first seen wins.
	topicContract string
	// missingPort marks a topic-block record that predates the port value,
	// so Assemble can warn without failing the record.
	missingPort bool
}

// MessageWiring is the message-view wiring of one component.
type MessageWiring struct {
	Name string
	Kind string // MessagePublish or MessageSubscribe

	// Contract is the transitional .NET shared-project type recorded
	// alongside the message name; empty when the template no longer
	// records one.
	Contract string
}

// Port is one assembled port: the named edge a block reaches the outside
// world through. The declaration carries only the deployed transport shape;
// `sys create` resolves every port to a folder under the host's test/
// directory through the generated development definition. The identifier it
// gets in the generated Ports class is derived by the template, not the CLI.
type Port struct {
	Name string `json:"name"`
	// Kind is template.PortKindExternal for a port reached without a Dapr
	// binding, and empty for a binding port: the host declares it with
	// PortRef.DefineExternal and resolves it to no folder.
	Kind string `json:"kind,omitempty"`
}

// Endpoint is one assembled gateway endpoint: the port it is named by and the
// path callers post to. The path is part of the system's declaration because
// the ingress in front of the host routes it.
type Endpoint struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

// SharedLibrary is the workspace's contract project: referenced by the
// host, never declared as a component.
type SharedLibrary struct {
	Path string // scaffold directory
	Name string // project name; also the namespace and csproj basename
}

// Model is the assembled system declaration `sys create` generates code
// from. Name, ProjectName and SystemClass are filled in around the
// template render; Assemble leaves them empty.
type Model struct {
	Name        string // kebab-case system name
	ProjectName string // template-derived PascalCase name
	SystemClass string // template-derived ISystemDefinition class name
	Components  []Component
	Topics      []Topic    // sorted by (Pubsub, Name)
	Messages    []Message  // sorted by Name; the internal messagegroup
	Ports       []Port     // sorted by Name
	Endpoints   []Endpoint // gateways' HTTP ports, sorted by Name
	// Shared is the workspace's shared-library scaffold, nil when none
	// exists — valid for a topic-free system, and for a topic-bearing one
	// the host template scaffolds the contracts project as a dependency.
	Shared *SharedLibrary
	// Pins are the registry pins of the contracts project, empty when the
	// system pins nothing.
	Pins *contracts.Lock
}

// UsePubsub names the pub/sub of every channel Assemble left on the system's
// own — all of them, since a scaffold record never names one. The name needs
// the system, which assembly does not know: sys create derives it from its
// flag, sys update from the host's record.
func (m *Model) UsePubsub(pubsub string) {
	for i := range m.Components {
		if t := m.Components[i].Topic; t != nil && t.Pubsub == "" {
			t.Pubsub = pubsub
		}
	}
	for i := range m.Topics {
		if m.Topics[i].Pubsub == "" {
			m.Topics[i].Pubsub = pubsub
		}
	}
	for i := range m.Messages {
		if m.Messages[i].Topic != "" && m.Messages[i].Pubsub == "" {
			m.Messages[i].Pubsub = pubsub
		}
	}
}

// Published is every message a producer publishes: the one its pipeline is
// typed by, then the others it declares. Nil for a component that publishes
// nothing.
func (c *Component) Published() []MessageWiring {
	if c.Message == nil || c.Message.Kind != MessagePublish {
		return nil
	}
	return append([]MessageWiring{*c.Message}, c.AlsoPublishes...)
}
