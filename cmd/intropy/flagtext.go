package main

// Shared flag descriptions. A flag that appears on more than one command
// uses the constant here rather than a hand-written string, so the help
// text cannot drift between commands. See AGENTS.md.
const (
	// flagUsageNoInput is deliberately one constant for every command: a flag
	// that means "fail rather than ask" must read identically everywhere.

	// flagUsageOutput is the --output description for commands whose plain
	// output is human-readable and whose json output goes to stdout.
	flagUsageOutput = "output format (plain, json)"

	// flagUsageOutputJSONOnly is the --output description for the two
	// scaffold commands (int create, sys create), whose only format is a
	// JSON result document.
	flagUsageOutputJSONOnly = "output format: 'json' writes the result document to stdout"

	// flagUsageEnv is the --env description for deploy subcommands that
	// take a single target environment.
	flagUsageEnv = "target environment (required)"

	flagUsageDomain = "disambiguate the component by domain"
	flagUsageSystem = "disambiguate the component by system"

	// Manifest generation and sys publish act on a whole system rather than
	// disambiguating one component, so these flags cannot use deploy's search
	// descriptions.
	flagUsageManifestCreateEnv = "target environment (default: every environment in deploy.yaml)"
	flagUsageManifestDomain    = "domain to place the system under (default: where it already is in the GitOps tree, else the workspace layout)"
	flagUsageManifestSystem    = "system to act on; selects the host when the workspace holds several"
	flagUsageGitopsRepo        = "GitOps repository URL (default: gitopsRepo from the active context or config, or INTROPY_GITOPS_REPO)"
	flagUsageArgocd            = "ArgoCD server address (default: argocdServer from the active context or config, ARGOCD_SERVER, or deploy.yaml)"
	flagUsageTemplateVer       = "template release tag (default: latest)"
	flagUsageNoInput           = "never prompt; fail if a required value is missing"
	flagUsageTemplateRepo      = "template library as owner/repo (default: templateRepo from the active context or config, or INTROPY_TEMPLATE_REPO)"
	flagUsageRegistryURL       = "xRegistry base URL (default: registryUrl from the active context or config, or INTROPY_REGISTRY_URL)"
	flagUsageRegistryPath      = "folder of the registry's content, the one holding registry.yaml (default: registryPath from the active context or config, or INTROPY_REGISTRY_PATH)"
	flagUsageReadRegistryPath  = "read the content in this folder instead of what the registry serves"
	flagUsageSchema            = "JSON Schema 2020-12 or XSD 1.0 file for the payload (required)"
	flagUsageAtriumURL         = "Atrium base URL (default: atriumUrl from the active context or config, or INTROPY_ATRIUM_URL)"
	flagUsageSubscribe         = "message this component subscribes to, as <message> or <message>@<version>"
	flagUsagePublishes         = "message this component publishes, as <message> or <message>@<version> (repeatable: the first types its pipeline, the others it also publishes on the same topic)"
	flagUsageBinding           = "local port fixture as <port>=<fixture> (repeatable)"
	flagUsageGitOpsBinding     = "GitOps port binding kind as <port>=<kind> (repeatable)"
	flagUsagePlan              = "render and diff the change without writing to git"
	flagUsageTimeout           = "how long to wait for ArgoCD to converge"

	// --no-wait sits on both sides of a manual-sync environment and means a
	// different wait on each: pin and promote skip the post-push wait, sync
	// returns once the sync is accepted rather than converged. Two constants
	// keep that difference deliberate rather than drift.
	flagUsageNoWaitPush = "push without waiting for ArgoCD to sync"
	flagUsageNoWaitSync = "return once the sync is accepted, without waiting for it to converge"
)
