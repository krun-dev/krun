//! Control-plane calls are only needed during handoff, profile reads, static
//! object authorization and on assertion cache misses. Never follow redirects.
use super::{Outcome, Snapshot, now};
use crate::demotion::LruCache;
use reqwest::{Client, Url};
use serde_json::{Value, json};
use sha2::{Digest, Sha256};
use std::sync::{Arc, Mutex, OnceLock};
use std::time::Duration;

type Assertion = Arc<tokio::sync::Mutex<Option<(i64, String)>>>;
type Fingerprint = [u8; 32];

pub(crate) struct Control {
    http: OnceLock<Client>,
    sessions: Mutex<LruCache<Fingerprint, Arc<super::token::Session>>>,
    assertions: Mutex<LruCache<Fingerprint, Assertion>>,
}

impl Control {
    pub fn new() -> Self {
        Self {
            http: OnceLock::new(),
            sessions: Mutex::new(LruCache::new(4096)),
            assertions: Mutex::new(LruCache::new(2048)),
        }
    }

    pub(super) fn session(
        &self,
        agent: &crate::config_agent::Agent,
        snapshot: &Snapshot,
        token: &str,
    ) -> Outcome<Arc<super::token::Session>> {
        let digest = fingerprint(&snapshot.handle, token);
        let cached = self.sessions.lock().unwrap().get(&digest).cloned();
        if let Some(claims) = cached {
            claims.validate(&snapshot.policy, &snapshot.host)?;
            return Ok(claims);
        }
        let claims = Arc::new(super::token::verify(&snapshot.policy, token)?);
        if let Err(status) = claims.validate(&snapshot.policy, &snapshot.host) {
            if status == 503 {
                agent.refresh(&snapshot.host);
            }
            return Err(status);
        }
        self.sessions
            .lock()
            .unwrap()
            .get_or_insert_with(digest, || claims.clone());
        Ok(claims)
    }

    pub(super) async fn post(
        &self,
        agent: &crate::config_agent::Agent,
        action: &str,
        body: Value,
    ) -> Outcome<Value> {
        let (base, pool, token) = agent.access_endpoint();
        let mut url = Url::parse(base).map_err(|_| 503u16)?;
        url.set_path(&format!("/api/internal/workers/access/{action}"));
        url.set_query(None);
        if self.http.get().is_none() {
            let client = Client::builder()
                .redirect(reqwest::redirect::Policy::none())
                .no_proxy()
                .timeout(Duration::from_secs(5))
                .build()
                .map_err(|_| 503u16)?;
            let _ = self.http.set(client);
        }
        let mut response = self
            .http
            .get()
            .unwrap()
            .post(url)
            .bearer_auth(token)
            .header("x-runtime-pool", pool)
            .json(&body)
            .send()
            .await
            .map_err(|_| 503u16)?;
        match response.status().as_u16() {
            200 => {}
            code @ (400 | 401 | 403 | 404 | 409 | 429) => return Err(code),
            _ => return Err(503),
        }
        let mut bytes = Vec::new();
        while let Some(chunk) = response.chunk().await.map_err(|_| 503u16)? {
            if bytes.len() + chunk.len() > 1 << 20 {
                return Err(503);
            }
            bytes.extend_from_slice(&chunk);
        }
        serde_json::from_slice(&bytes).map_err(|_| 503u16)
    }

    pub(super) async fn assertion(
        &self,
        agent: &crate::config_agent::Agent,
        snapshot: &Snapshot,
        credential: &super::Credential<'_>,
        exp: i64,
    ) -> Outcome<String> {
        // A different route, policy, JWKS or freshly issued credential cannot
        // reuse an old assertion, even if the SSO sid was retained.
        let (id, secret) = match credential {
            super::Credential::Session(token) => ("", *token),
            super::Credential::Service(id, secret) => (*id, *secret),
        };
        let key = fingerprint(&snapshot.handle, &format!("{id}\0{secret}"));
        let slot = self
            .assertions
            .lock()
            .unwrap()
            .get_or_insert_with(key, Assertion::default)
            .clone();
        let mut cached = slot.lock().await;
        if let Some((until, token)) = &*cached
            && now() < *until
            && now() < exp
        {
            return Ok(token.clone());
        }
        let mut args = snapshot.args();
        if id.is_empty() {
            args["token"] = json!(secret);
        } else {
            args["client_id"] = json!(id);
            args["client_secret"] = json!(secret);
        }
        let result = self.post(agent, "assertion", args).await?;
        let value = result["assertion"]
            .as_str()
            .filter(|s| !s.is_empty() && s.len() <= 16384)
            .ok_or(503u16)?;
        let until = result["expires_at"].as_i64().ok_or(503u16)?;
        if until <= now() || until > exp {
            return Err(503);
        }
        *cached = Some((until, value.into()));
        Ok(value.into())
    }
}

fn fingerprint(handle: &str, token: &str) -> Fingerprint {
    Sha256::new()
        .chain_update(handle)
        .chain_update(token)
        .finalize()
        .into()
}
