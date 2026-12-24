package cli

import (
	"context"
	"errors"
	"net/url"
	"strings"

	"github.com/spf13/pflag"
)

func auditFlags(f *pflag.FlagSet) map[string]*string {
	filters := map[string]*string{}
	for _, key := range strings.Fields("actor action organization resource request_id decision from to sensitive") {
		filters[key] = f.String(key, "", "Audit filter")
	}
	return filters
}

func (c *Client) platform(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("platform report or action required")
	}
	f := flags("platform", c.Err)
	org := f.String("org", "", "Organization ID")
	workspace := f.String("workspace", "", "Workspace ID")
	id := f.String("id", "", "User ID")
	file := f.String("file", "", "Request YAML")
	params := map[string]*string{}
	for _, k := range strings.Fields("q status month limit after category from") {
		params[k] = f.String(k, "", "Report filter")
	}
	if err := f.Parse(args[1:]); err != nil {
		return err
	}
	if f.NArg() != 0 {
		return errors.New("unexpected arguments")
	}
	base := "/api/v1/system/"
	switch args[0] {
	case "bucket-usage":
		if *org == "" || *id == "" {
			return errors.New("--org and --id required")
		}
		path := "/api/v1/orgs/" + url.PathEscape(*org)
		if *workspace != "" {
			path += "/workspaces/" + url.PathEscape(*workspace)
		}
		path += "/buckets/" + url.PathEscape(*id) + "/objects"
		q := url.Values{"summary": {"true"}, "limit": {"200"}}
		if after := *params["after"]; after != "" {
			q.Set("cursor", after)
		}
		return c.call(ctx, "GET", path+"?"+q.Encode(), nil)
	case "limits", "diagnose", "user":
		if *file == "" {
			return errors.New("--file required")
		}
		in, err := dataFile(*file)
		if err != nil {
			return err
		}
		if args[0] == "diagnose" {
			return c.call(ctx, "POST", base+"diagnose", in)
		}
		if args[0] == "user" && *id != "" {
			return c.call(ctx, "PATCH", base+"users/"+url.PathEscape(*id), in)
		}
		if args[0] == "limits" && *org != "" {
			return c.call(ctx, "PUT", base+"limits/"+url.PathEscape(*org), in)
		}
		return errors.New("limits requires --org, user requires --id")
	case "workers", "buckets", "api-keys", "overview", "info", "people", "spaces", "domains", "hyperdrive", "instances", "cleanup", "activity", "transfers", "search", "providers", "usage", "risks":
		q := url.Values{}
		for key, v := range params {
			if *v != "" {
				q.Set(key, *v)
			}
		}
		path := base + "reports/" + args[0]
		switch args[0] {
		case "workers", "buckets", "api-keys":
			path = base + "inventory/" + args[0]
		}
		if len(q) > 0 {
			path += "?" + q.Encode()
		}
		return c.call(ctx, "GET", path, nil)
	default:
		return errors.New("unknown platform operation")
	}
}
