package system

import (
	"fmt"
	"path/filepath"

	"github.com/integrio-intropy/intropy-cli/internal/template"
)

// buildPayload assembles the value map passed as SetValues to the
// system-host template. The payload carries workspace facts only — topic and
// port names, component wiring, the detected contracts sibling — and the
// template derives everything that exists only inside the generated
// files: the Topics/Ports field identifiers, the joins between
// components and those fields, and the csproj ProjectReference path.
//
// The contracts sibling travels as a relative include: the template renders
// it verbatim into the host csproj's ProjectReference, and the host is
// always created as a sibling of the contracts project, so the CLI's
// workspace-relative path and the include differ only by the leading "../".
// Computing the include here keeps the templates (and the test fixtures that
// mirror them) free of host-side path arithmetic.
func buildPayload(m *Model, outputDir, kebab string) (map[string]any, error) {
	topics := make([]any, len(m.Topics))
	for i, t := range m.Topics {
		topics[i] = map[string]any{
			"pubsub":   t.Pubsub,
			"name":     t.Name,
			"contract": t.Contract,
		}
	}

	ports := make([]any, len(m.Ports))
	for i, c := range m.Ports {
		ports[i] = PortEntry(c)
	}

	// A gateway's endpoint is listed apart from the ports: the host resolves
	// every port to a file binding, and an endpoint is served over HTTP.
	endpoints := make([]any, len(m.Endpoints))
	for i, e := range m.Endpoints {
		endpoints[i] = map[string]any{
			template.KeyName: e.Name,
			template.KeyPath: e.Path,
		}
	}

	components := make([]any, len(m.Components))
	for i, c := range m.Components {
		components[i] = ComponentEntry(c)
	}

	// The internal messagegroup: what the components declare by name,
	// disjoint from the transport list above. Host templates that predate
	// the section ignore the key; message-aware templates render from it.
	messages := make([]any, len(m.Messages))
	for i, msg := range m.Messages {
		messages[i] = MessageEntry(msg)
	}

	payload := map[string]any{
		"name":       kebab,
		"topics":     topics,
		"messages":   messages,
		"ports":      ports,
		"endpoints":  endpoints,
		"components": components,
	}
	if m.Shared != nil {
		include, err := contractsInclude(outputDir, *m.Shared)
		if err != nil {
			return nil, err
		}
		payload["sharedContracts"] = map[string]any{
			"name":    m.Shared.Name,
			"include": include,
		}
	}
	return payload, nil
}

// PortEntry is one port as the system-host template consumes it, in the sys
// create payload and in the port list sys update stores. Kind appears only for
// an external port, so a binding-only system's payload is unchanged.
func PortEntry(p Port) map[string]any {
	e := map[string]any{template.KeyName: p.Name}
	if p.Kind != "" {
		e["kind"] = p.Kind
	}
	return e
}

// MessageEntry is one message as the system-host template consumes it, in
// the sys create payload and in the message list sys update stores. The
// channel rides along so the host declares a message on a topic other than
// its name — what lets several messages share the one topic a loader routes.
func MessageEntry(msg Message) map[string]any {
	e := map[string]any{
		"name": msg.Name,
		"type": msg.Type,
	}
	if msg.Contract != "" {
		e["contract"] = msg.Contract
	}
	if msg.Publisher != "" {
		e["publisher"] = msg.Publisher
	}
	if msg.Topic != "" {
		e[template.KeyPubsub] = msg.Pubsub
		e[template.KeyTopic] = msg.Topic
	}
	if msg.Schema != "" {
		e[template.KeySchema] = msg.Schema
	}
	return e
}

// ComponentEntry is one component's wiring as the system-host template
// consumes it — both in the sys create payload and in the component list
// sys update stores in the host's scaffold record.
//
// Kind is verbatim: Assemble already validated it against the parse
// registry. The wiring fields follow the component's shape, not its kind
// — a topic carries topic, one port port, two ports fromPort/toPort —
// and the template resolves each name to the field identifier it derived
// for the topic or port. The keys match the transactional scaffold
// record's: the template library's system-host reads fromPort/toPort
// (template release v0.4.0+).
func ComponentEntry(c Component) map[string]any {
	entry := map[string]any{
		template.KeyAppID: c.AppID,
		"kind":            c.Kind,
	}
	if c.Topic != nil {
		entry[template.KeyTopic] = map[string]any{
			template.KeyPubsub: c.Topic.Pubsub,
			template.KeyName:   c.Topic.Name,
		}
	}
	if c.Message != nil {
		switch c.Message.Kind {
		case MessagePublish:
			entry[template.KeyPublishes] = c.Message.Name
			if len(c.AlsoPublishes) > 0 {
				also := make([]any, len(c.AlsoPublishes))
				for i, m := range c.AlsoPublishes {
					also[i] = m.Name
				}
				entry[template.KeyAlsoPublishes] = also
			}
		case MessageSubscribe:
			entry[template.KeySubscribes] = c.Message.Name
		}
	}
	if len(c.Routes) > 0 {
		routes := make([]any, len(c.Routes))
		for i, r := range c.Routes {
			route := map[string]any{template.KeyMessage: r.Message}
			if r.When != "" {
				route[template.KeyWhen] = r.When
			}
			routes[i] = route
		}
		entry[template.KeyRoutes] = routes
		entry[template.KeyDefault] = c.Default
	}
	if c.Endpoint != "" {
		entry[template.KeyEndpoint] = c.Endpoint
	}
	switch len(c.Ports) {
	case 0:
	case 1:
		entry[template.KeyPort] = c.Ports[0]
	default:
		entry[template.KeyFromPort] = c.Ports[0]
		entry[template.KeyToPort] = c.Ports[1]
	}
	return entry
}

// contractsInclude computes the ProjectReference Include path from the
// host's output directory to the shared library's csproj, slash-separated.
func contractsInclude(outputDir string, shared SharedLibrary) (string, error) {
	absOut, err := filepath.Abs(outputDir)
	if err != nil {
		return "", err
	}
	absShared, err := filepath.Abs(shared.Path)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(absOut, absShared)
	if err != nil {
		return "", fmt.Errorf("compute path from %s to shared contracts project %s: %w", outputDir, shared.Path, err)
	}
	return filepath.ToSlash(filepath.Join(rel, shared.Name+".csproj")), nil
}
