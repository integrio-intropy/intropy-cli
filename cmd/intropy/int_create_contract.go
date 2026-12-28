package main

// The message gate of `int create --subscribes/--publishes`: decide where
// the component's message comes from before anything renders. The system's
// pins and components answer first; the registry is read only for a message
// the system does not use yet.

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"time"

	"github.com/integrio-intropy/intropy-cli/internal/contracts"
	"github.com/integrio-intropy/intropy-cli/internal/template"
)

// messageOrigin is where a component's message resolved: a registry message
// (pinned set) or one private to the system (pinned nil).
type messageOrigin struct {
	message   string
	direction string
	pinned    *contracts.Entry
	// pin is set when the system does not hold the pin yet: it is written
	// once the component exists.
	pin *contracts.Pin
	// published is whether a component in the workspace publishes the
	// message, so its topic is known here.
	published bool
}

// messageResolver resolves the messages of one `int create`.
type messageResolver struct {
	stderr    io.Writer
	systemDir string
	facts     *template.WorkspaceFacts
	source    *pinSource
	local     bool
	now       time.Time
}

// resolve finds where ref comes from, in order: a pin the system holds, a
// component of the system that declares it, and the registry, which pins it.
// --local declares a new private message instead of asking the registry, and
// never one that would shadow a shared message. contract is the payload type
// for a new pin, "" for the one the templates derive.
func (r *messageResolver) resolve(ctx context.Context, ref messageRef, direction, contract string) (*messageOrigin, error) {
	_, published := r.facts.ContractForMessage(ref.name)
	origin := &messageOrigin{message: ref.name, direction: direction, published: published}

	if project := contractsProject(r.systemDir); project != "" {
		lock, err := contracts.Load(project)
		if err != nil {
			return nil, err
		}
		if e, ok := lock.Entry(ref.name); ok {
			if r.local {
				return nil, newUsageErrorf("%s is a registry message this system pins, so it cannot be private\ndrop --local to use the pin", ref.name)
			}
			if ref.version != "" && e.SchemaVersion != e.Schema+"/versions/"+ref.version {
				return nil, newUsageErrorf("%s is pinned @ %s, and a system has one pin per message\nto move it for every component: 'intropy sys update --message %s@%s'", ref.name, e.SchemaVersion, ref.name, ref.version)
			}
			origin.pinned = &e
			fmt.Fprintf(r.stderr, "%s is pinned by this system @ %s\n", ref.name, e.SchemaVersion)
			return origin, nil
		}
	}
	_, declared := declaredMessage(r.systemDir, ref.name)
	if (declared || r.local) && ref.version != "" {
		return nil, newUsageErrorf("%s is private to this system, and a private message has no versions", ref.name)
	}
	if declared {
		return origin, nil
	}
	if r.local {
		return origin, r.refuseShadowing(ctx, ref.name)
	}

	if contract == "" {
		contract = template.PascalCase(ref.name)
	}
	if !contractName.MatchString(contract) {
		return nil, newUsageErrorf("invalid payload type %q for %s (a type name: a letter, then letters or digits)", contract, ref.name)
	}
	pin, err := r.source.resolve(ctx, r.stderr, ref, contract, r.now)
	switch {
	case asNotFound(err):
		return nil, newUsageErrorf("%s\nfor a shared message, define it with 'intropy message create'; for one private to this system, add --local", r.source.notFound(ref.name))
	case isUsageError(err):
		return nil, newUsageErrorf("%s is not used by this system yet, and there is no registry to pin it from\n%v\nfor a message private to this system, add --local", ref.name, err)
	case err != nil:
		return nil, fmt.Errorf("%s is not used by this system yet, so it is read from the registry: %w", ref.name, err)
	}
	entry := pin.Entry()
	origin.pin, origin.pinned = &pin, &entry
	return origin, nil
}

// refuseShadowing refuses a private message with a shared one's name. A
// registry that is not configured or does not answer cannot tell, and private
// messages must work without one.
func (r *messageResolver) refuseShadowing(ctx context.Context, message string) error {
	doc, err := r.source.export(ctx)
	if err != nil {
		if !isUsageError(err) {
			fmt.Fprintf(r.stderr, "warning: not checked whether %s is a registry message: %v\n", message, err)
		}
		return nil
	}
	for _, g := range doc.MessageGroups {
		if _, ok := g.Messages[message]; ok {
			return newUsageErrorf("%s is a message in %s, so it cannot be private to this system\ndrop --local to pin it", message, r.source.reader.Source())
		}
	}
	return nil
}

// writePins pins what origins took from the registry, now that the component
// and the contracts project it needs exist.
func (r *messageResolver) writePins(origins []*messageOrigin) error {
	var pins []contracts.Pin
	for _, o := range origins {
		if o.pin != nil {
			pins = append(pins, *o.pin)
		}
	}
	if len(pins) == 0 {
		return nil
	}
	project := contractsProject(r.systemDir)
	if project == "" {
		project = filepath.Join(r.systemDir, defaultContractsDir)
	}
	change, err := contracts.Plan(project, pins...)
	if err != nil {
		return err
	}
	if err := change.Write(); err != nil {
		return err
	}
	reportPins(r.stderr, project, change.Results)
	return nil
}

// defaultTopic is the topic of a registry message when the user names none,
// and the one place it is decided. A component of the system that publishes
// the message settles it. Otherwise it is the message's group, which a
// publisher and a subscriber in different systems both read from the
// contract. A private message has no default here: the templates use its name.
func (r *messageResolver) defaultTopic(o *messageOrigin) string {
	if o == nil || o.pinned == nil {
		return ""
	}
	if topic, ok := publisherTopic(r.systemDir, o.message); ok {
		return topic
	}
	return o.pinned.Group
}

// publisherTopic is the topic a component of the system publishes message on.
// An unreadable record publishes nothing here; assembly reports it.
func publisherTopic(systemDir, message string) (string, bool) {
	entries, _ := template.ListScaffolds(systemDir)
	for _, e := range entries {
		first, err := template.ReadPublishesMessage(e)
		if err != nil {
			continue
		}
		also, err := template.ReadAlsoPublishes(e)
		if err != nil || (first != message && !slices.Contains(also, message)) {
			continue
		}
		topic, err := template.ReadChannel(e)
		if err != nil {
			continue
		}
		return cmp.Or(topic, first), true
	}
	return "", false
}

// refuseChannel refuses --set channel for a template that derives it: the
// derived value would silently replace the one the user set, and the
// component would use another topic.
func refuseChannel(sets map[string]any) func(*template.Template) error {
	return func(t *template.Template) error {
		_, set := sets[template.KeyChannel]
		_, derived := t.Spec.Values[template.KeyChannel]
		if set && derived {
			return newUsageErrorf("--set %s has no effect: the template derives it from the topic\nname the topic instead: --set %s=<topic>", template.KeyChannel, template.KeyTopic)
		}
		return nil
	}
}

// reportTopic says what the created component's topic asks of other systems,
// which nothing checks when it is created.
func reportTopic(stderr io.Writer, origins []*messageOrigin, topic string) {
	if topic == "" {
		return
	}
	for _, o := range origins {
		switch {
		case o.pinned == nil:
		case o.direction == template.MessageDirectionSubscribe && !o.published:
			fmt.Fprintf(stderr, "listening on topic %s: the publisher of %s must use the same one\n", topic, o.message)
		case o.direction == template.MessageDirectionPublish && topic != o.pinned.Group:
			fmt.Fprintf(stderr, "warning: %s is published on topic %s, not on its message group's topic %s\nsubscribers in other systems must name it: --set %s=%s\n", o.message, topic, o.pinned.Group, template.KeyTopic, topic)
		}
	}
}

// renderValues tells the template the message is a registry message, so it
// renders no hand-written payload record for it. Private messages add
// nothing, and render exactly as before.
func (o *messageOrigin) renderValues() map[string]any {
	if o == nil || o.pinned == nil {
		return nil
	}
	return map[string]any{template.ReservedRegistryMessageKey: map[string]any{
		"message":       o.message,
		"schemaVersion": o.pinned.SchemaVersion,
		"format":        o.pinned.Format,
		"contract":      o.pinned.Contract,
	}}
}

// fixedValues makes a component of a pinned message compile against the
// type the pin names. It is fixed, not set: the templates derive the
// payload type from the message, and a derived value replaces a set one.
// A new pin takes the payload type the user sets; one the system already
// holds keeps its own, since other components compile against it.
func (o *messageOrigin) fixedValues(sets map[string]any) (map[string]any, error) {
	if o == nil || o.pinned == nil {
		return nil, nil
	}
	if v, set := sets[template.KeyPayloadType]; set && v != o.pinned.Contract {
		return nil, newUsageErrorf("--set %s=%v conflicts with the pinned contract %s of %s\nthe system's components compile against %s: drop --set %s",
			template.KeyPayloadType, v, o.pinned.Contract, o.message, o.pinned.Contract, template.KeyPayloadType)
	}
	return map[string]any{template.KeyPayloadType: o.pinned.Contract}, nil
}
