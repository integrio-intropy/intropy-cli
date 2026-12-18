package main

// The message gate of `int create --subscribes/--publishes`: decide where
// the component's message comes from before anything renders. Resolution
// is local — the system's pins, then the workspace — and never contacts a
// registry; `message add` is where a registry message gets pinned.

import (
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"github.com/integrio-intropy/intropy-cli/internal/contracts"
	"github.com/integrio-intropy/intropy-cli/internal/template"
)

// messageOrigin is where a component's message resolved: pinned by the
// system (pinned set) or internal to the workspace (pinned nil).
type messageOrigin struct {
	message   string
	direction string
	pinned    *contracts.Entry
	// published is whether a component in the workspace publishes the
	// message, so its topic is known here.
	published bool
}

// resolveMessageOrigin resolves the message --subscribes or --publishes
// names, in order: a pin the system holds, then a component in the
// workspace that publishes it. A published name found nowhere declares a
// new internal message; a subscribed one fails, naming both places
// searched and the command that pins it.
func resolveMessageOrigin(stderr io.Writer, message, direction, workspaceRoot string, facts *template.WorkspaceFacts) (*messageOrigin, error) {
	if message == "" {
		return nil, nil
	}
	_, published := facts.ContractForMessage(message)
	origin := &messageOrigin{message: message, direction: direction, published: published}
	project := contractsProject(workspaceRoot)
	if project != "" {
		lock, err := contracts.Load(project)
		if err != nil {
			return nil, err
		}
		if e, ok := lock.Entry(message); ok {
			origin.pinned = &e
			fmt.Fprintf(stderr, "%s is pinned by this system @ %s\n", message, e.SchemaVersion)
			return origin, nil
		}
	}
	if published || direction == template.MessageDirectionPublish {
		return origin, nil
	}
	return nil, unresolvedMessageError(message, project)
}

// unresolvedMessageError names both places a subscribed message was looked
// for, and the command that pins it from the registry.
func unresolvedMessageError(message, project string) error {
	var b strings.Builder
	fmt.Fprintf(&b, "message %s not found\n", message)
	fmt.Fprintf(&b, "  workspace   no component publishes it\n")
	if project == "" {
		fmt.Fprintf(&b, "  pins        this system pins no registry messages\n")
	} else {
		fmt.Fprintf(&b, "  pins        %s does not pin it\n", relToWorkdir(filepath.Join(project, contracts.LockFileName)))
	}
	fmt.Fprintf(&b, "use 'intropy message add %s' to pin it from the registry", message)
	return newUsageErrorf("%s", b.String())
}

// requireChannel refuses a subscription to another system's message that
// does not name its topic. The registry records no channels, and a
// publisher may put several messages on one topic, so the topic is not
// derivable: guessing one would scaffold a loader listening to nothing.
func (o *messageOrigin) requireChannel(sets map[string]any) error {
	if o == nil || o.pinned == nil || o.published || o.direction != template.MessageDirectionSubscribe {
		return nil
	}
	if ch, _ := sets[template.KeyChannel].(string); ch != "" {
		return nil
	}
	return newUsageErrorf("%s is published by another system, and its topic is not known here\nname the topic its publisher uses: --set %s=<topic>", o.message, template.KeyChannel)
}

// renderValues tells the template the message is a registry message, so it
// renders no hand-written payload record for it. Internal messages add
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
// A different payload type the user sets is refused; the pin names the
// type, so --contract on 'message add' is where to choose it.
func (o *messageOrigin) fixedValues(sets map[string]any) (map[string]any, error) {
	if o == nil || o.pinned == nil {
		return nil, nil
	}
	if v, set := sets[template.KeyPayloadType]; set && v != o.pinned.Contract {
		return nil, newUsageErrorf("--set %s=%v conflicts with the pinned contract %s of %s\nthe pin names the payload type: pin the message with 'intropy message add %s --contract <Type>'",
			template.KeyPayloadType, v, o.pinned.Contract, o.message, o.message)
	}
	return map[string]any{template.KeyPayloadType: o.pinned.Contract}, nil
}
