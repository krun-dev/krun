//! Visitor authentication runs before capacity selection. The result and its
//! config bundle are pinned together for all subsequent local/remote retries.
mod browser;
mod control;
mod token;
use crate::config_agent::{Agent, Bundle, managed_path, wall_millis};
use crate::{Listener, RequestContext};
pub(crate) use control::Control;
use pingora_http::{RequestHeader, ResponseHeader};
use pingora_proxy::Session;
use serde::Deserialize;
use serde_json::{Value, json};
use std::sync::Arc;

type Outcome<T> = Result<T, u16>;
const PRIVATE: &str = "x-krun-access-private";
const SNAPSHOT: &str = "x-krun-access-snapshot";
const SUB: &str = "x-krun-access-sub";
const USER: &str = "x-krun-access-user-id";
const EMAIL: &str = "cf-access-authenticated-user-email";
const ASSERTION: &str = "cf-access-jwt-assertion";
const RESERVED: &str = "/cdn-cgi/access/";
const COOKIE: &str = "CF_Authorization";
const STATE: &str = "__Host-krun_access_state";

fn now() -> i64 {
    wall_millis() / 1000
}

#[derive(Deserialize)]
pub(crate) struct Policy {
    worker_id: String,
    environment: String,
    mode: String,
    policy_version: u64,
    #[serde(default)]
    issuer: String,
    #[serde(default)]
    aud: String,
    #[serde(default)]
    revoked_before_ms: i64,
    identity_delivery: String,
    identity_fields: Option<Vec<String>>,
    bypass_paths: Option<Vec<String>>,
    service_tokens: Option<Vec<token::ServiceToken>>,
    jwks: Option<token::Keys>,
}

impl Policy {
    pub fn parse(value: &Value, id: &str) -> Result<Arc<Self>, String> {
        let policy: Self =
            serde_json::from_value(value.clone()).map_err(|_| "invalid access policy")?;
        if format!("{}/{}", policy.worker_id, policy.environment) != id
            || policy.policy_version == 0
            || !matches!(
                policy.mode.as_str(),
                "public" | "authenticated" | "restricted"
            )
            || !matches!(
                policy.identity_delivery.as_str(),
                "none" | "headers" | "signed_jwt"
            )
            || (policy.mode != "public"
                && (!policy.issuer.starts_with("https://")
                    || policy.aud.is_empty()
                    || !policy.jwks.as_ref().is_some_and(token::Keys::usable)))
        {
            return Err("invalid access policy or JWKS".into());
        }
        Ok(Arc::new(policy))
    }

    fn disclose(&self, name: &str) -> bool {
        self.identity_fields
            .iter()
            .flatten()
            .any(|item| item == name)
    }

    fn bypass(&self, path: &str) -> bool {
        self.bypass_paths.iter().flatten().any(|rule| {
            if let Some(prefix) = rule.strip_suffix("/*") {
                path.strip_prefix(prefix)
                    .is_some_and(|rest| rest.starts_with('/'))
            } else {
                path == rule
            }
        })
    }
}

pub(crate) struct Snapshot {
    pub policy: Arc<Policy>,
    pub host: String,
    pub route_generation: u64,
    pub handle: String,
}

impl Snapshot {
    fn args(&self) -> Value {
        json!({"worker_id":self.policy.worker_id,"environment":self.policy.environment,
            "host":self.host,"route_generation":self.route_generation,"aud":self.policy.aud,
            "policy_version":self.policy.policy_version})
    }
}

pub(crate) type Identity = Vec<(&'static str, String)>;

fn one<'a>(request: &'a RequestHeader, name: &str) -> Outcome<Option<&'a str>> {
    let mut values = request.headers.get_all(name).iter();
    let Some(value) = values.next() else {
        return Ok(None);
    };
    let text = value.to_str().map_err(|_| 400u16)?;
    if values.next().is_some() || text.is_empty() || text.contains(',') || text.len() > 16384 {
        return Err(400);
    }
    Ok(Some(text))
}

// Routes and session claims are bound to a hostname. Origin checks must also
// bind the port of this request, which cannot be cached on that route.
fn https_authority(raw: &str) -> Option<(&str, u16)> {
    let (host, port) = match raw.split_once(':') {
        None => (raw, 443),
        Some((host, port)) if port.bytes().all(|b| b.is_ascii_digit()) => {
            (host, port.parse::<u16>().ok()?)
        }
        _ => return None,
    };
    (port != 0
        && !host.is_empty()
        && host
            .bytes()
            .all(|b| b.is_ascii_alphanumeric() || matches!(b, b'.' | b'-' | b'_')))
    .then_some((host, port))
}

fn require_same_origin(request: &RequestHeader) -> Outcome<()> {
    let (host, port) = one(request, "host")?
        .and_then(https_authority)
        .ok_or(400u16)?;
    let (origin, origin_port) = one(request, "origin")?
        .and_then(|s| s.strip_prefix("https://"))
        .and_then(https_authority)
        .ok_or(403u16)?;
    if !host.eq_ignore_ascii_case(origin) || port != origin_port {
        return Err(403);
    }
    Ok(())
}

fn cookie<'a>(request: &'a RequestHeader, name: &str) -> Outcome<Option<&'a str>> {
    let mut result = None;
    for line in request.headers.get_all("cookie") {
        for pair in line.to_str().map_err(|_| 400u16)?.split(';') {
            if let Some((key, value)) = pair.trim().split_once('=')
                && key.trim() == name
                && result.replace(value).is_some()
            {
                return Err(400);
            }
        }
    }
    Ok(result)
}

enum Credential<'a> {
    Session(&'a str),
    Service(&'a str, &'a str),
}

fn credential(request: &RequestHeader) -> Outcome<Credential<'_>> {
    match (
        cookie(request, COOKIE)?,
        one(request, "cf-access-token")?,
        one(request, "cf-access-client-id")?,
        one(request, "cf-access-client-secret")?,
    ) {
        (Some(token), None, None, None) | (None, Some(token), None, None) if token.len() < 4096 => {
            Ok(Credential::Session(token))
        }
        (None, None, Some(id), Some(secret)) => Ok(Credential::Service(id, secret)),
        _ => Err(401),
    }
}

fn reserved_cookie(pair: &str) -> bool {
    let key = pair.split('=').next().unwrap_or_default().trim();
    key == COOKIE || key.starts_with("__Host-krun_access_")
}

pub(crate) fn prepare(
    request: &mut RequestHeader,
    identity: &Identity,
    remote: Option<&Bundle>,
) -> pingora_core::Result<()> {
    let names = request
        .headers
        .keys()
        .filter(|h| {
            h.as_str().starts_with("cf-access-") || h.as_str().starts_with("x-krun-access-")
        })
        .cloned()
        .collect::<Vec<_>>();
    for name in names {
        request.remove_header(&name);
    }
    if request.headers.contains_key("cookie") {
        let cookies = request
            .headers
            .get_all("cookie")
            .iter()
            .filter_map(|v| v.to_str().ok())
            .flat_map(|s| s.split(';'))
            .map(str::trim)
            .filter(|s| !s.is_empty() && !reserved_cookie(s))
            .collect::<Vec<_>>()
            .join("; ");
        request.remove_header("cookie");
        if !cookies.is_empty() {
            request.insert_header("cookie", cookies)?;
        }
    }
    for (name, value) in identity {
        request.insert_header(*name, value)?;
    }
    if let Some(bundle) = remote
        && bundle.access.is_some()
    {
        request.insert_header(SNAPSHOT, &bundle.handle)?;
    }
    Ok(())
}

pub(crate) fn protect(
    response: &mut ResponseHeader,
    identity: &Identity,
) -> pingora_core::Result<()> {
    if !identity.is_empty() {
        response.insert_header("cache-control", "private, no-store")?;
        for header in [
            "cdn-cache-control",
            "cloudflare-cdn-cache-control",
            "surrogate-control",
            "expires",
        ] {
            response.remove_header(header);
        }
    }
    if response.headers.contains_key("set-cookie") {
        let keep = response
            .headers
            .get_all("set-cookie")
            .iter()
            .filter(|value| value.to_str().is_ok_and(|s| !reserved_cookie(s)))
            .cloned()
            .collect::<Vec<_>>();
        response.remove_header("set-cookie");
        for value in keep {
            response.append_header("set-cookie", value)?;
        }
    }
    Ok(())
}

fn error_message(status: u16) -> &'static str {
    match status {
        400 => "invalid request",
        401 => "authentication required",
        403 => "access request denied",
        404 => "route not found",
        410 => "environment disabled",
        503 => "service not ready",
        _ => "request failed",
    }
}

pub(crate) async fn filter(
    session: &mut Session,
    agent: &Agent,
    listener: Listener,
    ctx: &mut RequestContext,
) -> pingora_core::Result<bool> {
    let result = check(session, agent, listener, ctx).await;
    let reply = match result {
        Ok(None) => return Ok(false),
        Ok(Some(reply)) => reply,
        Err(status) => browser::Reply::json(
            status,
            json!({"error": error_message(status), "status": status}),
        ),
    };
    reply.write(session).await?;
    Ok(true)
}

async fn check(
    session: &mut Session,
    agent: &Agent,
    listener: Listener,
    ctx: &mut RequestContext,
) -> Outcome<Option<browser::Reply>> {
    let request = session.req_header();
    let authority = one(request, "host")?.ok_or(400u16)?;
    let host = authority
        .split(':')
        .next()
        .unwrap_or_default()
        .to_ascii_lowercase();
    let path = request.uri.path();
    if agent.is_static_host(&host) {
        if agent.static_access_required()? {
            let args = static_args(&host, path)?;
            let result = agent.control.post(agent, "static", args).await?;
            if result["allowed"] != true {
                return Err(403);
            }
        }
        return Ok(None);
    }
    let bundle = agent.resolve(&host, path).await?;
    ctx.config_bundle = Some(bundle.clone());
    let Some(snapshot) = &bundle.access else {
        if listener == Listener::Execution && request.headers.contains_key(SNAPSHOT) {
            return Err(503);
        }
        return Ok(None);
    };
    let policy = &snapshot.policy;
    let normalized = if policy.mode == "public" {
        path.to_owned()
    } else {
        if path.contains('\\') || !path.starts_with('/') {
            return Err(400);
        }
        managed_path(path)?
    };
    if listener == Listener::Execution {
        // The caller has already passed the peer-token and one-hop checks.
        // Handles commit to epoch, host, route index and every dependency version.
        if one(request, SNAPSHOT)? != Some(bundle.handle.as_str()) {
            return Err(503);
        }
    }
    if normalized.starts_with(RESERVED) {
        if listener == Listener::Execution || policy.mode == "public" {
            return Err(404);
        }
        return browser::endpoint(session, agent, snapshot, &normalized)
            .await
            .map(Some);
    }
    if policy.mode == "public" || policy.bypass(&normalized) {
        return Ok(None);
    }
    if request.headers.contains_key("upgrade") {
        require_same_origin(request)?;
    }
    ctx.identity.push((PRIVATE, "1".into()));
    if listener == Listener::Execution {
        if one(request, PRIVATE)? != Some("1") {
            return Err(503);
        }
        for name in [SUB, USER, EMAIL, ASSERTION] {
            if let Some(value) = one(request, name)? {
                ctx.identity.push((name, value.into()));
            }
        }
        return Ok(None);
    }
    match authenticate(request, agent, snapshot, &mut ctx.identity).await {
        Err(401) if browser::navigation(request) => Ok(Some(browser::login_redirect(request))),
        result => result.map(|_| None),
    }
}

async fn authenticate(
    request: &RequestHeader,
    agent: &Agent,
    snapshot: &Snapshot,
    identity: &mut Identity,
) -> Outcome<()> {
    let policy = &snapshot.policy;
    let credential = credential(request)?;
    let deliver = policy.identity_delivery != "none";
    let exp = match credential {
        Credential::Session(token) => {
            let session = agent.control.session(agent, snapshot, token)?;
            if deliver {
                identity.push((SUB, session.sub.clone()));
                for (field, name, value) in [
                    ("email", EMAIL, &session.email),
                    ("user_id", USER, &session.user_id),
                ] {
                    if policy.disclose(field)
                        && let Some(value) = value
                    {
                        identity.push((name, value.clone()));
                    }
                }
            }
            session.exp
        }
        Credential::Service(id, secret) => policy
            .service_tokens
            .iter()
            .flatten()
            .find_map(|t| t.matches(id, secret))
            .ok_or(401u16)?,
    };
    if policy.identity_delivery == "signed_jwt" {
        let assertion = agent
            .control
            .assertion(agent, snapshot, &credential, exp)
            .await?;
        identity.push((ASSERTION, assertion));
    }
    Ok(())
}

fn static_args(host: &str, path: &str) -> Outcome<Value> {
    let mut parts = path.strip_prefix('/').ok_or(403u16)?.split('/');
    let organization = parts.next().ok_or(403u16)?;
    let service = parts.next().ok_or(403u16)?;
    let digest = parts.next().ok_or(403u16)?;
    if [organization, service].iter().any(|s| {
        s.is_empty()
            || !s
                .bytes()
                .all(|b| b.is_ascii_alphanumeric() || b == b'-' || b == b'_')
    }) || digest.len() != 64
        || !digest
            .bytes()
            .all(|b| b.is_ascii_digit() || (b'a'..=b'f').contains(&b))
        || parts.next().is_none_or(str::is_empty)
        || path.contains('\\')
        || managed_path(path).is_err()
    {
        return Err(403);
    }
    Ok(
        json!({"host":host,"path":path,"organization":organization,"service":service,"digest":digest}),
    )
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn origin_matches_only_the_request_https_authority() {
        let mut r = RequestHeader::build("GET", b"/", None).unwrap();
        r.insert_header("host", "site.test:8443").unwrap();
        r.insert_header("x-forwarded-host", "other.test:8443")
            .unwrap();
        r.insert_header("x-forwarded-port", "443").unwrap();
        assert_eq!(require_same_origin(&r), Err(403));
        for origin in [
            "null",
            "https://site.test",
            "https://site.test:443",
            "http://site.test:8443",
            "https://other.test:8443",
            "https://site.test:8443/",
            "https://user@site.test:8443",
            "https://site.test:8443?x",
            "https://site.test:8443#x",
            "https://site.test:+8443",
        ] {
            r.insert_header("origin", origin).unwrap();
            assert_eq!(require_same_origin(&r), Err(403), "{origin}");
        }
        r.insert_header("origin", "https://SITE.test:8443").unwrap();
        assert_eq!(require_same_origin(&r), Ok(()));
        r.append_header("origin", "https://site.test:8443").unwrap();
        assert_eq!(require_same_origin(&r), Err(400));
        r.insert_header("origin", "https://site.test").unwrap();
        for host in [
            "site.test:",
            "site.test:0",
            "site.test:65536",
            "site.test:443:443",
            "site.test:bad",
        ] {
            r.insert_header("host", host).unwrap();
            assert_eq!(require_same_origin(&r), Err(400), "{host}");
        }
        r.insert_header("host", "site.test:443").unwrap();
        assert_eq!(require_same_origin(&r), Ok(()));
        r.insert_header("host", "site.test").unwrap();
        r.insert_header("origin", "https://site.test:443").unwrap();
        assert_eq!(require_same_origin(&r), Ok(()));
    }

    #[test]
    fn bypass_matches_only_normalized_exact_or_descendant_paths() {
        let p = Policy::parse(
            &json!({
                "worker_id": "worker",
                "environment": "production",
                "mode": "public",
                "identity_delivery": "none",
                "policy_version": 1,
                "bypass_paths": ["/healthz", "/webhook/*"]
            }),
            "worker/production",
        )
        .unwrap();
        for path in [
            "/healthz",
            "/health%7A",
            "/webhook/",
            "/webhook/order",
            "/webhook/a/b",
        ] {
            assert!(p.bypass(&managed_path(path).unwrap()), "{path}");
        }
        for path in [
            "/healthz/",
            "/healthz-extra",
            "/webhook",
            "/webhook-v2/order",
            "/webhook%3Ax",
            "/cdn-cgi/access/login",
        ] {
            assert!(!p.bypass(&managed_path(path).unwrap()), "{path}");
        }
        for path in [
            "/webhook/a%2Fb",
            "/webhook/%2e%2E/private",
            "/webhook/../",
            "/webhook/a%5Cb",
            "/webhook/%252e",
            "/webhook//x",
            "/webhook/%00",
        ] {
            assert_eq!(managed_path(path), Err(400), "{path}");
        }
    }

    #[test]
    fn inputs_are_unambiguous_and_never_exposed_to_workers() {
        let mut r = RequestHeader::build("GET", b"/", None).unwrap();
        r.insert_header("cf-access-token", "fixture").unwrap();
        assert!(matches!(credential(&r), Ok(Credential::Session("fixture"))));
        r.append_header("CF-Access-Token", "other").unwrap();
        assert!(credential(&r).is_err());
        r.remove_header("cf-access-token");
        r.insert_header("CF-Access-Client-Id", "id").unwrap();
        assert!(credential(&r).is_err());
        r.insert_header("CF-Access-Client-Secret", "secret")
            .unwrap();
        assert!(matches!(
            credential(&r),
            Ok(Credential::Service("id", "secret"))
        ));
        r.insert_header("cookie", "theme=dark; CF_Authorization=jwt")
            .unwrap();
        r.append_header("cookie", "__Host-krun_access_state=state; lang=en")
            .unwrap();
        assert!(credential(&r).is_err());
        r.insert_header("x-krun-access-sub", "forged").unwrap();
        r.insert_header("cF-Access-new-field", "forged").unwrap();
        r.insert_header("x-krun-access-private", "1").unwrap();
        r.insert_header("authorization", "Bearer app").unwrap();
        prepare(&mut r, &vec![], None).unwrap();
        assert_eq!(r.headers.len(), 2);
        assert_eq!(r.headers["cookie"], "theme=dark; lang=en");
        assert_eq!(r.headers["authorization"], "Bearer app");
    }

    #[test]
    fn protected_response_drops_reserved_cookies_and_shared_cache_directives() {
        let mut r = ResponseHeader::build(200, None).unwrap();
        r.append_header("set-cookie", "CF_Authorization=forged")
            .unwrap();
        r.append_header("set-cookie", "theme=dark").unwrap();
        r.insert_header("cdn-cache-control", "public").unwrap();
        protect(&mut r, &vec![(PRIVATE, "1".into())]).unwrap();
        assert_eq!(r.headers.get_all("set-cookie").iter().count(), 1);
        assert_eq!(r.headers["set-cookie"], "theme=dark");
        assert_eq!(r.headers["cache-control"], "private, no-store");
        assert!(!r.headers.contains_key("cdn-cache-control"));
    }

    #[test]
    fn static_path_cannot_cross_service_boundaries() {
        let path = format!("/org/svc/{}/file.txt", "a".repeat(64));
        assert_eq!(static_args("static.test", &path).unwrap()["service"], "svc");
        for invalid in [
            path.replace("svc", "s%2fvc"),
            path.replace("svc", ".."),
            format!("{path}/../other"),
            format!("{path}/%2e%2e/other"),
        ] {
            assert!(static_args("static.test", &invalid).is_err());
        }
    }

    #[test]
    fn error_messages_distinguish_unready_and_missing_routes_from_access_denial() {
        assert_eq!(error_message(400), "invalid request");
        assert_eq!(error_message(401), "authentication required");
        assert_eq!(error_message(403), "access request denied");
        assert_eq!(error_message(404), "route not found");
        assert_eq!(error_message(410), "environment disabled");
        assert_eq!(error_message(503), "service not ready");
        assert_eq!(error_message(500), "request failed");
    }
}
