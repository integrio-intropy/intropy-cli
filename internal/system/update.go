package system

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"

	"github.com/integrio-intropy/intropy-cli/internal/contracts"
	"github.com/integrio-intropy/intropy-cli/internal/template"
	"github.com/integrio-intropy/intropy-cli/internal/topology"
)

// ErrNoOrphans reports an update that found nothing to add or refresh.
// Callers can match it to suppress the message; the update itself prints
// the empty state and returns nil.
var ErrNoOrphans = errors.New("no orphaned or changed components found")

// UpdateOptions configures Update. StartDir is the invocation directory —
// the workspace root, by the command's contract — and every writer has the
// same defaults as CreateOptions.
type UpdateOptions struct {
	StartDir   string
	Force      bool
	DryRun     bool
	OutputJSON string // "-" means stdout
	Stdout     io.Writer
	Stderr     io.Writer
	HTTP       *http.Client
	UserAgent  string

	// Template, Owner, Repo and Version override the pin the host's
	// scaffold record carries. Zero values render with exactly what
	// sys create pinned. Source carries the fetch seams (GitHubBaseURL
	// redirects the latest-release API call in tests).
	Template string
	Owner    string
	Repo     string
	Version  string
	Source   template.SourceOptions

	// Pins, when set, are pins to move with the update. The host is worked
	// out against them first, and they are written only once it can follow,
	// so the lock is never left ahead of a host that cannot be updated.
	Pins *contracts.Change
}

// writePins writes the pins the update moves, if any.
func (o *UpdateOptions) writePins() error {
	if o.Pins == nil || o.DryRun {
		return nil
	}
	return o.Pins.Write()
}

// UpdateResult is the machine-readable summary --output json writes.
// Field names are stable and additive-only.
type UpdateResult struct {
	HostDir   string                 `json:"hostDir"`
	System    string                 `json:"system"`
	Added     []string               `json:"added"`
	Refreshed []string               `json:"refreshed,omitempty"` // declared components rewritten from their scaffold
	Kept      []string               `json:"kept,omitempty"`      // declared components whose scaffold is gone
	Pinned    []string               `json:"pinned,omitempty"`    // messages whose registry pin the host now declares
	Files     []template.FileOutcome `json:"files,omitempty"`
	DryRun    bool                   `json:"dryRun"`
	Template  string                 `json:"template,omitempty"`
	Owner     string                 `json:"owner,omitempty"`
	Repo      string                 `json:"repo,omitempty"`
	Version   string                 `json:"version,omitempty"`
}

// updatePlan is the pure half of an update: the located host, the baseline
// the host record stores, the orphans a workspace scan found, and the
// merged values a re-render consumes.
type updatePlan struct {
	hostDir   string             // host project directory, as located
	hostRec   *template.Scaffold // the host's own record
	baseline  map[string]any     // the record's values, preserved verbatim
	orphans   []Component        // assemblable scaffolds the record does not declare
	refreshed []Component        // declared components whose scaffold now says something else
	kept      []string           // baseline appIds with no scaffold left
	messages  []Message          // the assembled messages, with the system's pins
	repinned  []string           // messages whose pin the record does not carry yet
	pins      *contracts.Lock    // the system's registry pins
}

func (o *UpdateOptions) applyDefaults() {
	if o.StartDir == "" {
		o.StartDir = "."
	}
	if o.Stdout == nil {
		o.Stdout = os.Stdout
	}
	if o.Stderr == nil {
		o.Stderr = os.Stderr
	}
	if o.UserAgent == "" {
		o.UserAgent = "intropy-cli"
	}
}

// Update folds orphaned components — scaffolded integrations the host's
// record does not declare — into the workspace's system host, and rewrites
// declared components whose scaffold records changed: a component owns its
// wiring, its subscription rules included. The baseline is the host record's
// stored values, so a component whose scaffold disappeared stays declared.
// The record is rewritten last, after every declaration file landed, and
// never on a conflict, so a failed update retries against an honest baseline.
func Update(ctx context.Context, opts UpdateOptions) error {
	opts.applyDefaults()

	plan, err := planUpdate(opts)
	if err != nil {
		return err
	}
	if len(plan.orphans) == 0 && len(plan.refreshed) == 0 && len(plan.repinned) == 0 {
		if err := opts.writePins(); err != nil {
			return err
		}
		fmt.Fprintln(opts.Stderr, ErrNoOrphans.Error())
		// The record is current, but a hand-edited host can still declare
		// pins the lock does not hold: only its graph says which.
		if plan.pins != nil && len(plan.pins.Messages) > 0 {
			warnTopologyDrift(ctx, opts, plan, nil)
		}
		return nil
	}
	for _, appID := range plan.kept {
		fmt.Fprintf(opts.Stderr, "note: component %s declared but no scaffold found — kept as declared\n", appID)
	}

	// The payload and the record rewrite both start from the record's own
	// values, so hand-recorded keys survive the round-trip untouched.
	merged := make(map[string]any, len(plan.baseline))
	for k, v := range plan.baseline {
		merged[k] = v
	}
	mergedComponents, err := mergedComponentEntries(plan)
	if err != nil {
		return err
	}
	merged["components"] = mergedComponents
	if err := mergeWiring(plan, merged); err != nil {
		return err
	}

	names := appIDs(plan.orphans)
	refreshed := appIDs(plan.refreshed)
	if len(names) > 0 {
		fmt.Fprintf(opts.Stderr, "updating %s: adding components %s\n", plan.hostDir, strings.Join(names, ", "))
	}
	if len(refreshed) > 0 {
		fmt.Fprintf(opts.Stderr, "updating %s: refreshing components %s\n", plan.hostDir, strings.Join(refreshed, ", "))
	}
	if len(plan.repinned) > 0 {
		fmt.Fprintf(opts.Stderr, "updating %s: pinning messages %s\n", plan.hostDir, strings.Join(plan.repinned, ", "))
	}

	// The fetch resolves once against the merged payload; the baseline and
	// override payloads re-resolve against the same extracted library, so a
	// template override fetches what it renders and one download serves
	// all three resolutions.
	prep, err := template.PrepareCreate(ctx, template.CreateOptions{
		Template:   orDefault(opts.Template, plan.hostRec.Template),
		Version:    orDefault(opts.Version, plan.hostRec.Version),
		SetValues:  merged,
		NoInput:    true,
		OnManifest: requireFactsPayload,
		Stdin:      strings.NewReader(""),
		Stdout:     opts.Stdout,
		Stderr:     opts.Stderr,
		HTTP:       opts.HTTP,
		UserAgent:  opts.UserAgent,
		Owner:      orDefault(opts.Owner, plan.hostRec.Owner),
		Repo:       orDefault(opts.Repo, plan.hostRec.Repo),
		Source:     opts.Source,
	})
	if err != nil {
		return err
	}
	defer prep.Cleanup()

	// The baseline is what the host was last rendered from; the render
	// decides per file whether a difference is the update itself (safe to
	// write) or a genuine divergence (a conflict). A template override
	// invalidates the baseline, so the strict comparison applies instead —
	// but an override naming exactly what the record already pins renders
	// from the same template and keeps it. The dashboard's sync always
	// passes its held release explicitly; without the equality check every
	// dashboard-driven update would conflict on the files it must write.
	matchesPin := (opts.Template == "" || opts.Template == plan.hostRec.Template) &&
		(opts.Version == "" || opts.Version == plan.hostRec.Version) &&
		(opts.Owner == "" || opts.Owner == plan.hostRec.Owner) &&
		(opts.Repo == "" || opts.Repo == plan.hostRec.Repo)
	var baseline map[string]any
	if matchesPin {
		baseline, err = template.Resolve(prep.Manifest, nil, strings.NewReader(""), plan.baseline, nil)
		if err != nil {
			fmt.Fprintf(opts.Stderr, "note: stored values do not re-resolve against %s@%s (%v) — treating every differing file as a conflict\n", prep.Template, prep.Version, err)
		}
	}

	render := func(dryRun bool) ([]template.FileOutcome, error) {
		outcomes, err := template.RenderUpdate(prep.SkeletonRoot, plan.hostDir, prep.Values, prep.Manifest.Spec.Files, template.RenderUpdateOptions{
			Force:    opts.Force,
			DryRun:   dryRun,
			Baseline: baseline,
		})
		if err != nil {
			return nil, err
		}
		if conflicts := conflictPaths(outcomes); len(conflicts) > 0 {
			return nil, fmt.Errorf("declaration files differ from what the update would render: %s\nreconcile them by hand, or re-run with --force to overwrite", strings.Join(conflicts, ", "))
		}
		return outcomes, nil
	}
	if opts.Pins != nil && !opts.DryRun {
		if _, err := render(true); err != nil {
			return err
		}
		if err := opts.writePins(); err != nil {
			return err
		}
	}
	outcomes, err := render(opts.DryRun)
	if err != nil {
		return err
	}

	// The record goes last: a rerun after a partial failure must recompute
	// the same orphan set, which only an un-rewritten baseline guarantees.
	if !opts.DryRun {
		updated := *plan.hostRec
		updated.Values = merged
		if err := template.WriteScaffold(plan.hostDir, updated); err != nil {
			return err
		}
		fmt.Fprintf(opts.Stderr, "updated %s: added %d, refreshed %d component(s), pinned %d message(s)\n", plan.hostDir, len(plan.orphans), len(plan.refreshed), len(plan.repinned))
		warnTopologyDrift(ctx, opts, plan, mergedComponents)
	}

	return maybeWriteUpdateResult(opts, plan, names, refreshed, outcomes, prep)
}

func appIDs(components []Component) []string {
	ids := make([]string, len(components))
	for i, c := range components {
		ids[i] = c.AppID
	}
	return ids
}

// planUpdate locates the workspace's single system host and computes the
// orphan diff. Nothing is written; the scan root is the host's parent so a
// sibling scaffold is always seen, and running from inside the host
// directory is a clear error rather than a silently empty scan.
func planUpdate(opts UpdateOptions) (*updatePlan, error) {
	hosts, warnings := template.ListSystemHosts(opts.StartDir)
	for _, w := range warnings {
		fmt.Fprintf(opts.Stderr, "warning: %v\n", w)
	}
	switch len(hosts) {
	case 0:
		// A scaffold record in the invocation directory itself means the
		// user is standing in a project, not above one.
		if _, root, err := template.FindScaffold(opts.StartDir); err == nil {
			return nil, fmt.Errorf("%s is a scaffolded project, not a workspace\nrun 'intropy sys update' from the workspace root — the host's parent directory", root)
		}
		return nil, errors.New("no system host found in this directory\nrun 'intropy sys create' first, or run 'intropy sys update' from the workspace root")
	case 1:
	default:
		dirs := make([]string, len(hosts))
		for i, h := range hosts {
			dirs[i] = h.Path
		}
		return nil, fmt.Errorf("found %d system hosts (%s); 'sys update' updates exactly one — run it from a workspace with a single host", len(hosts), strings.Join(dirs, ", "))
	}
	host := hosts[0]

	// Running from inside the host means the sibling scan below sees
	// nothing; refuse rather than report a phantom no-op.
	absStart, err := filepath.Abs(opts.StartDir)
	if err != nil {
		return nil, err
	}
	absHost, err := filepath.Abs(host.Path)
	if err != nil {
		return nil, err
	}
	if rel, err := filepath.Rel(absHost, absStart); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return nil, fmt.Errorf("%s is inside the system host %s\nrun 'intropy sys update' from the workspace root — the host's parent directory", opts.StartDir, host.Path)
	}

	// The baseline is the record's stored values: components, topics and
	// ports arrive as []any of map[string]any after the JSON round-trip.
	recordPath := filepath.Join(host.Path, filepath.FromSlash(template.ScaffoldRelPath))
	rawComponents, ok := host.Values["components"].([]any)
	if !ok {
		return nil, fmt.Errorf("%s: values.components is missing or not a list — the record does not match what sys create writes", recordPath)
	}
	declared := map[string]map[string]any{}
	for _, c := range rawComponents {
		m, ok := c.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("%s: values.components entry has type %T, expected object", recordPath, c)
		}
		appID, _ := m[template.KeyAppID].(string)
		if appID == "" {
			return nil, fmt.Errorf("%s: values.components entry has no appId", recordPath)
		}
		declared[appID] = m
	}

	// Candidates come from the sibling scan; the host's parent is the
	// system root regardless of where below it the command was invoked.
	scanRoot := filepath.Dir(host.Path)
	entries, scanWarnings := template.ListScaffolds(scanRoot)
	for _, w := range scanWarnings {
		fmt.Fprintf(opts.Stderr, "warning: %v\n", w)
	}
	warnf := func(format string, args ...any) {
		fmt.Fprintf(opts.Stderr, "warning: "+format+"\n", args...)
	}
	var pins *contracts.Lock
	if opts.Pins != nil {
		pins = opts.Pins.Lock()
	}
	model, err := assembleCandidates(entries, pins, warnf)
	if err != nil {
		return nil, err
	}
	system, err := template.RecordValue(host, template.KeyName)
	if err != nil {
		return nil, err
	}
	pubsub := template.SystemPubsub(system)
	if stored := storedPubsub(host.Values); stored != "" && stored != pubsub {
		// A host created before systems owned their pub/sub declares the
		// legacy name. Folding new components onto another would split the
		// host's messages across two components; it keeps one until re-created.
		warnf("%s declares its messages on pub/sub %q, not %q: kept for the components this update folds in; re-create the host with 'intropy sys create' to move the system to its own pub/sub",
			host.Path, stored, pubsub)
		pubsub = stored
	}
	model.UsePubsub(pubsub)

	var orphans, refreshed []Component
	for _, c := range model.Components {
		stored, ok := declared[c.AppID]
		switch {
		case !ok:
			orphans = append(orphans, c)
		case !reflect.DeepEqual(stored, refreshedEntry(stored, c)) || endpointChanged(host.Values, c):
			refreshed = append(refreshed, c)
		}
	}
	var kept []string
	present := map[string]bool{}
	for _, c := range model.Components {
		present[c.AppID] = true
	}
	for appID := range declared {
		if !present[appID] {
			kept = append(kept, appID)
		}
	}
	sort.Strings(kept)

	return &updatePlan{
		hostDir:   host.Path,
		hostRec:   &host.Scaffold,
		baseline:  host.Values,
		orphans:   orphans,
		refreshed: refreshed,
		kept:      kept,
		messages:  model.Messages,
		repinned:  repinnedMessages(host.Values, model.Messages),
		pins:      model.Pins,
	}, nil
}

// repinnedMessages names the pinned messages the record has not caught up
// with: a declared message whose pin moved or is new, and a pinned
// subscription the record does not declare at all. A published message the
// record lacks is not one: its component is an orphan or refreshed, and
// brings it in.
func repinnedMessages(values map[string]any, messages []Message) []string {
	stored := recordedSchemas(values)
	var out []string
	for _, m := range messages {
		schema, declared := stored[m.Name]
		switch {
		case m.Schema == "":
		case declared && schema != m.Schema:
			out = append(out, m.Name)
		case !declared && m.Publisher == "":
			out = append(out, m.Name)
		}
	}
	return out
}

// recordedSchemas maps each message a host's record declares to the schema
// version it was rendered with, "" for a message without a pin.
func recordedSchemas(values map[string]any) map[string]string {
	stored := map[string]string{}
	list, _ := values["messages"].([]any)
	for _, msg := range list {
		if m, ok := msg.(map[string]any); ok {
			name, _ := m[template.KeyName].(string)
			schema, _ := m[template.KeySchema].(string)
			stored[name] = schema
		}
	}
	return stored
}

// assembledMessage is the assembled message by name.
func assembledMessage(messages []Message, name string) (Message, bool) {
	for _, m := range messages {
		if m.Name == name {
			return m, true
		}
	}
	return Message{}, false
}

// endpointChanged compares the gateway's separately stored endpoint declaration;
// the component entry contains its name, not its path.
func endpointChanged(values map[string]any, c Component) bool {
	if c.Endpoint == "" {
		return false
	}
	endpoints, _ := values["endpoints"].([]any)
	for _, raw := range endpoints {
		if endpoint, ok := raw.(map[string]any); ok && endpoint[template.KeyName] == c.Endpoint {
			return endpoint[template.KeyPath] != c.EndpointPath
		}
	}
	return true
}

// storedPubsub is the pub/sub the host's record declares its topics and
// messages on, or "" when it declares none. Every entry shares one: they were
// all assembled from scaffold records, which never name their own.
func storedPubsub(values map[string]any) string {
	for _, section := range []string{"topics", "messages"} {
		entries, _ := values[section].([]any)
		for _, e := range entries {
			if m, ok := e.(map[string]any); ok {
				if pubsub, _ := m[template.KeyPubsub].(string); pubsub != "" {
					return pubsub
				}
			}
		}
	}
	return ""
}

// assembleCandidates is Assemble without the zero-component refusal: an
// update against a workspace whose only scaffolds are already declared is
// a no-op, not an error.
func assembleCandidates(entries []template.ScaffoldEntry, pins *contracts.Lock, warnf func(format string, args ...any)) (*Model, error) {
	model, err := assemble(entries, pins, warnf)
	if errors.Is(err, ErrNoComponents) {
		return &Model{}, nil
	}
	return model, err
}

// wiringKeys are the component entry keys ComponentEntry owns. A refresh
// replaces exactly these, so keys recorded by hand survive it, and a key the
// scaffold no longer implies (a filter-free loader's old routes) goes.
var wiringKeys = []string{
	template.KeyAppID, "kind", template.KeyTopic, template.KeyPublishes, template.KeyAlsoPublishes, template.KeySubscribes,
	template.KeyRoutes, template.KeyDefault, template.KeyPort, template.KeyFromPort, template.KeyToPort,
	template.KeyEndpoint,
}

// refreshedEntry is a stored component entry with its wiring rewritten from
// the component's scaffold. The fresh entry is JSON round-tripped so it
// compares equal to a stored entry that says the same thing.
func refreshedEntry(stored map[string]any, c Component) map[string]any {
	entry := make(map[string]any, len(stored))
	for k, v := range stored {
		entry[k] = v
	}
	for _, k := range wiringKeys {
		delete(entry, k)
	}
	var fresh map[string]any
	data, _ := json.Marshal(ComponentEntry(c))
	_ = json.Unmarshal(data, &fresh)
	for k, v := range fresh {
		entry[k] = v
	}
	return entry
}

// mergedComponentEntries rewrites each refreshed component's stored entry
// and appends each orphan's payload entry. Other stored entries pass through
// untouched — that is what makes a vanished scaffold unable to remove its
// component. Entries come from ComponentEntry, the same builder the sys
// create payload uses, so the stored shape and the payload shape can never
// drift apart.
func mergedComponentEntries(plan *updatePlan) ([]any, error) {
	stored, _ := plan.baseline["components"].([]any)
	byID := make(map[string]Component, len(plan.refreshed))
	for _, c := range plan.refreshed {
		byID[c.AppID] = c
	}
	merged := make([]any, 0, len(stored)+len(plan.orphans))
	for _, e := range stored {
		m, _ := e.(map[string]any)
		appID, _ := m[template.KeyAppID].(string)
		if c, ok := byID[appID]; ok {
			merged = append(merged, refreshedEntry(m, c))
			continue
		}
		merged = append(merged, e)
	}
	for _, c := range plan.orphans {
		merged = append(merged, ComponentEntry(c))
	}
	return merged, nil
}

// mergeWiring folds the orphans' and refreshed components' topics, ports,
// endpoints and messages into the record's stored lists, deduplicating by
// (pubsub, name), name, name and message name respectively. Refreshed endpoints
// take their scaffold's path; unrelated entries and hand-recorded metadata
// survive. Component payloads resolve wiring against these lists, so new
// names must be added before the template renders.
func mergeWiring(plan *updatePlan, merged map[string]any) error {
	recordPath := filepath.Join(plan.hostDir, filepath.FromSlash(template.ScaffoldRelPath))

	type topicKey struct{ pubsub, name string }
	seenTopics := map[topicKey]bool{}
	storedTopics, _ := plan.baseline["topics"].([]any)
	topics := make([]any, 0, len(storedTopics))
	for _, t := range storedTopics {
		m, ok := t.(map[string]any)
		if !ok {
			return fmt.Errorf("%s: values.topics entry has type %T, expected object", recordPath, t)
		}
		pubsub, _ := m[template.KeyPubsub].(string)
		name, _ := m[template.KeyName].(string)
		seenTopics[topicKey{pubsub, name}] = true
		topics = append(topics, t)
	}

	seenPorts := map[string]int{}
	storedPorts, _ := plan.baseline["ports"].([]any)
	ports := make([]any, 0, len(storedPorts))
	for _, p := range storedPorts {
		m, ok := p.(map[string]any)
		if !ok {
			return fmt.Errorf("%s: values.ports entry has type %T, expected object", recordPath, p)
		}
		name, _ := m[template.KeyName].(string)
		seenPorts[name] = len(ports)
		ports = append(ports, p)
	}

	seenEndpoints := map[string]int{}
	storedEndpoints, _ := plan.baseline["endpoints"].([]any)
	endpoints := make([]any, 0, len(storedEndpoints))
	for _, p := range storedEndpoints {
		m, ok := p.(map[string]any)
		if !ok {
			return fmt.Errorf("%s: values.endpoints entry has type %T, expected object", recordPath, p)
		}
		name, _ := m[template.KeyName].(string)
		seenEndpoints[name] = len(endpoints)
		endpoints = append(endpoints, p)
	}

	seenMessages := map[string]bool{}
	storedMessages, _ := plan.baseline["messages"].([]any)
	messages := make([]any, 0, len(storedMessages))
	for _, msg := range storedMessages {
		m, ok := msg.(map[string]any)
		if !ok {
			return fmt.Errorf("%s: values.messages entry has type %T, expected object", recordPath, msg)
		}
		name, _ := m[template.KeyName].(string)
		seenMessages[name] = true
		// The pin is the system's: a declared message takes the one it holds now.
		if a, ok := assembledMessage(plan.messages, name); ok && a.Schema != "" && m[template.KeySchema] != a.Schema {
			m = maps.Clone(m)
			m[template.KeySchema] = a.Schema
			msg = m
		}
		messages = append(messages, msg)
	}

	// Each orphan or refreshed component contributes the wiring its scaffold
	// record declared;
	// Assemble already deduplicated and cross-checked these against every
	// other scanned scaffold. The map literals are the stored shape the
	// system-host template ranges over, and they must stay the shape
	// internal/system/payload.go builds for sys create — one payload,
	// two writers, one vocabulary.
	//
	// Repinning a host to an older template release re-renders these
	// values through a template that may predate the messages section or
	// its keys; the section's own comment in payload.go covers the
	// predates-the-section case (the key is ignored), and a release that
	// reads messages but not these keys renders without them. Template
	// releases and CLI vocabulary move together — a repin across a
	// vocabulary gap is a user-driven override, not a CLI decision.
	for _, c := range append(append([]Component{}, plan.orphans...), plan.refreshed...) {
		if c.Topic != nil {
			key := topicKey{c.Topic.Pubsub, c.Topic.Name}
			if !seenTopics[key] {
				seenTopics[key] = true
				topics = append(topics, map[string]any{
					template.KeyPubsub:   c.Topic.Pubsub,
					template.KeyName:     c.Topic.Name,
					template.KeyContract: c.topicContract,
				})
			}
		}
		for _, p := range c.Ports {
			port := Port{Name: p, Kind: c.PortKinds[p]}
			// A refreshed scaffold's port takes its kind, as its endpoint
			// takes its path; the baseline keeps describing the last render.
			if index, found := seenPorts[p]; found {
				ports[index] = PortEntry(port)
			} else {
				seenPorts[p] = len(ports)
				ports = append(ports, PortEntry(port))
			}
		}
		if c.Endpoint != "" {
			if index, found := seenEndpoints[c.Endpoint]; found {
				// Clone so the baseline still describes the last successful render.
				endpoint := maps.Clone(endpoints[index].(map[string]any))
				endpoint[template.KeyPath] = c.EndpointPath
				endpoints[index] = endpoint
			} else {
				seenEndpoints[c.Endpoint] = len(endpoints)
				endpoints = append(endpoints, map[string]any{template.KeyName: c.Endpoint, template.KeyPath: c.EndpointPath})
			}
		}
		for _, published := range c.Published() {
			if seenMessages[published.Name] {
				continue
			}
			seenMessages[published.Name] = true
			msg, ok := assembledMessage(plan.messages, published.Name)
			if !ok {
				msg = Message{Name: published.Name, Type: published.Name, Contract: published.Contract, Publisher: c.AppID}
				if c.Topic != nil {
					msg.Pubsub, msg.Topic = c.Topic.Pubsub, c.Topic.Name
				}
			}
			messages = append(messages, MessageEntry(msg))
		}
	}
	// A pinned subscription is another system's message: the host declares
	// it so its loaders can subscribe, with the version the system pins.
	for _, name := range plan.repinned {
		if seenMessages[name] {
			continue
		}
		if msg, ok := assembledMessage(plan.messages, name); ok {
			seenMessages[name] = true
			messages = append(messages, MessageEntry(msg))
		}
	}

	merged["topics"] = topics
	merged["ports"] = ports
	merged["endpoints"] = endpoints
	merged["messages"] = messages
	return nil
}

// conflictPaths lists the files the update refused to overwrite.
func conflictPaths(outcomes []template.FileOutcome) []string {
	var conflicts []string
	for _, o := range outcomes {
		if o.Outcome == template.OutcomeConflict {
			conflicts = append(conflicts, o.Path)
		}
	}
	return conflicts
}

// warnTopologyDrift runs the advisory check of the host's graph output: it
// should name every component the update declares, and declare each
// message with the schema version the system pins. Every failure mode — no
// dotnet, a broken build, a disagreeing graph — is a stderr warning; the
// update itself already succeeded.
func warnTopologyDrift(ctx context.Context, opts UpdateOptions, plan *updatePlan, mergedComponents []any) {
	t, err := topology.RunGraph(ctx, plan.hostDir)
	if err != nil {
		fmt.Fprintf(opts.Stderr, "warning: topology check skipped: %v\n", err)
		return
	}
	for _, d := range pinDrift(t.Messages(), plan.pins) {
		fmt.Fprintf(opts.Stderr, "warning: topology check: %s\n", d)
	}
	graphed := map[string]bool{}
	for _, c := range t.Components {
		graphed[c.Name] = true
	}
	var missing []string
	for _, c := range mergedComponents {
		m := c.(map[string]any)
		appID, _ := m[template.KeyAppID].(string)
		if !graphed[appID] {
			missing = append(missing, appID)
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		fmt.Fprintf(opts.Stderr, "warning: topology check: host graph does not declare %s — rebuild or check the rendered definitions\n", strings.Join(missing, ", "))
	}
}

func maybeWriteUpdateResult(opts UpdateOptions, plan *updatePlan, added, refreshed []string, outcomes []template.FileOutcome, prep *template.PreparedCreate) error {
	if opts.OutputJSON == "" {
		return nil
	}
	absHost, err := filepath.Abs(plan.hostDir)
	if err != nil {
		absHost = plan.hostDir
	}
	// System reads soft: writing the JSON result must never fail the
	// command — by the time it runs, the host record is already rewritten.
	systemName, _ := template.SoftValue(prep.Values, template.KeyName)
	result := UpdateResult{
		HostDir:   absHost,
		System:    systemName,
		Added:     added,
		Refreshed: refreshed,
		Kept:      plan.kept,
		Pinned:    plan.repinned,
		Files:     outcomes,
		DryRun:    opts.DryRun,
		Template:  prep.Template,
		Owner:     prep.Owner,
		Repo:      prep.Repo,
		Version:   prep.Version,
	}
	data, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		return fmt.Errorf("write --output: %w", err)
	}
	data = append(data, '\n')
	if opts.OutputJSON == "-" {
		if _, err := opts.Stdout.Write(data); err != nil {
			return fmt.Errorf("write --output: %w", err)
		}
		return nil
	}
	if err := os.WriteFile(opts.OutputJSON, data, 0o644); err != nil {
		return fmt.Errorf("write --output: %w", err)
	}
	return nil
}

// orDefault picks the first non-empty string: an explicit flag over the
// record's pin.
func orDefault(flag, recorded string) string {
	if flag != "" {
		return flag
	}
	return recorded
}

// pinDrift compares the pins a host's graph declares with the lock, the one
// place a system's pins are decided (ADR 0017 of the topology library): a
// pinned message declared without its pin or with another version, and a
// pin the system does not hold. A pin no declared message uses is not
// drift; the lock may pin ahead of the components.
func pinDrift(declared []topology.Message, pins *contracts.Lock) []string {
	var out []string
	for _, m := range declared {
		var pin contracts.Entry
		pinned := false
		if pins != nil {
			pin, pinned = pins.Entry(m.Name)
		}
		switch {
		case !pinned && m.Schema != "":
			out = append(out, fmt.Sprintf("host declares %s @ %s, which contracts.lock.json does not pin", m.Name, m.Schema))
		case pinned && m.Schema == "":
			out = append(out, fmt.Sprintf("host declares %s without its pin; the system pins %s in contracts.lock.json", m.Name, pin.SchemaVersion))
		case pinned && m.Schema != pin.SchemaVersion:
			out = append(out, fmt.Sprintf("host declares %s @ %s; the system pins %s in contracts.lock.json", m.Name, m.Schema, pin.SchemaVersion))
		}
	}
	return out
}
