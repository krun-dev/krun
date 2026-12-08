package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

func (c *Client) buildLogs(ctx context.Context, args []string) error {
	f := flags("build logs", c.Err)
	target := c.workerFlags(f)
	build := f.String("build", "", "Build ID")
	follow := f.Bool("follow", false, "Follow until the build finishes")
	base, err := target.path(f, args)
	if err != nil {
		return err
	}
	if err := requireID(*build, "build"); err != nil {
		return err
	}
	path := base + "/builds/" + url.PathEscape(*build) + "/logs?inline=true"
	previous := ""
	for {
		pollSeconds := 0
		var result struct {
			Log *string `json:"log"`
			URL string  `json:"download_url"`
		}
		if err := c.request(ctx, "GET", path, nil, &result, false, func(headers http.Header) {
			pollSeconds, _ = strconv.Atoi(headers.Get("X-Log-Poll-Interval"))
		}); err != nil {
			return err
		}
		log := ""
		if result.Log != nil {
			log = *result.Log
		} else if result.URL != "" {
			var err error
			log, err = c.readBuildLogObject(ctx, result.URL)
			if err != nil {
				return err
			}
		}
		if strings.HasPrefix(log, previous) {
			_, _ = fmt.Fprint(c.Out, log[len(previous):])
		} else {
			_, _ = fmt.Fprint(c.Out, log)
		}
		previous = log
		if pollSeconds > 3600 {
			return errors.New("invalid log poll interval")
		}
		if !*follow || pollSeconds <= 0 {
			return nil
		}
		timer := time.NewTimer(time.Duration(pollSeconds) * time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

// Object requests deliberately carry no control-plane credentials.
func (c *Client) readBuildLogObject(ctx context.Context, target string) (string, error) {
	u, err := url.Parse(target)
	if err != nil || u.User != nil || (u.Scheme != "https" && !(u.Scheme == "http" && loopbackHost(u.Hostname()))) {
		return "", errors.New("invalid log object URL")
	}
	req, err := http.NewRequestWithContext(ctx, "GET", target, nil)
	if err != nil {
		return "", errors.New("invalid log object request")
	}
	client := &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("log redirects refused") }}
	resp, err := client.Do(req)
	if err != nil {
		return "", errors.New("unable to read build log object")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", fmt.Errorf("log object returned HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 32769))
	if err != nil {
		return "", errors.New("unable to read build log object")
	}
	if len(raw) > 32768 {
		return "", errors.New("build log exceeds size limit")
	}
	return string(raw), nil
}
