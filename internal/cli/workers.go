package cli

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
)

const workersHelp = `Usage: krun workers COMMAND [--org ID] [--workspace ID]
  krun workers create --workspace ID --name NAME (find IDs with krun workspace list)
  list, create, get, delete           Manage Worker resources (names are immutable)
  environments                      Manage production and preview environments
  previews-base                     Configure defaults for new previews
  configurations                    Save and deploy environment configuration snapshots
  preflight --build ID [--env NAME]  Check Wrangler binding names against the target environment
  script-settings get|patch NAME    Read or change tags and log sampling (--file JSON)
  site-bar get|enable|disable       Manage the Worker site bar across all environments
  domains                           Inspect and update routing domains
  custom-domains                    Bind or unbind a Worker custom domain
  hostnames                         Manage application domain routes
  network                           List and select network profiles
  repository                        Manage Git repository access and bindings
  metrics                           Get the Worker metrics dashboard URL
  logs                              Get the Worker logs dashboard URL
  log-entries                       Query recent Worker runtime logs
`

func (c *Client) workers(ctx context.Context, args []string) error {
	if len(args) == 0 || args[0] == "--help" {
		_, err := fmt.Fprint(c.Out, workersHelp)
		return err
	}
	action, rest := args[0], args[1:]
	switch action {
	case "list", "create", "get", "delete":
		return c.workerResource(ctx, action, rest)
	case "environments", "previews-base":
		return c.environments(ctx, action, rest)
	case "configurations":
		return c.configurations(ctx, rest)
	case "custom-domains":
		return c.workerCustomDomains(ctx, rest)
	case "hostnames":
		return c.managedHostnames(ctx, rest)
	case "preflight":
		f := flags("workers preflight", c.Err)
		target := c.workerFlags(f)
		build := f.String("build", "", "Successful build ID")
		env := f.String("env", "", "Target environment (defaults to build environment)")
		base, err := target.path(f, rest)
		if err != nil {
			return err
		}
		if *build == "" {
			return errors.New("--build is required")
		}
		var result struct {
			Ready  bool                `json:"ready"`
			Checks []map[string]string `json:"checks"`
		}
		if err = c.request(ctx, "GET", base+"/builds/"+url.PathEscape(*build)+"/preflight?environment="+url.QueryEscape(*env), nil, &result, false); err != nil {
			return err
		}
		if err = c.outputJSON(result); err != nil {
			return err
		}
		if !result.Ready {
			return errors.New("Wrangler preflight failed")
		}
		return nil
	case "script-settings":
		return c.scriptSettings(ctx, rest)
	case "site-bar":
		return c.workerSiteBar(ctx, rest)
	case "domains", "network":
		return c.routing(ctx, action, rest)
	case "repository":
		return c.repository(ctx, rest)
	case "log-entries":
		return c.workerLogEntries(ctx, rest)
	case "metrics", "logs":
		f := flags("workers "+action, c.Err)
		target := c.workerFlags(f)
		base, err := target.path(f, rest)
		if err != nil {
			return err
		}
		return c.call(ctx, "GET", base+"/"+action, nil)
	default:
		return fmt.Errorf("unknown workers command %q; use krun workers --help", action)
	}
}

func (c *Client) workerLogEntries(ctx context.Context, args []string) error {
	f := flags("workers log-entries", c.Err)
	target := c.workerFlags(f)
	env := f.String("env", "production", "Worker environment")
	environment := f.String("environment", "", "Alias for --env")
	minutes := f.Int("minutes", 60, "Look back this many minutes (1–1440)")
	limit := f.Int("limit", 100, "Maximum number of log entries (1–200)")
	level := f.String("level", "", "Log level: debug, log, info, warn, error")
	base, err := target.path(f, args)
	if err != nil {
		return err
	}
	selectedEnv := *env
	if flagSet(f, "environment") {
		if flagSet(f, "env") && *env != *environment {
			return errors.New("--env and --environment cannot disagree")
		}
		selectedEnv = *environment
	}
	if selectedEnv == "" {
		return errors.New("--env is required")
	}
	if *minutes < 1 || *minutes > 1440 || *limit < 1 || *limit > 200 {
		return errors.New("--minutes must be 1–1440 and --limit must be 1–200")
	}
	now := time.Now().UTC()
	query := url.Values{
		"from":  {now.Add(-time.Duration(*minutes) * time.Minute).Format(time.RFC3339Nano)},
		"to":    {now.Format(time.RFC3339Nano)},
		"limit": {fmt.Sprint(*limit)},
	}
	if *level != "" {
		query.Set("level", *level)
	}
	path := base + "/environments/" + url.PathEscape(selectedEnv) + "/log-entries?" + query.Encode()
	return c.call(ctx, "GET", path, nil)
}

func (c *Client) workerResource(ctx context.Context, action string, args []string) error {
	f := flags("workers "+action, c.Err)
	var id, workerFlag, name, after, search string
	target := workerScope{resourceScope: c.resourceFlags(f), worker: &id}
	if action == "get" || action == "delete" {
		f.StringVar(&id, "id", "", "Worker ID, locator or full resource path")
		f.StringVar(&workerFlag, "worker", "", "Alias for --id")
	}
	var limit int
	switch action {
	case "list":
		f.IntVar(&limit, "limit", 100, "Page size (1–200)")
		f.StringVar(&after, "after", "", "Pagination token from next_after")
		f.StringVar(&search, "search", "", "Search by Worker name or ID")
	case "create":
		f.StringVar(&name, "name", "", "Globally unique lowercase Worker name (immutable DNS label)")
	}
	if err := parseFlags(f, args); err != nil {
		return err
	}
	if action == "get" || action == "delete" {
		if id != "" && workerFlag != "" && id != workerFlag {
			return errors.New("conflicting --id and --worker values")
		}
		if id == "" {
			id = workerFlag
		}
	}
	base, err := target.collectionPath(f)
	if err != nil {
		return err
	}
	switch action {
	case "list":
		if limit < 1 || limit > 200 {
			return errors.New("--limit must be between 1 and 200")
		}
		query := url.Values{"limit": {fmt.Sprint(limit)}}
		if after != "" {
			query.Set("after", after)
		}
		if search != "" {
			query.Set("q", search)
		}
		return c.call(ctx, "GET", base+"?"+query.Encode(), nil)
	case "create":
		if *target.workspace == "" {
			return errors.New("--workspace is required to create a Worker. Run krun workspace list to find its ID")
		}
		if err := requireID(name, "name"); err != nil {
			return err
		}
		return c.call(ctx, "POST", base, map[string]string{"name": name})
	}
	if err := requireID(id, "id"); err != nil {
		return err
	}
	path := base + "/" + url.PathEscape(id)
	switch action {
	case "delete":
		account, err := c.resourceAccount(ctx, target.resourceScope)
		if err != nil {
			return err
		}
		return c.cloudflareCall(ctx, "DELETE", cloudflareWorker(account, id), nil)
	default:
		return c.call(ctx, "GET", path, nil)
	}
}

func (c *Client) routing(ctx context.Context, group string, args []string) error {
	if len(args) == 0 || args[0] == "--help" {
		if group == "network" {
			_, err := fmt.Fprintln(c.Out, "Usage: krun workers network list|set [options]")
			return err
		}
		_, err := fmt.Fprintln(c.Out, "Usage: krun workers domains list|get|set [options]")
		return err
	}
	action, args := args[0], args[1:]
	f := flags("workers "+group+" "+action, c.Err)
	if action == "list" {
		scope := c.resourceFlags(f)
		if err := parseFlags(f, args); err != nil {
			return err
		}
		base, err := scope.base()
		if err != nil {
			return err
		}
		path := "/workers/domains"
		if group == "network" {
			path = "/workers/network-profiles"
		}
		return c.call(ctx, "GET", base+path, nil)
	}

	target := c.workerFlags(f)
	var selected *string
	var revision *int
	if action == "set" {
		revision = revisionFlag(f, "Expected routing revision")
		if group == "network" {
			selected = f.String("network-profile", "", "Network profile ID")
		} else {
			selected = f.String("domains", "", "Comma-separated domain IDs (replaces the selection)")
		}
	} else if group != "domains" || action != "get" {
		return fmt.Errorf("unknown %s command %q", group, action)
	}
	base, err := target.path(f, args)
	if err != nil {
		return err
	}
	path := base + "/domains"
	if action == "get" {
		return c.call(ctx, "GET", path, nil)
	}
	if *selected == "" {
		return errors.New("select a network profile or at least one domain")
	}
	expected := *revision
	if expected < 0 {
		var current struct {
			Revision int `json:"revision"`
		}
		if err := c.request(ctx, "GET", path, nil, &current, false); err != nil {
			return err
		}
		expected = current.Revision
	}
	input := map[string]any{"expected_revision": expected}
	if group == "network" {
		path = base + "/network-profile"
		input["network_profile"] = *selected
	} else {
		input["domains"] = strings.Split(*selected, ",")
	}
	return c.call(ctx, "PUT", path, input)
}

func (c *Client) workerSiteBar(ctx context.Context, args []string) error {
	if len(args) == 0 || args[0] == "--help" {
		_, err := fmt.Fprintln(c.Out, "Usage: krun workers site-bar get|enable|disable --workspace ID --worker NAME [--revision N]")
		return err
	}
	action := args[0]
	if action != "get" && action != "enable" && action != "disable" {
		return fmt.Errorf("unknown site-bar command %q", action)
	}
	f := flags("workers site-bar "+action, c.Err)
	target := c.workerFlags(f)
	var revision *int
	if action != "get" {
		revision = revisionFlag(f, "Expected Worker routing revision")
	}
	base, err := target.path(f, args[1:])
	if err != nil {
		return err
	}
	path := base + "/site-bar"
	if action == "get" {
		return c.call(ctx, "GET", path, nil)
	}
	expected := *revision
	if expected < 0 {
		var current struct {
			Revision int `json:"revision"`
		}
		if err := c.request(ctx, "GET", path, nil, &current, false); err != nil {
			return err
		}
		expected = current.Revision
	}
	return c.call(ctx, "PUT", path, map[string]any{"enabled": action == "enable", "expected_revision": expected})
}

func (c *Client) scriptSettings(ctx context.Context, args []string) error {
	if len(args) == 0 || args[0] == "--help" {
		_, err := fmt.Fprintln(c.Out, "Usage: krun workers script-settings get|patch NAME --workspace ID [--file JSON]")
		return err
	}
	action := args[0]
	if action != "get" && action != "patch" {
		return errors.New("expected get or patch")
	}
	f := flags("workers script-settings "+action, c.Err)
	scope := c.resourceFlags(f)
	file := f.String("file", "", "Settings patch (JSON or YAML)")
	name, err := parseFlagsWithOperand(f, args[1:], "NAME")
	if err != nil {
		return err
	}
	account, err := c.resourceAccount(ctx, scope)
	if err != nil {
		return err
	}
	path := cloudflareAccount(account) + "/workers/scripts/" + url.PathEscape(name) + "/script-settings"
	if action == "get" {
		return c.cloudflareCall(ctx, "GET", path, nil)
	}
	if *file == "" {
		return errors.New("--file is required")
	}
	var body map[string]any
	if err := decodeInputFile(*file, &body); err != nil {
		return err
	}
	if body == nil {
		return errors.New("script settings must be an object")
	}
	return c.cloudflareCall(ctx, "PATCH", path, body)
}
