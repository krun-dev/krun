package cli

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/krun-dev/krun/internal/securetoken"
)

const accessHelp = `Usage: krun access COMMAND [options]
  dev [--target URL] [--delivery headers|signed_jwt|none] [-- COMMAND ...]
  token --url https://HOST [--browser=false]  Print a personal application token (pass via cf-access-token header; requires local callback; use service-tokens in headless environments)

Environment administration: [--org ID] [--workspace ID] --worker ID --env NAME
  get                                      Show the current access policy
  set --file PATH                          Apply a policy using the current policy_version from get (server increments it and invalidates existing personal tokens)
  revoke [--reauthenticate]                Refresh or reauthenticate visitors
  service-tokens list                      Show service tokens without secrets
  service-tokens create --name NAME --ttl 24h   Print the secret once
  service-tokens revoke --client-id ID     Revoke a service token
`

func (c *Client) access(ctx context.Context, args []string, endpoint string) error {
	if len(args) == 0 || args[0] == "--help" {
		_, err := fmt.Fprint(c.Out, accessHelp)
		return err
	}
	action, args := args[0], args[1:]
	switch action {
	case "dev":
		return c.accessDev(ctx, args)
	case "token":
		return c.accessToken(ctx, args)
	case "service-tokens":
		if len(args) == 0 || args[0] == "--help" {
			_, err := fmt.Fprint(c.Out, accessHelp)
			return err
		}
		action += " " + args[0]
		args = args[1:]
	}
	if _, _, err := c.loadSession(endpoint, os.Getenv("KRUN_TOKEN")); err != nil {
		return err
	}
	f := flags("access "+action, c.Err)
	target := c.workerFlags(f)
	env := environmentFlag(f)
	var file, name, id string
	var ttl time.Duration
	var reauth bool
	switch action {
	case "get", "service-tokens list":
	case "set":
		f.StringVar(&file, "file", "", "Policy JSON or YAML file with policy_version")
	case "revoke":
		f.BoolVar(&reauth, "reauthenticate", false, "Require a fresh sign-in at the identity provider")
	case "service-tokens create":
		f.StringVar(&name, "name", "", "Service token name")
		f.DurationVar(&ttl, "ttl", 24*time.Hour, "Token lifetime")
	case "service-tokens revoke":
		f.StringVar(&id, "client-id", "", "Client ID to revoke")
	default:
		return fmt.Errorf("unknown access command %q; use krun access --help", action)
	}
	base, err := target.path(f, args)
	if err != nil {
		return err
	}
	path, err := environmentPath(base, *env)
	if err != nil {
		return err
	}
	path += "/access"
	switch action {
	case "get":
		return c.call(ctx, "GET", path, nil)
	case "set":
		var policy map[string]any
		if file == "" {
			return errors.New("--file is required")
		}
		if err := decodeInputFile(file, &policy); err != nil {
			return err
		}
		if policy["policy_version"] == nil || policy["mode"] == nil {
			return errors.New("policy_version and mode are required")
		}
		// Allow editing a saved GET response. Leave unknown keys for strict server validation.
		for _, key := range []string{
			"worker_id", "environment", "aud", "revoked_before_ms", "reauth_after_ms", "service_tokens",
			"enabled", "can_manage", "issuer", "jwks_url", "domains", "primary_domains", "fixed_domains",
			"available_providers", "available_rule_types",
			"rule_types", "max_rules_per_policy",
		} {
			delete(policy, key)
		}
		if err := c.call(ctx, "PUT", path, policy); err != nil {
			return err
		}
		fmt.Fprintln(c.Err, "Policy saved. Previous personal tokens for this environment expire when the policy takes effect. Run krun access token again for protected hosts.")
		return nil
	case "revoke":
		mode := "revoke"
		if reauth {
			mode = "reauthenticate"
		}
		return c.call(ctx, "POST", path+"/revoke", map[string]string{"mode": mode})
	case "service-tokens list":
		var result struct {
			Tokens []json.RawMessage `json:"service_tokens"`
		}
		if err := c.request(ctx, "GET", path, nil, &result, false); err != nil {
			return err
		}
		if result.Tokens == nil {
			result.Tokens = []json.RawMessage{}
		}
		return c.outputJSON(map[string]any{"items": result.Tokens})
	case "service-tokens create":
		if strings.TrimSpace(name) == "" || ttl < time.Second {
			return errors.New("--name and --ttl of at least one second are required")
		}
		return c.call(ctx, "POST", path+"/service-tokens", map[string]string{
			"name":       strings.TrimSpace(name),
			"expires_at": time.Now().UTC().Add(ttl).Format(time.RFC3339Nano),
		})
	default:
		if id == "" || id == "." || id == ".." || strings.Contains(id, "/") {
			return errors.New("a valid --client-id is required")
		}
		return c.call(ctx, "DELETE", path+"/service-tokens/"+url.PathEscape(id), nil)
	}
}

func (c *Client) accessToken(ctx context.Context, args []string) error {
	f := flags("access token", c.Err)
	origin := f.String("url", "", "Protected application HTTPS origin")
	browser := f.Bool("browser", true, "Open the application login in a browser")
	if err := parseFlags(f, args); err != nil {
		return err
	}
	if err := validateEndpoint(*origin); err != nil {
		return err
	}
	u, err := url.Parse(*origin)
	if err != nil || u.Hostname() == "" || u.RawPath != "" || u.ForceQuery || strings.ContainsAny(*origin, "\\#") {
		return errors.New("--url must be an HTTPS origin")
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer listener.Close()
	state := securetoken.Random()
	verifier := securetoken.Random()
	hash := sha256.Sum256([]byte(verifier))
	q := url.Values{
		"cli_callback":   {"http://" + listener.Addr().String() + "/callback"},
		"cli_state":      {state},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(hash[:])},
	}
	app := u.Scheme + "://" + u.Host
	target := app + "/cdn-cgi/access/login?" + q.Encode()
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	code, err := c.awaitBrowserCode(ctx, listener, "/callback", state, target, *browser)
	if err != nil {
		return err
	}
	// The application is a different trust domain. Never use or persist a console credential here.
	client := Client{Profile: Profile{Endpoint: app}, HTTP: c.apiHTTPClient(20*time.Second, "Access redirects refused")}
	var response struct {
		Token string `json:"token"`
	}
	input := map[string]string{"code": code, "code_verifier": verifier}
	if err := client.requestOnce(ctx, "POST", "/cdn-cgi/access/token", input, &response, true); err != nil {
		return err
	}
	if response.Token == "" || strings.ContainsAny(response.Token, " \t\r\n") {
		return errors.New("invalid application token")
	}
	fmt.Fprintf(c.Err, "Use with: curl -H \"cf-access-token: <token>\" %s/\n", app)
	_, err = fmt.Fprintln(c.Out, response.Token)
	return err
}
