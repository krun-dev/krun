package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/krun-dev/krun/internal/configfile"
	"github.com/spf13/pflag"
)

const defaultEndpoint = "http://127.0.0.1:8080"

type Profile struct {
	Endpoint     string    `json:"endpoint"`
	Organization string    `json:"org,omitempty"`
	Token        string    `json:"token"`
	RefreshToken string    `json:"refresh_token,omitempty"`
	Expires      time.Time `json:"expires_at,omitempty"`
}
type Client struct {
	Profile    Profile
	configPath string
	usedAPI    bool
	Path       string
	Out, Err   io.Writer
	In         io.Reader
	HTTP       *http.Client
}
type requestPayload struct {
	data           []byte
	contentType    string
	idempotencyKey string
	timeout        time.Duration
}

type responseError struct {
	Status        int
	Code, Message string
	RequestID     string
}

func (e *responseError) Error() string {
	message := e.Code + ": " + e.Message
	if e.RequestID != "" {
		message += " (request ID: " + e.RequestID + ")"
	}
	return message
}
func loopbackHost(host string) bool {
	return strings.EqualFold(host, "localhost") || net.ParseIP(host).IsLoopback()
}

func validateEndpoint(endpoint string) error {
	u, e := url.Parse(endpoint)
	if e != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != "" && u.Path != "/" {
		return errors.New("endpoint must be an HTTPS origin")
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && loopbackHost(u.Hostname())) {
		return errors.New("HTTPS required except loopback development")
	}
	return nil
}
func (c *Client) requestOnce(ctx context.Context, method, path string, input any, output any, anonymous bool, headers ...func(http.Header)) error {
	if e := validateEndpoint(c.Profile.Endpoint); e != nil {
		return e
	}
	if !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") {
		return errors.New("relative API path required")
	}
	payload := requestPayload{contentType: "application/json"}
	switch value := input.(type) {
	case requestPayload:
		payload = value
	case nil:
	default:
		raw, err := json.Marshal(input)
		if err != nil {
			return err
		}
		payload.data = raw
	}
	r, e := http.NewRequestWithContext(ctx, method, strings.TrimRight(c.Profile.Endpoint, "/")+path, bytes.NewReader(payload.data))
	if e != nil {
		return e
	}
	r.Header.Set("Content-Type", payload.contentType)
	if payload.idempotencyKey != "" {
		r.Header.Set("Idempotency-Key", payload.idempotencyKey)
	}
	r.Header.Set("Accept-Language", "en")
	if !anonymous && c.Profile.Token != "" {
		r.Header.Set("Authorization", "Bearer "+c.Profile.Token)
	}
	client := c.HTTP
	if client == nil {
		client = newRefuseRedirectClient(20*time.Second, "API redirects refused")
	}
	if payload.timeout > client.Timeout && client.Timeout > 0 {
		uploadClient := *client
		uploadClient.Timeout = payload.timeout
		client = &uploadClient
	}
	response, e := client.Do(r)
	if e != nil {
		return e
	}
	defer response.Body.Close()
	data, e := io.ReadAll(io.LimitReader(response.Body, 4<<20))
	if e != nil {
		return e
	}
	if response.StatusCode >= 300 {
		var envelope struct {
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
			Errors []struct {
				Code    int    `json:"code"`
				Message string `json:"message"`
			} `json:"errors"`
		}
		if json.Unmarshal(data, &envelope) != nil {
			return fmt.Errorf("API returned HTTP %d", response.StatusCode)
		}
		if len(envelope.Errors) > 0 && envelope.Error.Code == "" {
			envelope.Error.Code = fmt.Sprint(envelope.Errors[0].Code)
			envelope.Error.Message = envelope.Errors[0].Message
		}
		return &responseError{Status: response.StatusCode, Code: envelope.Error.Code, Message: envelope.Error.Message, RequestID: response.Header.Get("X-Request-ID")}
	}
	if len(headers) > 0 {
		headers[0](response.Header)
	}
	if output != nil && response.StatusCode != 204 {
		if err := json.Unmarshal(data, output); err != nil {
			return err
		}
	}
	c.usedAPI = true
	return nil
}
func (c *Client) save() error {
	dir := filepath.Dir(c.Path)
	if e := os.MkdirAll(dir, 0700); e != nil {
		return e
	}
	raw, e := configfile.Marshal(c.Path, c.Profile)
	if e != nil {
		return e
	}
	f, e := os.CreateTemp(dir, ".krun-*")
	if e != nil {
		return e
	}
	name := f.Name()
	defer os.Remove(name)
	if e = f.Chmod(0600); e == nil {
		_, e = f.Write(raw)
	}
	if e == nil {
		e = f.Sync()
	}
	closeErr := f.Close()
	if e != nil {
		return e
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(name, c.Path)
}
func (c *Client) call(ctx context.Context, method, path string, input any) error {
	var out json.RawMessage
	if e := c.request(ctx, method, path, input, &out, false); e != nil {
		return e
	}
	return c.outputJSON(out)
}
func defaultPath() string {
	root, e := os.UserConfigDir()
	if e != nil {
		root = "."
	}
	return filepath.Join(root, "krun", "config.yaml")
}
func Run(ctx context.Context, args []string, in io.Reader, out, errOut io.Writer) (result error) {
	defer func() {
		if errors.Is(result, pflag.ErrHelp) {
			result = nil
		}
	}()
	var profileSelection, configPath string
	var noUpdateCheck bool
	endpoint := os.Getenv("KRUN_ENDPOINT")
	filtered := []string{}
	leadingScope := []string{}
	for i := 0; i < len(args); i++ {
		if args[i] == "--" {
			filtered = append(filtered, args[i:]...)
			break
		}
		if args[i] == "--no-update-check" {
			noUpdateCheck = true
			continue
		}
		name, value, inline := strings.Cut(args[i], "=")
		if name == "--endpoint" || name == "--config" || name == "--profile" {
			if !inline {
				if i+1 >= len(args) {
					return fmt.Errorf("%s requires a value", name)
				}
				i++
				value = args[i]
			}
			if value == "" {
				return fmt.Errorf("%s requires a value", name)
			}
			switch name {
			case "--endpoint":
				endpoint = value
			case "--profile":
				profileSelection = value
			case "--config":
				configPath = value
			}
		} else if len(filtered) == 0 && (name == "--org" || name == "--workspace") {
			if !inline {
				if i+1 >= len(args) {
					return fmt.Errorf("%s requires a value", name)
				}
				i++
				value = args[i]
			}
			leadingScope = append(leadingScope, name, value)
		} else {
			filtered = append(filtered, args[i])
		}
	}
	if len(filtered) > 0 && filtered[0] == "--version" {
		if len(filtered) == 1 {
			_, err := fmt.Fprintln(out, "krun", Version)
			return err
		}
		if len(filtered) == 2 && filtered[1] == "--verbose" {
			_, err := fmt.Fprintf(out, "krun %s\nCommit: %s\nPublished: %s\n", Version, buildCommit, publishedAt)
			return err
		}
		return errors.New("use --version or --version --verbose")
	}
	if len(filtered) == 0 || filtered[0] == "--help" {
		fmt.Fprint(out, help)
		return nil
	}
	command := filtered[0]
	rest := filtered[1:]
	if len(leadingScope) > 0 {
		rest = append(rest, leadingScope...)
	}
	if configPath != "" && command != "deploy" {
		return errors.New("--config selects a Wrangler file for deploy --dry-run; use --profile to select CLI credentials")
	}
	path, e := profilePath(profileSelection)
	if e != nil {
		return e
	}
	c := &Client{Path: path, configPath: configPath, In: in, Out: out, Err: errOut}
	if !noUpdateCheck && command != "logout" && os.Getenv("CI") == "" &&
		terminalStream(in) && terminalStream(out) && terminalStream(errOut) {
		defer func() {
			if result == nil && c.usedAPI {
				if cacheDir, err := os.UserCacheDir(); err == nil {
					c.notifyCLIUpdate(ctx, cacheDir, time.Now())
				}
			}
		}()
	}
	if command == "access" {
		return c.access(ctx, rest, endpoint)
	}
	token := os.Getenv("KRUN_TOKEN")
	if command == "deploy" {
		return c.deploy(ctx, command, rest, func() error {
			_, _, err := c.loadSession(endpoint, token)
			return err
		})
	}
	profile, temporaryEndpoint, e := c.loadSession(endpoint, token)
	if e != nil {
		return e
	}
	switch command {
	case "config":
		return c.configure(rest, profile)
	case "upgrade":
		return c.upgrade(ctx, rest)
	case "login":
		return c.login(ctx, rest)
	case "whoami":
		if len(rest) != 0 {
			return errors.New("whoami does not accept arguments")
		}
		return c.call(ctx, "GET", "/api/auth/me", nil)
	case "logout":
		if len(rest) != 0 {
			return errors.New("logout does not accept arguments")
		}
		if temporaryEndpoint || token != "" {
			return errors.New("logout requires the saved profile; remove temporary endpoint and KRUN_TOKEN overrides")
		}
		if c.Profile.RefreshToken != "" {
			if e = c.oauthForm(ctx, "/revoke", url.Values{"client_id": {cliOAuthClient}, "token": {c.Profile.RefreshToken}}, nil); e != nil {
				return e
			}
		} else if c.Profile.Token != "" && !strings.HasPrefix(c.Profile.Token, "krun_key_") {
			if e = c.request(ctx, "POST", "/api/auth/logout", map[string]any{}, nil, false); e != nil {
				var apiErr *responseError
				if !errors.As(e, &apiErr) || apiErr.Status != 401 {
					return e
				}
			}
		}
		c.Profile.clearCredentials()
		if e = c.save(); e != nil {
			return e
		}
		fmt.Fprintln(out, "Logged out.")
		return nil
	case "workers":
		return c.workers(ctx, rest)
	case "domains":
		return c.managedHostnames(ctx, rest)
	case "r2":
		return c.r2(ctx, rest)
	case "hyperdrive":
		return c.hyperdrive(ctx, rest)
	case "rollback":
		return c.deploy(ctx, command, rest, nil)
	case "deployments":
		return c.deployments(ctx, rest)
	case "versions":
		return c.versions(ctx, rest)
	case "secret":
		return c.secret(ctx, rest)
	case "system":
		return c.system(ctx, rest)
	case "org":
		return c.organization(ctx, rest)
	case "users", "members", "groups", "roles", "keys", "models", "workspace", "workspace-workers", "personal-keys", "workspace-keys", "workspace-transfers", "directory-mappings":
		return c.manage(ctx, command, rest)
	case "build":
		return c.build(ctx, rest)
	case "check":
		f := flags("check", errOut)
		action := f.String("action", "", "Action")
		kind := f.String("kind", "", "Resource kind")
		id := f.String("id", "", "Resource ID")
		environment := f.String("env", "global", "Target environment")
		if e = f.Parse(rest); e != nil {
			return e
		}
		if *action == "" || *kind == "" || *id == "" {
			return errors.New("--action, --kind and --id required")
		}
		return c.call(ctx, "POST", "/api/v1/authz/check", map[string]string{"action": *action, "resource_kind": *kind, "resource_id": *id, "environment": *environment})
	case "platform":
		return c.platform(ctx, rest)
	case "audit":
		f := flags("audit", errOut)
		org := c.orgFlag(f)
		system := f.Bool("system", false, "Query system audit instead of organization audit")
		limit := f.Int("limit", 50, "Audit page size (1–500)")
		cursor := f.String("cursor", "", "Cursor returned by the previous audit page")
		filters := auditFlags(f)
		if e = f.Parse(rest); e != nil {
			return e
		}
		if *limit < 1 || *limit > 500 || f.NArg() != 0 {
			return errors.New("audit requires --limit between 1 and 500 and no positional arguments")
		}
		if flagSet(f, "org") {
			if *system {
				return errors.New("--system and --org cannot be combined")
			}
			if *org == "" {
				return errors.New("--org requires an organization ID")
			}
		}
		base := "/api/v1/system"
		if !*system && *org != "" {
			base = "/api/v1/orgs/" + url.PathEscape(*org)
		}
		query := url.Values{"limit": {strconv.Itoa(*limit)}}
		if *cursor != "" {
			query.Set("cursor", *cursor)
		}
		for key, v := range filters {
			if *v != "" {
				query.Set(key, *v)
			}
		}
		return c.call(ctx, "GET", base+"/audit?"+query.Encode(), nil)
	case "api":
		f := flags("api", errOut)
		method := f.String("method", "GET", "HTTP method")
		path := f.String("path", "", "Control API path")
		file := f.String("file", "", "YAML request file")
		if e = f.Parse(rest); e != nil {
			return e
		}
		if !strings.HasPrefix(*path, "/api/v1/") {
			return errors.New("--path must begin /api/v1/")
		}
		input, e := dataFile(*file)
		if e != nil {
			return e
		}
		return c.call(ctx, *method, *path, input)
	default:
		return fmt.Errorf("unknown command %q; use krun --help", command)
	}
}
func flags(name string, errOut io.Writer) *pflag.FlagSet {
	f := pflag.NewFlagSet(name, pflag.ContinueOnError)
	f.SetOutput(errOut)
	return f
}
func (c *Client) login(ctx context.Context, args []string) error {
	f := flags("login", c.Err)
	stdin := f.Bool("token-stdin", false, "Read API Key from stdin")
	browser := f.Bool("browser", true, "Open the sign-in page in a browser")
	device := f.Bool("device", false, "Use a device code instead of a loopback callback")
	port := f.Int("callback-port", 8976, "Loopback callback port; 0 chooses a free port")
	scope := f.String("scopes", "krun:control offline_access", "OAuth scopes")
	if e := f.Parse(args); e != nil {
		return e
	}
	if f.NArg() != 0 {
		return errors.New("login does not accept positional arguments")
	}
	callbackConfigured := false
	f.Visit(func(flag *pflag.Flag) {
		if flag.Name == "callback-port" {
			callbackConfigured = true
		}
	})
	if *device && (*stdin || callbackConfigured) {
		return errors.New("--device cannot be combined with --token-stdin or --callback-port")
	}

	if *stdin {
		raw, e := io.ReadAll(io.LimitReader(c.In, 4096))
		if e != nil {
			return e
		}
		token := strings.TrimSpace(string(raw))
		if !strings.HasPrefix(token, "krun_key_") {
			return errors.New("krun API Key required")
		}
		c.Profile.clearCredentials()
		c.Profile.Token = token
		var me any
		if e = c.request(ctx, "GET", "/api/auth/me", nil, &me, false); e != nil {
			return e
		}
		if e = c.save(); e != nil {
			return e
		}
		fmt.Fprintln(c.Out, "API Key saved.")
		return nil
	}
	requested := *scope
	if !strings.Contains(" "+requested+" ", " offline_access ") {
		requested += " offline_access"
	}
	if *device {
		return c.deviceLogin(ctx, *browser, requested)
	}
	return c.browserLogin(ctx, *browser, *port, requested)
}

func (c *Client) loadSession(endpoint, token string) (Profile, bool, error) {
	profile, err := loadProfile(c.Path)
	if err != nil {
		return profile, false, err
	}
	c.Profile = profile
	if c.Profile.Endpoint == "" {
		c.Profile.Endpoint = defaultEndpoint
	}
	temporaryEndpoint := endpoint != "" && strings.TrimRight(endpoint, "/") != strings.TrimRight(c.Profile.Endpoint, "/")
	if temporaryEndpoint {
		c.Profile.clearCredentials()
		c.Profile.Endpoint = endpoint
		c.Profile.Organization = ""
	}
	if token != "" {
		c.Profile.clearCredentials()
		c.Profile.Token = token
	}
	return profile, temporaryEndpoint, nil
}

func loadProfile(path string) (Profile, error) {
	var profile Profile
	if err := configfile.ValidatePath(path); err != nil {
		return profile, err
	}
	raw, err := os.ReadFile(path)

	if os.IsNotExist(err) {
		return profile, nil
	}
	if err != nil {
		return profile, err
	}
	if err := configfile.Decode(path, raw, &profile); err != nil {
		return profile, errors.New("invalid CLI config")
	}
	return profile, nil
}
func dataFile(path string) (any, error) {
	if path == "" {
		return nil, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var value any
	err = configfile.Decode(path, raw, &value)
	return value, err
}

const help = `krun — control-plane CLI

Workers
  krun workers --help
  krun workers create --org ID --workspace ID --name NAME
  krun domains --help
  krun build --help
  krun deploy [--org ID] [--workspace ID] --worker ID --env NAME [--build ID | --path DIR_OR_ZIP]
  krun deploy --dry-run [--config FILE] [--outdir DIR]
  krun versions deploy VERSION_ID[@PERCENTAGE%] [VERSION_ID[@PERCENTAGE%]] [--workspace ID] --worker ID --env NAME
  krun rollback VERSION_ID [--org ID] [--workspace ID] --worker ID --env NAME
  krun deployments --help
  krun versions --help
  krun secret --help
  krun access --help
  krun r2 --help
  krun hyperdrive --help

Account and configuration
  krun --version [--verbose]
  krun upgrade [--check]
  krun config --help
  krun login [--browser=false] [--device | --token-stdin] [--callback-port PORT]
  krun whoami | logout

Organizations and access
  krun org --help
  krun org invitations --help
  krun users search --query TEXT (--org ID [--workspace ID] [--invite] | --system)
    Find local IDs by LDAP account, name, verified email or ID. Use --invite for exact external accounts.
  krun members list | add | remove --org ID [--user ID]
  krun groups list | create | delete --org ID [--name NAME | --id ID]
  krun groups update --org ID --id ID --name NAME --revision N
  krun groups add-member | remove-member --org ID --group ID --user ID
  krun roles catalog
    Membership is separate from roles. Use members add to join an organization.
    organization_super_admin manages membership and grants, not account resources.
    all_workspaces_admin covers existing and future workspaces in one organization.
  krun roles list | grant | update | revoke --org ID [options]
    grant: --subject ID --subject-kind user|group --role ROLE
           [--scope-kind worker|model --scope-id ID --environments production]
           [--scope-kind workspace --scope-id WORKSPACE_ID --role ROLE [--zone-id ZONE_ID]]
    Workspace grants stack. Roles: workspace_admin (organization delegation only), developer, workers_read, workers_deploy, workers_admin,
    workers_platform_read, workers_platform_admin, r2_read, r2_admin, hyperdrive_read,
    hyperdrive_admin, domains_read, domains_admin, access_read, access_admin, models_read, models_admin
    update: same grant options + --id ID --revision N
    revoke: --id ID
    System groups/roles: replace --org ID with --system
  krun workspace list [--mine [--directory-org ORG_ID]]
    --mine lists accessible workspaces. Directory-only names do not grant access.
  krun workspace create | get | update | members | invitations | invite | accept | remove | block | unblock
  krun workspace permissions --org ID --workspace ID [--mine]
  krun workspace roles --org ID --workspace ID
  krun workspace grant --org ID --workspace ID --subject ID [--subject-kind user|group] --role ROLE [--zone-id ZONE_ID]
  krun workspace revoke --org ID --workspace ID --id ASSIGNMENT
  krun workspace-workers list | create | get | delete --org ID --workspace ID
  krun models list --org ID --workspace ID
  krun personal-keys list | create | get | update | rotate | revoke
  krun workspace-keys list | create | get | update | rotate | replace-policy | revoke --org ID --workspace ID
  krun workspace-transfers plan | get | approve | execute
  krun directory-mappings list | bind | batch
  krun keys list --org ID
  krun keys create --org ID --name NAME --policy FILE [--expires 24h|never]
  krun keys show | revoke --id ID
  krun keys update --id ID --name NAME --policy FILE --revision N
  krun models list | create | get | update | delete --org ID [options]
    Model catalog metadata only. Model execution is reserved.

Diagnostics
  krun system pool-manifests POOL_ID
  krun check --action ACTION --kind KIND --id ID [--env global]
  krun platform workers | buckets | api-keys [--q TEXT] [--limit N] [--after CURSOR]
  krun platform bucket-usage --org ID [--workspace ID] --id BUCKET_ID [--after CURSOR]
  krun platform overview | info | search | people | spaces | domains | hyperdrive | activity | instances | cleanup | risks | usage | providers | transfers [--q TEXT] [--status STATE] [--month YYYY-MM] [--limit N] [--after OFFSET] [--category build|release] [--from RFC3339]
  krun platform limits --org ID --file FILE | diagnose --file FILE | user --id ID --file FILE
  krun audit [--org ID | --system] [--limit 50] [--cursor CURSOR] [--actor ID] [--action NAME] [--resource ID] [--organization ID] [--request_id ID] [--decision allow|deny] [--from TIME] [--to TIME] [--sensitive true]
  krun api --method METHOD --path /api/v1/... [--file FILE]

Global options: --endpoint URL, --profile NAME|PATH, --no-update-check
Local dry-run option: --config WRANGLER_FILE
Organization commands use the profile default unless --org ID is specified.
Environment: KRUN_ENDPOINT, KRUN_TOKEN (for automation)
Browser-approved CLI sessions permit IAM administration; API Keys remain restricted.
`
