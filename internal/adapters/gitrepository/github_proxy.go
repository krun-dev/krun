package gitrepository

import (
	"errors"
	"net/http"

	"github.com/go-git/go-git/v5/plumbing/transport"
	"github.com/go-git/go-git/v5/plumbing/transport/client"
	githttp "github.com/go-git/go-git/v5/plumbing/transport/http"
	"github.com/krun-dev/krun/internal/adapters/upstream"
)

// go-git selects transports by scheme. Leave its shared HTTPS handler alone:
// the proxy is passed per operation, never in the repository URL or environment.
const githubProxyScheme = "krun-github"

func init() {
	client.InstallProtocol(githubProxyScheme, githubProxyTransport{})
}

type githubProxyTransport struct{}

func (githubProxyTransport) NewUploadPackSession(ep *transport.Endpoint, auth transport.AuthMethod) (transport.UploadPackSession, error) {
	if ep.Host != "github.com" || ep.Port != 0 || ep.InsecureSkipTLS {
		return nil, errors.New("unexpected GitHub Git endpoint")
	}
	tr, err := upstream.NewGitHubProxyTransport(ep.Proxy.URL, ep.Host)
	if err != nil {
		return nil, err
	}
	// Do not let go-git's generic ProxyOptions replace the restricted proxy
	// function. In particular, never follow a repository redirect to a new host.
	dst := *ep
	dst.Protocol = "https"
	dst.Proxy = transport.ProxyOptions{}
	cli := githttp.NewClient(&http.Client{Transport: tr, CheckRedirect: upstream.RejectRedirect})
	return cli.NewUploadPackSession(&dst, auth)
}

func (githubProxyTransport) NewReceivePackSession(*transport.Endpoint, transport.AuthMethod) (transport.ReceivePackSession, error) {
	return nil, errors.New("GitHub repository proxy is read-only")
}
