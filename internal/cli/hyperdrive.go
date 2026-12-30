package cli

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

const hyperdriveHelp = `Usage: krun hyperdrive COMMAND [--org ID] [--workspace ID]
  list                                    List Hyperdrive configurations
  get ID                                  Inspect a Hyperdrive configuration
  create NAME --connection-string DSN     Create a Hyperdrive configuration
  update ID [options]                     Update a Hyperdrive configuration
  delete ID                               Delete a Hyperdrive configuration
`

func (c *Client) hyperdrive(ctx context.Context, args []string) error {
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" {
		_, err := fmt.Fprint(c.Out, hyperdriveHelp)
		return err
	}
	action, rest := args[0], args[1:]
	f := flags("hyperdrive "+action, c.Err)
	scope := c.resourceFlags(f)

	var connStr, name, scheme, host, database, user, password string
	var port int
	var operandName string
	switch action {
	case "list":
	case "get", "delete":
		operandName = "ID"
	case "create":
		operandName = "NAME"
		f.StringVar(&connStr, "connection-string", "", "PostgreSQL or MySQL connection string (e.g. postgresql://user:pass@host:5432/db)")
		f.StringVar(&scheme, "scheme", "", "Origin scheme (default: postgresql)")
		f.StringVar(&host, "host", "", "Origin database host")
		f.IntVar(&port, "port", 0, "Origin database port (PostgreSQL: 5432, MySQL: 3306)")
		f.StringVar(&database, "database", "", "Origin database name")
		f.StringVar(&user, "user", "", "Origin database user")
		f.StringVar(&password, "password", "", "Origin database password")
	case "update":
		operandName = "ID"
		f.StringVar(&name, "name", "", "Updated configuration name")
		f.StringVar(&connStr, "connection-string", "", "Updated PostgreSQL or MySQL connection string")
		f.StringVar(&scheme, "scheme", "", "Updated origin scheme")
		f.StringVar(&host, "host", "", "Updated origin host")
		f.IntVar(&port, "port", 0, "Updated origin port")
		f.StringVar(&database, "database", "", "Updated origin database name")
		f.StringVar(&user, "user", "", "Updated origin database user")
		f.StringVar(&password, "password", "", "Updated origin database password")
	default:
		return fmt.Errorf("unknown hyperdrive command %q; use krun hyperdrive --help", action)
	}

	var value string
	var err error
	if operandName != "" {
		f.Usage = func() {
			fmt.Fprintf(c.Err, "Usage: krun hyperdrive %s %s [options]\n", action, operandName)
			f.PrintDefaults()
		}
		value, err = parseFlagsWithOperand(f, rest, operandName)
	} else {
		err = parseFlags(f, rest)
	}
	if err != nil {
		return err
	}

	account, err := c.resourceAccount(ctx, scope)
	if err != nil {
		return err
	}
	base := cloudflareAccount(account) + "/hyperdrive/configs"

	switch action {
	case "list":
		return c.cloudflareCall(ctx, http.MethodGet, base, nil)
	case "get":
		return c.cloudflareCall(ctx, http.MethodGet, base+"/"+url.PathEscape(value), nil)
	case "delete":
		if err := c.cloudflareCall(ctx, http.MethodDelete, base+"/"+url.PathEscape(value), nil); err != nil {
			return err
		}
		return c.outputJSON(map[string]any{"id": value, "deleted": true})
	case "create":
		origin, err := buildHyperdriveOrigin(connStr, scheme, host, port, database, user, password, flagSet(f, "password"))
		if err != nil {
			return err
		}
		if origin == nil {
			return errors.New("--connection-string or origin flags (--host, --database, --user) are required")
		}
		input := map[string]any{
			"name":    value,
			"origin":  origin,
			"caching": map[string]bool{"disabled": true},
		}
		return c.cloudflareCall(ctx, http.MethodPost, base, input)
	case "update":
		input := map[string]any{}
		if name != "" {
			input["name"] = name
		}
		origin, err := buildHyperdriveOrigin(connStr, scheme, host, port, database, user, password, flagSet(f, "password"))
		if err != nil {
			return err
		}
		if origin != nil {
			input["origin"] = origin
		}
		if len(input) == 0 {
			return errors.New("specify --name, --connection-string, or origin fields to update")
		}
		return c.cloudflareCall(ctx, http.MethodPatch, base+"/"+url.PathEscape(value), input)
	default:
		return fmt.Errorf("unknown hyperdrive command %q", action)
	}
}

func buildHyperdriveOrigin(connStr, scheme, host string, port int, database, user, password string, passwordSet bool) (map[string]any, error) {
	hasParts := scheme != "" || host != "" || port != 0 || database != "" || user != "" || passwordSet
	if connStr != "" && hasParts {
		return nil, errors.New("--connection-string cannot be combined with individual origin flags")
	}
	if connStr == "" && !hasParts {
		return nil, nil
	}
	if connStr != "" {
		u, err := url.Parse(connStr)
		if err != nil || u.Hostname() == "" {
			return nil, errors.New("invalid --connection-string")
		}
		originScheme := u.Scheme
		if originScheme == "" || originScheme == "postgres" {
			originScheme = "postgresql"
		}
		originPort := 5432
		if originScheme == "mysql" {
			originPort = 3306
		}
		if rawPort := u.Port(); rawPort != "" {
			parsedPort, err := strconv.Atoi(rawPort)
			if err != nil || parsedPort < 1 || parsedPort > 65535 {
				return nil, errors.New("invalid port in --connection-string")
			}
			originPort = parsedPort
		}
		origin := map[string]any{
			"scheme":   originScheme,
			"host":     u.Hostname(),
			"port":     originPort,
			"database": strings.TrimPrefix(u.Path, "/"),
		}
		if u.User != nil {
			origin["user"] = u.User.Username()
			if pw, ok := u.User.Password(); ok {
				origin["password"] = pw
			}
		}
		return origin, nil
	}
	origin := map[string]any{}
	if scheme != "" {
		if scheme == "postgres" {
			scheme = "postgresql"
		}
		origin["scheme"] = scheme
	}
	if host != "" {
		origin["host"] = host
	}
	if port != 0 {
		origin["port"] = port
	}
	if database != "" {
		origin["database"] = database
	}
	if user != "" {
		origin["user"] = user
	}
	if passwordSet {
		origin["password"] = password
	}
	return origin, nil
}
