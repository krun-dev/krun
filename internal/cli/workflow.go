package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/krun-dev/krun/internal/domain"
	"github.com/krun-dev/krun/internal/securetoken"
	"github.com/spf13/pflag"
)

type resourceScope struct {
	org       *string
	workspace *string
}

func (c *Client) resourceFlags(f *pflag.FlagSet) resourceScope {
	return resourceScope{
		org:       c.orgFlag(f),
		workspace: f.String("workspace", "", "Workspace ID"),
	}
}

func (s resourceScope) base() (string, error) {
	base, err := organizationPath(*s.org)
	if err != nil || *s.workspace == "" {
		return base, err
	}
	if !organizationID.MatchString(*s.workspace) {
		return "", errors.New("invalid workspace ID")
	}
	return base + "/workspaces/" + url.PathEscape(*s.workspace), nil
}

func (c *Client) resourceAccount(ctx context.Context, s resourceScope) (string, error) {
	if *s.workspace == "" {
		return *s.org, nil
	}
	// Cloudflare routes omit the parent organization. Check it before writing.
	base, err := s.base()
	if err != nil {
		return "", err
	}
	if err := c.request(ctx, "GET", base, nil, nil, false); err != nil {
		return "", err
	}
	return *s.workspace, nil
}

type workerScope struct {
	resourceScope
	worker *string
}

func (c *Client) workerFlags(f *pflag.FlagSet) workerScope {
	return workerScope{
		resourceScope: c.resourceFlags(f),
		worker:        f.String("worker", "", "Worker ID, locator or full resource path"),
	}
}

type historyFlags struct {
	number, size                        int
	groupEnv, selected, artifact, state string
	limit                               int
	after, search                       string
}

func (page *historyFlags) register(f *pflag.FlagSet) {
	f.IntVar(&page.number, "page", 1, "Page number (1-based)")
	f.IntVar(&page.size, "per-page", 10, "Numbered page size (1–200)")
	f.IntVar(&page.limit, "limit", 100, "Page size (1–200)")
	f.StringVar(&page.after, "after", "", "Pagination token from next_after")
	f.StringVar(&page.search, "q", "", "Search history")
}

func (c *Client) listHistory(ctx context.Context, path string, f *pflag.FlagSet, page historyFlags) error {
	cursor := f.Changed("limit") || f.Changed("after") || f.Changed("q")
	if f.Changed("page") || f.Changed("per-page") || page.groupEnv != "" || page.selected != "" || page.artifact != "" || page.state != "" {
		if cursor {
			return errors.New("numbered pagination cannot be combined with --limit, --after or --q")
		}
		if page.number < 1 || page.number > 2147483647 || page.size < 1 || page.size > 200 {
			return errors.New("--page must be between 1 and 2147483647 and --per-page between 1 and 200")
		}
		values := url.Values{"page": {fmt.Sprint(page.number)}, "per_page": {fmt.Sprint(page.size)}}
		for key, value := range map[string]string{"environment": page.groupEnv, "selected": page.selected, "artifact_id": page.artifact, "state": page.state} {
			if value != "" {
				values.Set(key, value)
			}
		}
		return c.call(ctx, "GET", path+"?"+values.Encode(), nil)
	}
	if !cursor {
		return c.call(ctx, "GET", path, nil)
	}
	if page.limit < 1 || page.limit > 200 {
		return errors.New("--limit must be between 1 and 200")
	}
	query := url.Values{"limit": {fmt.Sprint(page.limit)}}
	if page.after != "" {
		query.Set("after", page.after)
	}
	if page.search != "" {
		query.Set("q", page.search)
	}
	return c.call(ctx, "GET", path+"?"+query.Encode(), nil)
}

func parseFlags(f *pflag.FlagSet, args []string) error {
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 {
		return errors.New("unexpected positional arguments")
	}
	return nil
}

func parseFlagsWithOperand(f *pflag.FlagSet, args []string, name string) (string, error) {
	if err := f.Parse(args); err != nil {
		return "", err
	}
	if f.NArg() == 0 {
		return "", fmt.Errorf("%s is required", name)
	}
	if f.NArg() > 1 {
		return "", errors.New("unexpected positional arguments")
	}
	return f.Arg(0), nil
}

func parseFlagsWithOptionalOperand(f *pflag.FlagSet, args []string) (string, error) {
	if err := f.Parse(args); err != nil {
		return "", err
	}
	if f.NArg() > 1 {
		return "", errors.New("unexpected positional arguments")
	}
	if f.NArg() == 1 {
		return f.Arg(0), nil
	}
	return "", nil
}

func cloudflareAccount(account string) string {
	return "/api/v1/cloudflare/client/v4/accounts/" + url.PathEscape(account)
}

func cloudflareWorker(account, worker string) string {
	return cloudflareAccount(account) + "/workers/workers/" + url.PathEscape(worker)
}

func (c *Client) cloudflareCall(ctx context.Context, method, path string, input any) error {
	var out struct {
		Success bool            `json:"success"`
		Result  json.RawMessage `json:"result"`
	}
	if err := c.request(ctx, method, path, input, &out, false); err != nil {
		return err
	}
	if !out.Success {
		return errors.New("invalid Cloudflare response")
	}
	if method == "DELETE" {
		return nil
	}
	return c.outputJSON(out.Result)
}

func organizationPath(org string) (string, error) {
	if org == "" {
		return "", errors.New("specify --org or set a default with krun config set org")
	}
	return "/api/v1/orgs/" + url.PathEscape(org), nil
}

func (s workerScope) path(f *pflag.FlagSet, args []string) (string, error) {
	if err := parseFlags(f, args); err != nil {
		return "", err
	}
	return s.resolvedPath(f)
}

func (s workerScope) pathWithOperand(f *pflag.FlagSet, args []string, name string) (string, string, error) {
	value, err := parseFlagsWithOperand(f, args, name)
	if err != nil {
		return "", "", err
	}
	base, err := s.resolvedPath(f)
	return base, value, err
}

func (s workerScope) resolvedPath(f *pflag.FlagSet) (string, error) {
	base, err := s.collectionPath(f)
	if err != nil {
		return "", err
	}
	if *s.worker == "" {
		return "", errors.New("--worker is required")
	}
	return base + "/" + url.PathEscape(*s.worker), nil
}

func (s workerScope) buildLogsCommand(id string) string {
	parts := []string{"krun", "build", "logs"}
	if s.org != nil && *s.org != "" {
		parts = append(parts, "--org", *s.org)
	}
	if s.workspace != nil && *s.workspace != "" {
		parts = append(parts, "--workspace", *s.workspace)
	}
	if s.worker != nil && *s.worker != "" {
		parts = append(parts, "--worker", *s.worker)
	}
	parts = append(parts, "--build", id)
	return strings.Join(parts, " ")
}

func (s workerScope) collectionPath(f *pflag.FlagSet) (string, error) {
	if err := resolveScopedPath(f, "workers", s.org, s.workspace, s.worker); err != nil {
		return "", err
	}
	base, err := s.base()
	if err != nil {
		return "", err
	}
	return base + "/workers", nil
}

func resolveResourcePath(f *pflag.FlagSet, collection string, org, resource *string) error {
	return resolveScopedPath(f, collection, org, nil, resource)
}

func resolveScopedPath(f *pflag.FlagSet, collection string, org, workspace, resource *string) error {
	if !strings.Contains(*resource, "/") {
		return nil
	}
	parts := strings.Split(*resource, "/")
	parent := parts[0]
	resourceParts := parts[1:]
	if workspace != nil && len(parts) == 5 && parts[1] == "workspaces" && parts[2] != "" {
		if flagSet(f, "workspace") && *workspace != parts[2] {
			return errors.New("--workspace conflicts with the workspace in the resource path")
		}
		*workspace = parts[2]
		resourceParts = parts[3:]
	} else if workspace != nil && *workspace != "" && len(parts) == 3 {
		return errors.New("--workspace conflicts with an organization-level resource path")
	}
	if len(resourceParts) != 2 || parent == "" || resourceParts[0] != collection || resourceParts[1] == "" {
		return errors.New("invalid resource path")
	}
	if flagSet(f, "org") && *org != parent {
		return errors.New("--org conflicts with the organization in the resource path")
	}
	*org, *resource = parent, resourceParts[1]
	return nil
}

func environmentFlag(f *pflag.FlagSet) *string {
	return f.String("env", "", "Target environment name (required)")
}

func environmentPath(base, environment string) (string, error) {
	if environment == "" {
		return "", errors.New("--env is required")
	}
	return base + "/environments/" + url.PathEscape(environment), nil
}

func (c *Client) environment(ctx context.Context, base, name string) (domain.WorkerEnvironment, error) {
	var result struct {
		Items []domain.WorkerEnvironment `json:"items"`
	}
	if err := c.request(ctx, "GET", base+"/environments", nil, &result, false); err != nil {
		return domain.WorkerEnvironment{}, err
	}
	for _, env := range result.Items {
		if env.Name == name {
			return env, nil
		}
	}
	return domain.WorkerEnvironment{}, fmt.Errorf("environment %q is unavailable", name)
}

func idempotencyFlag(f *pflag.FlagSet) *string {
	return f.String("idempotency-key", "", "Reuse this key with identical inputs to retry submission")
}

func (c *Client) submissionKey(key string) string {
	if key == "" {
		key = securetoken.NewID("cli")
	}
	fmt.Fprintln(c.Err, "Idempotency key:", key)
	return key
}

func (c *Client) revision(ctx context.Context, base, env string, revision int, config bool) (int, error) {
	if revision >= 0 {
		return revision, nil
	}
	current, err := c.environment(ctx, base, env)
	if err != nil {
		return 0, err
	}
	if config {
		return current.ConfigRevision, nil
	}
	return current.Revision, nil
}

func revisionFlag(f *pflag.FlagSet, description string) *int {
	return f.Int("revision", -1, description+" (default: read the current revision)")
}

func requireID(id, name string) error {
	if id == "" {
		return fmt.Errorf("--%s is required", name)
	}
	return nil
}

func (c *Client) outputJSON(value any) error {
	encoder := json.NewEncoder(c.Out)
	encoder.SetIndent("", "  ")
	return encoder.Encode(value)
}

func (c *Client) waitFor(ctx context.Context, path, id string, timeout time.Duration, terminal func(string) (bool, bool)) error {
	raw, waitErr := c.waitForResult(ctx, path, id, timeout, terminal)
	if raw != nil {
		if err := c.outputJSON(raw); err != nil {
			return err
		}
	}
	return waitErr
}

func (c *Client) waitForResult(ctx context.Context, path, id string, timeout time.Duration, terminal func(string) (bool, bool)) (json.RawMessage, error) {
	if timeout <= 0 {
		return nil, errors.New("wait timeout must be positive")
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()

	var lastState string
	for {
		var raw json.RawMessage
		if err := c.request(ctx, "GET", path, nil, &raw, false); err != nil {
			return nil, fmt.Errorf("wait for %s: %w", id, err)
		}
		var result struct {
			State string `json:"state"`
			Error string `json:"error"`
		}
		if err := json.Unmarshal(raw, &result); err != nil {
			return nil, err
		}
		if result.State == "" {
			return nil, fmt.Errorf("wait for %s: missing state", id)
		}
		if result.State != lastState {
			fmt.Fprintf(c.Err, "%s: %s\n", id, result.State)
			lastState = result.State
		}
		done, success := terminal(result.State)
		if done {
			if success {
				return raw, nil
			}
			return raw, fmt.Errorf("%s ended in %s%s", id, result.State, stateDetail(result.Error))
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("wait for %s (last state %s): %w", id, lastState, ctx.Err())
		case <-ticker.C:
		}
	}
}

func stateDetail(detail string) string {
	if detail == "" {
		return ""
	}
	return ": " + strings.TrimSpace(detail)
}

func requireOperand(value, name string) error {
	if value == "" {
		return fmt.Errorf("%s is required before the options", name)
	}
	return nil
}
