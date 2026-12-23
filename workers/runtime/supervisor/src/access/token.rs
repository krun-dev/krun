//! Only a verified *session* is usable at ingress. A business assertion uses
//! the same key but a distinct mandatory type, and is never a login credential.
use super::{Outcome, Policy, now};
use base64::{Engine, engine::general_purpose::URL_SAFE_NO_PAD as B64};
use ring::signature::{RSA_PKCS1_2048_8192_SHA256, RsaPublicKeyComponents};
use serde::Deserialize;
use sha2::{Digest, Sha256};
use subtle::ConstantTimeEq;

#[derive(Deserialize)]
struct Header {
    alg: String,
    typ: String,
    kid: String,
    #[serde(default)]
    crit: Option<serde_json::Value>,
}

#[derive(Deserialize)]
pub(super) struct Keys {
    keys: Vec<Key>,
}

#[derive(Deserialize)]
struct Key {
    kty: String,
    kid: String,
    n: String,
    e: String,
    #[serde(default)]
    alg: Option<String>,
    #[serde(default, rename = "use")]
    usage: Option<String>,
}

impl Keys {
    pub fn usable(&self) -> bool {
        !self.keys.is_empty()
            && self.keys.iter().all(|k| {
                k.kty == "RSA"
                    && !k.kid.is_empty()
                    && k.alg.as_deref().is_none_or(|a| a == "RS256")
                    && k.usage.as_deref().is_none_or(|u| u == "sig")
                    && B64
                        .decode(&k.n)
                        .is_ok_and(|n| (256..=1024).contains(&n.len()))
                    && B64.decode(&k.e).is_ok_and(|e| !e.is_empty())
            })
    }
}

#[derive(Deserialize)]
pub(super) struct Session {
    iss: String,
    aud: Vec<String>,
    krun_host: String,
    krun_pv: u64,
    iat_ms: i64,
    sid: String,
    pub exp: i64,
    pub sub: String,
    pub email: Option<String>,
    pub user_id: Option<String>,
}

pub(super) fn verify(policy: &Policy, token: &str) -> Outcome<Session> {
    let (message, signature) = token.rsplit_once('.').ok_or(401u16)?;
    let (header, payload) = message.split_once('.').ok_or(401u16)?;
    let header: Header =
        serde_json::from_slice(&B64.decode(header).map_err(|_| 401u16)?).map_err(|_| 401u16)?;
    if header.alg != "RS256" || header.typ != "krun-access-session+jwt" || header.crit.is_some() {
        return Err(401);
    }
    let keys = policy.jwks.as_ref().ok_or(503u16)?;
    let key = keys
        .keys
        .iter()
        .find(|k| k.kid == header.kid)
        .ok_or(401u16)?;
    let rsa = RsaPublicKeyComponents {
        n: B64.decode(&key.n).map_err(|_| 503u16)?,
        e: B64.decode(&key.e).map_err(|_| 503u16)?,
    };
    rsa.verify(
        &RSA_PKCS1_2048_8192_SHA256,
        message.as_bytes(),
        &B64.decode(signature).map_err(|_| 401u16)?,
    )
    .map_err(|_| 401u16)?;
    serde_json::from_slice(&B64.decode(payload).map_err(|_| 401u16)?).map_err(|_| 401u16)
}

impl Session {
    // Always repeat these checks, including after a signature-cache hit.
    pub fn validate(&self, policy: &Policy, host: &str) -> Outcome<()> {
        if self.iss != policy.issuer
            || self.krun_host != host
            || self.aud.len() != 1
            || self.aud[0] != policy.aud
            || self.sub.is_empty()
            || self.sid.is_empty()
            || self.exp <= now()
            || self.iat_ms <= policy.revoked_before_ms
            || self.krun_pv < policy.policy_version
        {
            return Err(401);
        }
        if self.krun_pv > policy.policy_version {
            // A valid newer credential must never be evaluated using stale disclosure rules.
            return Err(503);
        }
        Ok(())
    }
}

#[derive(Deserialize)]
pub(super) struct ServiceToken {
    client_id: String,
    secret_hash: String,
    expires_at: String,
}

impl ServiceToken {
    pub fn matches(&self, id: &str, secret: &str) -> Option<i64> {
        if self.client_id != id {
            return None;
        }
        let expires = chrono::DateTime::parse_from_rfc3339(&self.expires_at)
            .ok()?
            .timestamp();
        let hash = format!("{:x}", Sha256::digest(secret.as_bytes()));
        (expires > now() && bool::from(self.secret_hash.as_bytes().ct_eq(hash.as_bytes())))
            .then_some(expires)
    }
}
