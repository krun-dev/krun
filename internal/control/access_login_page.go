package control

import (
	"html/template"
	"net/http"

	"github.com/krun-dev/krun/internal/domain"
)

type visitorAction struct {
	Label string
	URL   string
}

type visitorPage struct {
	Title    string
	Message  string
	Host     string
	Actions  []visitorAction
	Session  domain.AccessSession
	Approval string
}

var visitorTemplate = template.Must(template.New("visitor").Parse(`<!doctype html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{.Title}} · Krun Access</title>
<style>
:root{color-scheme:light dark;--bg:#f4f6fa;--fg:#17243b;--card:#fff;--accent:#1851c0;--line:#d6ddeb}
@media(prefers-color-scheme:dark){:root{--bg:#10151f;--fg:#eff3ff;--card:#1a2331;--accent:#2359c4;--line:#394762}}
body{margin:0;display:grid;place-items:center;min-height:100svh;background:var(--bg);color:var(--fg);font:1rem/1.6 system-ui,sans-serif}
main{margin:1rem;padding:clamp(1rem,5vw,2rem);width:min(28rem,95vw - 2rem);box-sizing:border-box;overflow-wrap:anywhere;background:var(--card);border:1px solid var(--line);border-radius:1rem}
h1{font-size:1.5rem;margin:.5rem 0}b{font-size:.875rem;letter-spacing:.04em}
dl{border-block:1px solid var(--line);padding-block:1rem}dt{font-weight:600}dd{margin:0 0 .5rem}
a,button{display:block;box-sizing:border-box;width:100%;padding:.7rem;background:var(--accent);border:none;border-radius:.5rem;color:white;text-align:center;text-decoration:none;cursor:pointer;margin-top:1rem;font:inherit}
a:focus-visible,button:focus-visible{outline-offset:3px}
</style></head>
<body><main>
<b>Krun Access</b>
<h1>{{.Title}}</h1>
{{if .Host}}<p>{{.Host}}</p>{{end}}
{{if .Session.Sub}}<dl>
{{if .Session.UserID}}<dt>账号</dt><dd>{{.Session.UserID}}</dd>{{end}}
<dt>用户标识</dt><dd>{{.Session.Sub}}</dd>
{{if .Session.Email}}<dt>邮箱</dt><dd>{{.Session.Email}}</dd>{{end}}
</dl>{{end}}
{{if .Message}}<p>{{.Message}}</p>{{end}}
{{range .Actions}}<a href="{{.URL}}">{{.Label}}</a>{{end}}
{{if .Approval}}<form method="post" action="/cdn-cgi/access/approve">
<input type="hidden" name="state" value="{{.Approval}}">
<button type="submit">确认授权</button>
</form>{{end}}
</main></body></html>`))

func renderAccess(w http.ResponseWriter, status int, data visitorPage) {
	if data.Approval != "" {
		// With no-referrer, browsers send Origin: null on the approval POST.
		// Keep the origin without sending the OAuth callback query in Referer.
		w.Header().Set("Referrer-Policy", "strict-origin")
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_ = visitorTemplate.Execute(w, data)
}
