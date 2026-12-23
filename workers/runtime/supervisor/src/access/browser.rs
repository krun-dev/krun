use super::{
    COOKIE, Credential, Outcome, RESERVED, STATE, Snapshot, cookie, credential, managed_path, now,
    one,
};
use crate::config_agent::Agent;
use base64::{Engine, engine::general_purpose::URL_SAFE_NO_PAD as B64};
use pingora_http::{RequestHeader, ResponseHeader};
use pingora_proxy::Session;
use serde::Deserialize;
use serde_json::{Value, json};
use sha2::{Digest, Sha256};
use std::collections::HashMap;
use std::time::Duration;
use subtle::ConstantTimeEq;

pub(super) struct Reply {
    status: u16,
    location: Option<String>,
    cookies: Vec<String>,
    body: String,
}

impl Reply {
    pub fn json(status: u16, value: Value) -> Self {
        Self {
            status,
            location: None,
            cookies: vec![],
            body: value.to_string(),
        }
    }

    fn redirect(status: u16, location: String, cookies: Vec<String>) -> Self {
        Self {
            status,
            location: Some(location),
            cookies,
            body: String::new(),
        }
    }

    pub async fn write(self, session: &mut Session) -> pingora_core::Result<()> {
        let mut header = ResponseHeader::build(self.status, None)?;
        header.insert_header("content-length", self.body.len().to_string())?;
        header.insert_header("cache-control", "no-store")?;
        header.insert_header("referrer-policy", "no-referrer")?;
        header.insert_header("x-content-type-options", "nosniff")?;
        if let Some(location) = self.location {
            header.insert_header("location", location)?;
        } else {
            header.insert_header("content-type", "application/json")?;
        }
        for cookie in self.cookies {
            header.append_header("set-cookie", cookie)?;
        }
        let empty = self.body.is_empty();
        session
            .write_response_header(Box::new(header), empty)
            .await?;
        if !empty {
            session
                .write_response_body(Some(self.body.into()), true)
                .await?;
        }
        Ok(())
    }
}

pub(super) fn navigation(r: &RequestHeader) -> bool {
    r.method == "GET"
        && !r.headers.contains_key("upgrade")
        && ![
            "cf-access-client-id",
            "cf-access-client-secret",
            "cf-access-token",
            "x-requested-with",
        ]
        .iter()
        .any(|k| r.headers.contains_key(*k))
        && r.headers
            .get("sec-fetch-mode")
            .is_none_or(|v| v == "navigate")
        && r.headers
            .get("accept")
            .and_then(|s| s.to_str().ok())
            .is_some_and(|s| s.contains("text/html"))
}

pub(super) fn login_redirect(r: &RequestHeader) -> Reply {
    let path = r.uri.path_and_query().map(|p| p.as_str()).unwrap_or("/");
    let query = form_urlencoded::Serializer::new(String::new())
        .append_pair("redirect_url", path)
        .finish();
    Reply::redirect(302, format!("{RESERVED}login?{query}"), vec![])
}

fn relative(target: &str) -> Outcome<&str> {
    let path = target.split('?').next().unwrap_or_default();
    if !path.starts_with('/')
        || target.len() > 8192
        || target.contains(['\\', '#'])
        || target.bytes().any(|b| b.is_ascii_control() || b == b' ')
        || managed_path(path)?.starts_with(RESERVED)
    {
        return Err(400);
    }
    Ok(target)
}

fn set_cookie(name: &str, value: &str, age: i64) -> String {
    format!("{name}={value}; Max-Age={age}; Path=/; Secure; HttpOnly; SameSite=Lax")
}

fn query(request: &RequestHeader) -> Outcome<HashMap<String, String>> {
    let mut params = HashMap::new();
    let raw = request.uri.query().unwrap_or_default();
    if raw.len() > 16384 {
        return Err(400);
    }
    for (name, value) in form_urlencoded::parse(raw.as_bytes()) {
        if params
            .insert(name.into_owned(), value.into_owned())
            .is_some()
        {
            return Err(400);
        }
    }
    Ok(params)
}

async fn start(request: &RequestHeader, agent: &Agent, snapshot: &Snapshot) -> Outcome<Reply> {
    let params = query(request)?;
    let mut args = snapshot.args();
    let mut cookies = vec![];
    args["redirect_path"] = json!(relative(
        params.get("redirect_url").map_or("/", String::as_str)
    )?);
    let cli = ["cli_callback", "cli_state", "code_challenge"];
    if cli.iter().any(|k| params.contains_key(*k)) {
        for key in cli {
            args[key] = json!(params.get(key).ok_or(400u16)?);
        }
    } else {
        let mut random = [0; 32];
        getrandom::fill(&mut random).map_err(|_| 503u16)?;
        let state = B64.encode(random);
        let digest = format!("{:x}", Sha256::digest(state.as_bytes()));
        cookies.push(set_cookie(STATE, &digest, 600));
        args["state"] = json!(state);
    }
    let result = agent.control.post(agent, "start", args).await?;
    let location = result["location"].as_str().ok_or(503u16)?;
    if !location.starts_with(&format!("{}{RESERVED}", snapshot.policy.issuer)) {
        return Err(503);
    }
    Ok(Reply::redirect(302, location.into(), cookies))
}

async fn callback(request: &RequestHeader, agent: &Agent, snapshot: &Snapshot) -> Outcome<Reply> {
    let params = query(request)?;
    let state = params.get("state").ok_or(400u16)?;
    let digest = format!("{:x}", Sha256::digest(state.as_bytes()));
    let binding = cookie(request, STATE)?.ok_or(403u16)?;
    if !bool::from(binding.as_bytes().ct_eq(digest.as_bytes())) {
        return Err(403);
    }
    let mut args = snapshot.args();
    args["state"] = json!(state);
    args["code"] = json!(params.get("code").ok_or(400u16)?);
    let result = agent.control.post(agent, "exchange", args).await?;
    let token = result["token"].as_str().ok_or(503u16)?;
    let age = result["expires_at"]
        .as_i64()
        .ok_or(503u16)?
        .saturating_sub(now());
    let cookie = set_cookie(COOKIE, token, age);
    if age <= 0
        || cookie.len() >= 4096
        || token.is_empty()
        || !token
            .bytes()
            .all(|b| b.is_ascii_alphanumeric() || b"-_.".contains(&b))
    {
        return Err(503);
    }
    let path = relative(result["redirect_path"].as_str().ok_or(503u16)?)?;
    Ok(Reply::redirect(
        303,
        path.into(),
        vec![cookie, set_cookie(STATE, "", 0)],
    ))
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct Exchange {
    code: String,
    code_verifier: String,
}

async fn cli_body(session: &mut Session) -> Outcome<Exchange> {
    let mut bytes = Vec::new();
    while let Some(chunk) = session.read_request_body().await.map_err(|_| 400u16)? {
        if bytes.len() + chunk.len() > 4096 {
            return Err(413);
        }
        bytes.extend_from_slice(&chunk);
    }
    serde_json::from_slice(&bytes).map_err(|_| 400u16)
}

pub(super) async fn endpoint(
    session: &mut Session,
    agent: &Agent,
    snapshot: &Snapshot,
    path: &str,
) -> Outcome<Reply> {
    let request = session.req_header();
    match (request.method.as_str(), &path[RESERVED.len()..]) {
        ("GET", "login") => start(request, agent, snapshot).await,
        ("GET", "callback") => callback(request, agent, snapshot).await,
        ("GET" | "POST", "logout") => {
            if request.method == "POST"
                && one(request, "origin")? != Some(format!("https://{}", snapshot.host).as_str())
            {
                return Err(403);
            }
            Ok(Reply::redirect(
                303,
                format!("{}{RESERVED}logout", snapshot.policy.issuer),
                vec![set_cookie(COOKIE, "", 0), set_cookie(STATE, "", 0)],
            ))
        }
        ("GET", "get-identity") => {
            if snapshot.policy.identity_delivery == "none" {
                return Err(403);
            }
            let Credential::Session(token) = credential(request)? else {
                return Err(403);
            };
            agent.control.session(agent, snapshot, token)?;
            let mut args = snapshot.args();
            args["token"] = json!(token);
            let identity = agent.control.post(agent, "identity", args).await?;
            Ok(Reply::json(200, identity))
        }
        ("POST", "token") => {
            let body = tokio::time::timeout(Duration::from_secs(5), cli_body(session))
                .await
                .map_err(|_| 408u16)??;
            let mut args = snapshot.args();
            args["code"] = json!(body.code);
            args["code_verifier"] = json!(body.code_verifier);
            let result = agent.control.post(agent, "exchange", args).await?;
            Ok(Reply::json(
                200,
                json!({"token":result["token"].as_str().ok_or(503u16)?}),
            ))
        }
        _ => Err(404),
    }
}
