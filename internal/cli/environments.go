package cli

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"slices"
	"strings"

	"github.com/krun-dev/krun/internal/configfile"
	"github.com/krun-dev/krun/internal/domain"
	"github.com/spf13/pflag"
)

type bindingsFlags struct {
	services   *string
	variables  *string
	buckets    *string
	hyperdrive *string
	metadata   *string
}

func workerBindingsFlags(f *pflag.FlagSet) bindingsFlags {
	return bindingsFlags{
		variables:  f.String("vars-file", "", "JSON or YAML variable map (replaces all variables)"),
		buckets:    f.String("r2-bindings-file", "", "JSON or YAML map of binding names to bucket names (replaces all R2 bindings)"),
		hyperdrive: f.String("hyperdrive-bindings-file", "", "JSON or YAML map of binding names to Hyperdrive configuration IDs (replaces all Hyperdrive bindings)"),
		metadata:   f.String("version-metadata", "", "Version metadata binding name (empty removes it)"),
	}
}

func flagSet(f *pflag.FlagSet, name string) bool {
	found := false
	f.Visit(func(option *pflag.Flag) {
		if option.Name == name {
			found = true
		}
	})
	return found
}

func decodeInputFile(path string, output any) error {
	raw, err := readInputFile(path, 1<<20)
	if err != nil {
		return err
	}
	if strings.EqualFold(filepath.Ext(path), ".json") {
		return configfile.DecodeJSON(raw, output)
	}
	return configfile.Decode(path, raw, output)
}

func (b bindingsFlags) input(f *pflag.FlagSet) (map[string]any, error) {
	input := map[string]any{}
	if *b.variables != "" {
		var value map[string]any
		if err := decodeInputFile(*b.variables, &value); err != nil {
			return nil, err
		}
		if value == nil {
			return nil, errors.New("--vars-file must contain an object")
		}
		input["variables"] = value
	}
	if *b.buckets != "" {
		var value map[string]string
		if err := decodeInputFile(*b.buckets, &value); err != nil {
			return nil, err
		}
		if value == nil {
			return nil, errors.New("--r2-bindings-file must contain an object")
		}
		input["r2_buckets"] = value
	}
	if flagSet(f, "hyperdrive-bindings-file") {
		var bindings map[string]string
		if err := decodeInputFile(*b.hyperdrive, &bindings); err != nil {
			return nil, fmt.Errorf("--hyperdrive-bindings-file: %w", err)
		}
		if bindings == nil {
			return nil, errors.New("--hyperdrive-bindings-file must contain an object")
		}
		for name, id := range bindings {
			if strings.TrimSpace(name) == "" || len(id) != 32 {
				return nil, errors.New("--hyperdrive-bindings-file requires binding names and 32-character Hyperdrive configuration IDs")
			}
		}
		input["hyperdrive_bindings"] = bindings
	}
	if flagSet(f, "service-bindings-file") {
		var bindings map[string]domain.WorkerServiceBinding
		if err := decodeInputFile(*b.services, &bindings); err != nil {
			return nil, err
		}
		if bindings == nil {
			return nil, errors.New("--service-bindings-file requires an object")
		}
		input["service_bindings"] = bindings
	}
	if flagSet(f, "version-metadata") {
		input["version_metadata"] = *b.metadata
	}
	return input, nil
}

func (c *Client) environments(ctx context.Context, group string, args []string) error {
	preview := group == "previews-base"
	if len(args) == 0 || args[0] == "--help" {
		if preview {
			_, err := fmt.Fprintln(c.Out, "Usage: krun workers previews-base get|update [options]")
			return err
		}
		_, err := fmt.Fprintln(c.Out, "Usage: krun workers environments list|get|history|create|update|delete [options]")
		return err
	}
	action, args := args[0], args[1:]
	if preview && action != "get" && action != "update" {
		return fmt.Errorf("unknown previews-base command %q", action)
	}
	f := flags("workers "+group+" "+action, c.Err)
	target := c.workerFlags(f)
	var env string
	if !preview && action != "list" {
		f.StringVar(&env, "env", "", "Environment name (required)")
	}
	var page historyFlags
	var ignoreBase, enabled bool
	var revision *int
	var bindings bindingsFlags
	switch action {
	case "create":
		f.BoolVar(&ignoreBase, "ignore-base", false, "Start without preview defaults")
	case "update":
		revision = revisionFlag(f, "Expected configuration revision")
		bindings = workerBindingsFlags(f)
		if !preview {
			bindings.services = f.String("service-bindings-file", "", "Replace all service bindings, including optional named HTTP entrypoints (JSON or YAML)")
			f.BoolVar(&enabled, "enabled", true, "Enable or disable the environment")
		}
	case "history":
		page.register(f)
	case "list", "get", "delete":
	default:
		return fmt.Errorf("unknown environments command %q", action)
	}
	base, err := target.path(f, args)
	if err != nil {
		return err
	}
	if action == "list" {
		return c.call(ctx, "GET", base+"/environments", nil)
	}
	path := base + "/previews-base"
	if !preview {
		path, err = environmentPath(base, env)
		if err != nil {
			return err
		}
	}
	switch action {
	case "history":
		return c.listHistory(ctx, path+"/history", f, page)
	case "get":
		if preview {
			return c.call(ctx, "GET", path, nil)
		}
		current, err := c.environment(ctx, base, env)
		if err != nil {
			return err
		}
		return c.outputJSON(current)
	case "create", "delete":
		account, err := c.resourceAccount(ctx, target.resourceScope)
		if err != nil {
			return err
		}
		previews := cloudflareWorker(account, *target.worker) + "/previews"
		if action == "delete" {
			return c.cloudflareCall(ctx, "DELETE", previews+"/"+url.PathEscape(env), nil)
		}
		if ignoreBase {
			previews += "?ignore_base_config=true"
		}
		return c.cloudflareCall(ctx, "POST", previews, map[string]string{"name": env})
	}

	input, err := bindings.input(f)
	if err != nil {
		return err
	}
	if flagSet(f, "enabled") {
		input["enabled"] = enabled
	}
	if len(input) == 0 {
		return errors.New("specify at least one configuration change")
	}
	expected := *revision
	var currentEnv *domain.WorkerEnvironment
	if expected < 0 || *bindings.buckets != "" || flagSet(f, "hyperdrive-bindings-file") || flagSet(f, "service-bindings-file") {
		if preview {
			var current domain.WorkerEnvironment
			if err := c.request(ctx, "GET", path, nil, &current, false); err != nil {
				return err
			}
			currentEnv = &current
		} else {
			current, err := c.environment(ctx, base, env)
			if err != nil {
				return err
			}
			currentEnv = &current
		}
		if expected < 0 {
			expected = currentEnv.ConfigRevision
		}
	}
	if currentEnv != nil {
		if nextR2, ok := input["r2_buckets"].(map[string]string); ok {
			if removed := removedBindingNames(currentEnv.R2Bindings, nextR2); len(removed) > 0 {
				fmt.Fprintf(c.Err, "Warning: --r2-bindings-file replaces all R2 bindings; removing existing binding(s): %s\n", strings.Join(removed, ", "))
			}
		}
		if next, ok := input["service_bindings"].(map[string]domain.WorkerServiceBinding); ok {
			if removed := removedBindingNames(currentEnv.ServiceBindings, next); len(removed) > 0 {
				fmt.Fprintf(c.Err, "Warning: --service-bindings-file replaces all service bindings; removing existing binding(s): %s\n", strings.Join(removed, ", "))
			}
		}
		if nextHD, ok := input["hyperdrive_bindings"].(map[string]string); ok {
			if removed := removedBindingNames(currentEnv.HyperdriveBindings, nextHD); len(removed) > 0 {
				fmt.Fprintf(c.Err, "Warning: --hyperdrive-bindings-file replaces all Hyperdrive bindings; removing existing binding(s): %s\n", strings.Join(removed, ", "))
			}
		}
	}
	input["expected_revision"] = expected
	return c.call(ctx, "PATCH", path, input)
}

func removedBindingNames[V, W any](current map[string]V, next map[string]W) []string {
	var removed []string
	for name := range current {
		if _, exists := next[name]; !exists {
			removed = append(removed, name)
		}
	}
	slices.Sort(removed)
	return removed
}

func (c *Client) configurations(ctx context.Context, args []string) error {
	if len(args) == 0 || args[0] == "--help" {
		_, err := fmt.Fprintln(c.Out, "Usage: krun workers configurations list|create|deploy [options]")
		return err
	}
	action, args := args[0], args[1:]
	f := flags("workers configurations "+action, c.Err)
	target := c.workerFlags(f)
	env := environmentFlag(f)
	var name, message, fromConfig, fromVersion, secretsFile string
	var configuration, build, version string
	var configRevision, deployRevision *int
	var key *string
	var page historyFlags
	var bindings bindingsFlags
	switch action {
	case "create":
		f.StringVar(&name, "name", "", "Configuration snapshot name")
		f.StringVar(&message, "message", "", "Configuration snapshot description")
		f.StringVar(&fromConfig, "from-configuration", "", "Copy this configuration")
		f.StringVar(&fromVersion, "from-version", "", "Copy the configuration of this Worker version")
		f.StringVar(&secretsFile, "secrets-file", "", "JSON or YAML map of Secret changes (null removes a name)")
		bindings = workerBindingsFlags(f)
	case "deploy":
		f.StringVar(&configuration, "configuration", "", "Configuration snapshot ID")
		f.StringVar(&build, "build", "", "Successful build ID to use")
		f.StringVar(&version, "code-version", "", "Version ID to take code from")
		deployRevision = revisionFlag(f, "Expected deployment revision")
	case "list":
		f.StringVar(&page.selected, "selected", "", "Locate the page containing this configuration ID")
		page.register(f)
	default:
		return fmt.Errorf("unknown configurations command %q", action)
	}
	if action != "list" {
		configRevision = f.Int("configuration-revision", -1, "Expected configuration revision (default: read it)")
		key = idempotencyFlag(f)
	}
	base, err := target.path(f, args)
	if err != nil {
		return err
	}
	scope, err := environmentPath(base, *env)
	if err != nil {
		return err
	}
	path := scope + "/configurations"
	if action == "list" {
		return c.listHistory(ctx, path, f, page)
	}
	var input map[string]any
	if action == "create" {
		if name == "" || (fromConfig != "" && fromVersion != "") {
			return errors.New("--name is required; choose at most one copy source")
		}
		input, err = bindings.input(f)
		if err != nil {
			return err
		}
		if secretsFile != "" {
			var secrets map[string]*string
			if err := decodeInputFile(secretsFile, &secrets); err != nil || secrets == nil {
				return errors.New("could not read Secret file as a JSON or YAML map")
			}
			input["secrets"] = secrets
		}
		input["name"] = name
		input["message"] = message
		input["source_configuration_id"] = fromConfig
		input["source_version_id"] = fromVersion
	} else {
		if configuration == "" || (build == "") == (version == "") {
			return errors.New("--configuration and exactly one of --build or --code-version are required")
		}
		input = map[string]any{"build_id": build, "code_version_id": version}
		path += "/" + url.PathEscape(configuration) + "/deployments"
	}
	expectedConfig, expectedDeploy, err := c.configurationRevisions(ctx, base, *env, *configRevision, deployRevision)
	if err != nil {
		return err
	}
	input["expected_configuration_revision"] = expectedConfig
	fmt.Fprintln(c.Err, "Configuration revision:", expectedConfig)
	if action == "deploy" {
		input["expected_revision"] = expectedDeploy
		fmt.Fprintln(c.Err, "Deployment revision:", expectedDeploy)
	}
	input["idempotency_key"] = c.submissionKey(*key)
	return c.call(ctx, "POST", path, input)
}

func (c *Client) configurationRevisions(ctx context.Context, base, env string, config int, deploy *int) (int, int, error) {
	deployment := 0
	if deploy != nil {
		deployment = *deploy
	}
	if config >= 0 && deployment >= 0 {
		return config, deployment, nil
	}
	current, err := c.environment(ctx, base, env)
	if err != nil {
		return 0, 0, err
	}
	if config < 0 {
		config = current.ConfigRevision
	}
	if deployment < 0 {
		deployment = current.Revision
	}
	return config, deployment, nil
}
