package system

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/integrio-intropy/intropy-cli/internal/template"
)

// parseBlock reads one scaffold record's kind-specific values into the
// component's wiring. The parser owns per-record validation only; every
// cross-component check stays in Assemble, gated on the component's shape.
type parseBlock func(e template.ScaffoldEntry, c *Component) error

// blockParsers is the set of block kinds Assemble accepts. Records with a
// kind absent from the registry are skipped with a warning naming the
// supported kinds. Adding a kind is a constant, a parser, and an entry here.
var blockParsers = map[string]parseBlock{
	template.BlockKindExtractor:     parseExtractor,
	template.BlockKindGateway:       parseGateway,
	template.BlockKindJob:           parseJob,
	template.BlockKindLoader:        parseLoader,
	template.BlockKindTransactional: parseTransactional,
}

// supportedKinds lists the registry keys sorted, for the unsupported-kind
// warning.
func supportedKinds() []string {
	kinds := make([]string, 0, len(blockParsers))
	for k := range blockParsers {
		kinds = append(kinds, k)
	}
	sort.Strings(kinds)
	return kinds
}

// parseExtractor reads the one message an extractor publishes. The message
// identity is the declaration; system assembly derives the channel and
// payload type from it.
func parseExtractor(e template.ScaffoldEntry, c *Component) error {
	published, err := parsePublishes(e, c)
	if err != nil || !published {
		return err
	}
	return parseSinglePort(e, c)
}

// parseGateway reads a gateway: the message it publishes, as an extractor's,
// and the endpoint it exposes with its path. The endpoint is required — the
// template that introduced the kind always records it — and it is not a file
// port, so it stays out of Ports. The path defaults to /<message>, the default
// the framework applies to a record without one.
func parseGateway(e template.ScaffoldEntry, c *Component) error {
	published, err := parsePublishes(e, c)
	if err != nil {
		return err
	}
	endpoint, err := template.RecordValue(e, template.KeyPort)
	if err != nil {
		return err
	}
	c.Endpoint = endpoint
	if published {
		c.EndpointPath = "/" + c.Message.Name
	}
	if _, ok := e.Values[template.KeyEndpointPath]; ok {
		path, err := template.RecordValue(e, template.KeyEndpointPath)
		if err != nil {
			return err
		}
		if !strings.HasPrefix(path, "/") {
			return fmt.Errorf("%s: values.%s is %q; a path starts with /", e.Path, template.KeyEndpointPath, path)
		}
		c.EndpointPath = path
	}
	return nil
}

// parsePublishes reads the one message a producing block publishes and the
// channel it publishes on; false when the message derives no contract.
func parsePublishes(e template.ScaffoldEntry, c *Component) (bool, error) {
	message, err := template.ReadPublishesMessage(e)
	if err != nil {
		return false, preScalarMessageRecord(err)
	}
	contract := template.PascalCase(message)
	if contract == "" {
		return false, nil
	}
	channel, err := template.ReadChannel(e)
	if err != nil {
		return false, err
	}
	if channel == "" {
		channel = message
	}
	also, err := template.ReadAlsoPublishes(e)
	if err != nil {
		return false, err
	}
	c.channel = channel
	c.Topic = &TopicKey{Name: channel}
	c.topicContract = contract
	c.Message = &MessageWiring{Kind: MessagePublish, Name: message, Contract: contract}
	for _, m := range also {
		c.AlsoPublishes = append(c.AlsoPublishes, MessageWiring{Kind: MessagePublish, Name: m, Contract: template.PascalCase(m)})
	}
	return true, nil
}

// parseLoader reads the messages a loader routes — its routes, or the one
// message a record without routes subscribes to — what it does with the rest
// of its topic, and the topic it declares. Assembly checks every routed
// message's producer publishes on that topic and fails if one does not.
func parseLoader(e template.ScaffoldEntry, c *Component) error {
	routes, err := template.ReadRoutes(e)
	if err != nil {
		if _, routed := e.Values[template.KeyRoutes]; routed {
			return err
		}
		return preScalarMessageRecord(err)
	}
	if c.Default, err = template.ReadDefault(e); err != nil {
		return err
	}
	if c.channel, err = template.ReadChannel(e); err != nil {
		return err
	}
	c.Routes = routes
	// The pipeline's message is subscribes; a record routing without it
	// predates the key and is typed by its first route.
	message, ok := template.SoftValue(e.Values, template.KeySubscribes)
	if !ok {
		message = routes[0].Message
	}
	c.Message = &MessageWiring{Kind: MessageSubscribe, Name: message}
	return parseSinglePort(e, c)
}

// preScalarMessageRecord reports a message-wiring read failure as the
// migration it is: a record scaffolded before the scalar message DSL carries
// nested blocks or legacy flat keys, and no fallback reads them. The guidance
// names both migration paths — set the scalar key, or re-scaffold.
func preScalarMessageRecord(err error) error {
	return fmt.Errorf("%w\nthis record predates the scalar message DSL: set values.publishes (extractor, gateway) or values.subscribes (loader) to the message name in the record's values, or re-scaffold the integration with a current template release", err)
}

func parseSinglePort(e template.ScaffoldEntry, c *Component) error {
	if _, ok := e.Values[template.KeyPort]; ok {
		port, err := template.RecordValue(e, template.KeyPort)
		if err != nil {
			return err
		}
		c.Port = port
		c.Ports = []string{port}
		if err := readPortKind(e, c, template.KeyPortKind, port); err != nil {
			return err
		}
	} else {
		c.missingPort = true
	}
	return nil
}

// parseTransactional parses the wiring of a transactional block: exactly
// two ports, From before To, and no message. Both ports are required — a
// half-wired transactional block would render broken code.
func parseTransactional(e template.ScaffoldEntry, c *Component) error {
	from, err := template.RecordValue(e, template.KeyFromPort)
	if err != nil {
		return err
	}
	to, err := template.RecordValue(e, template.KeyToPort)
	if err != nil {
		return err
	}
	c.Ports = []string{from, to}
	if err := readPortKind(e, c, template.KeyFromPortKind, from); err != nil {
		return err
	}
	return readPortKind(e, c, template.KeyToPortKind, to)
}

// readPortKind records the kind the scaffold record's key gives port. An
// absent key means a binding port, which needs no entry; any value other
// than binding or external is refused rather than rendered as a binding.
func readPortKind(e template.ScaffoldEntry, c *Component, key, port string) error {
	kind, err := template.RecordValueDefault(e, key, template.PortKindBinding)
	if err != nil {
		return err
	}
	switch kind {
	case template.PortKindBinding:
		return nil
	case template.PortKindExternal:
		if c.PortKinds == nil {
			c.PortKinds = map[string]string{}
		}
		c.PortKinds[port] = kind
		return nil
	default:
		return fmt.Errorf("%s: values.%s is %q; a port is %q or %q",
			filepath.Join(e.Path, filepath.FromSlash(template.ScaffoldRelPath)), key, kind,
			template.PortKindBinding, template.PortKindExternal)
	}
}

// parseJob reads a job: nothing beyond its app id. A job wires no message,
// port or endpoint, so its record carries no wiring to read, and it joins
// the system as a component of its own.
func parseJob(template.ScaffoldEntry, *Component) error {
	return nil
}
