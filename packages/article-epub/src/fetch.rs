//! Policy-enforcing HTTP fetcher.
use crate::policy::{FetchPolicy, PolicyError};
use std::net::SocketAddr;
use url::Url;

#[derive(Debug, Clone, PartialEq, Eq, thiserror::Error)]
pub enum FetchError {
    #[error("blocked by policy: {0}")]
    Policy(#[from] PolicyError),
    #[error("too many redirects")]
    TooManyRedirects,
    #[error("bad redirect")]
    BadRedirect,
    #[error("response too large")]
    TooLarge,
    #[error("timed out")]
    Timeout,
    #[error("HTTP status {0}")]
    Status(u16),
    #[error("not an HTML page")]
    NotHtml,
    #[error("network error: {0}")]
    Network(String),
}

#[derive(Debug, Clone)]
pub struct Fetched {
    pub final_url: Url,
    pub html: String,
}

pub struct Fetcher {
    client: reqwest::Client,
    policy: FetchPolicy,
}

struct SafeResolver {
    policy: FetchPolicy,
    #[cfg(any(test, feature = "test-support"))]
    static_dns: std::collections::HashMap<String, Vec<std::net::IpAddr>>,
}

impl reqwest::dns::Resolve for SafeResolver {
    fn resolve(&self, name: reqwest::dns::Name) -> reqwest::dns::Resolving {
        let policy = self.policy.clone();
        #[cfg(any(test, feature = "test-support"))]
        let stub = self.static_dns.get(name.as_str()).cloned();
        Box::pin(async move {
            #[cfg(any(test, feature = "test-support"))]
            if let Some(ips) = stub {
                let addrs = filter_addrs(ips.into_iter().map(|ip| SocketAddr::new(ip, 0)), &policy)
                    .map_err(|e| Box::new(e) as Box<dyn std::error::Error + Send + Sync>)?;
                return Ok(Box::new(addrs.into_iter()) as reqwest::dns::Addrs);
            }
            let addrs = resolve_filtered(name.as_str(), &policy)
                .await
                .map_err(|e| Box::new(e) as Box<dyn std::error::Error + Send + Sync>)?;
            Ok(Box::new(addrs.into_iter()) as reqwest::dns::Addrs)
        })
    }
}

/// Resolve `host` and keep only addresses the policy allows. Fails if none remain,
/// so a hostname pointing at private space is never connected to (DNS-rebinding safe,
/// because reqwest connects to exactly these addresses).
pub async fn resolve_filtered(
    host: &str,
    policy: &FetchPolicy,
) -> Result<Vec<SocketAddr>, FetchError> {
    let all = tokio::net::lookup_host((host, 0))
        .await
        .map_err(|e| FetchError::Network(format!("dns: {e}")))?;
    filter_addrs(all, policy)
}

fn filter_addrs(
    all: impl Iterator<Item = SocketAddr>,
    policy: &FetchPolicy,
) -> Result<Vec<SocketAddr>, FetchError> {
    let ok: Vec<SocketAddr> = all.filter(|a| policy.check_ip(a.ip()).is_ok()).collect();
    if ok.is_empty() {
        Err(FetchError::Policy(PolicyError::Address))
    } else {
        Ok(ok)
    }
}

const REDIRECTS: [u16; 5] = [301, 302, 303, 307, 308];

impl Fetcher {
    pub fn new(policy: FetchPolicy) -> Result<Self, FetchError> {
        Self::build(SafeResolver {
            policy,
            #[cfg(any(test, feature = "test-support"))]
            static_dns: Default::default(),
        })
    }

    /// Same fetcher and resolver filter, but `host -> IPs` is answered from a stub
    /// instead of system DNS (hermetic hostname tests).
    #[cfg(any(test, feature = "test-support"))]
    pub fn with_static_dns_for_tests(
        policy: FetchPolicy,
        dns: impl IntoIterator<Item = (String, Vec<std::net::IpAddr>)>,
    ) -> Result<Self, FetchError> {
        Self::build(SafeResolver {
            policy,
            static_dns: dns.into_iter().collect(),
        })
    }

    fn build(resolver: SafeResolver) -> Result<Self, FetchError> {
        let policy = resolver.policy.clone();
        let client = reqwest::Client::builder()
            .redirect(reqwest::redirect::Policy::none())
            .no_proxy()
            .dns_resolver(std::sync::Arc::new(resolver))
            .connect_timeout(policy.article_timeout)
            .timeout(policy.article_timeout)
            .user_agent("Mozilla/5.0 (compatible; article-epub/0.1; +digest)")
            .build()
            .map_err(|e| FetchError::Network(e.to_string()))?;
        Ok(Self { client, policy })
    }

    pub async fn fetch(&self, url: &Url) -> Result<Fetched, FetchError> {
        tokio::time::timeout(self.policy.article_timeout, self.fetch_inner(url))
            .await
            .unwrap_or(Err(FetchError::Timeout))
    }

    async fn fetch_inner(&self, start: &Url) -> Result<Fetched, FetchError> {
        let mut current = start.clone();
        let mut hops = 0usize;
        loop {
            self.policy.check_url(&current)?;
            let mut resp = self
                .client
                .get(current.clone())
                .header(
                    reqwest::header::ACCEPT,
                    "text/html,application/xhtml+xml;q=0.9,*/*;q=0.1",
                )
                .send()
                .await
                .map_err(map_err)?;
            let status = resp.status().as_u16();
            if REDIRECTS.contains(&status) {
                let loc = resp
                    .headers()
                    .get(reqwest::header::LOCATION)
                    .and_then(|v| v.to_str().ok())
                    .ok_or(FetchError::BadRedirect)?;
                let next = current.join(loc).map_err(|_| FetchError::BadRedirect)?;
                hops += 1;
                if hops > self.policy.max_redirects {
                    return Err(FetchError::TooManyRedirects);
                }
                current = next;
                continue;
            }
            if !(200..300).contains(&status) {
                return Err(FetchError::Status(status));
            }
            let ctype = resp
                .headers()
                .get(reqwest::header::CONTENT_TYPE)
                .and_then(|v| v.to_str().ok())
                .unwrap_or("")
                .to_owned();
            let mime = ctype
                .split(';')
                .next()
                .unwrap_or("")
                .trim()
                .to_ascii_lowercase();
            if !(mime.is_empty()
                || mime == "text/html"
                || mime == "application/xhtml+xml"
                || mime == "text/plain")
            {
                return Err(FetchError::NotHtml);
            }
            if resp
                .content_length()
                .is_some_and(|n| n > self.policy.max_bytes as u64)
            {
                return Err(FetchError::TooLarge);
            }
            let mut body: Vec<u8> = Vec::new();
            while let Some(chunk) = resp.chunk().await.map_err(map_err)? {
                if body.len() + chunk.len() > self.policy.max_bytes {
                    return Err(FetchError::TooLarge);
                }
                body.extend_from_slice(&chunk);
            }
            return Ok(Fetched {
                final_url: current,
                html: decode(&body, &ctype),
            });
        }
    }
}

fn map_err(e: reqwest::Error) -> FetchError {
    if e.is_timeout() {
        return FetchError::Timeout;
    }
    // Surface policy errors raised inside the DNS resolver.
    let mut src: Option<&(dyn std::error::Error + 'static)> = Some(&e);
    while let Some(err) = src {
        if let Some(FetchError::Policy(p)) = err.downcast_ref::<FetchError>() {
            return FetchError::Policy(p.clone());
        }
        src = err.source();
    }
    FetchError::Network(e.without_url().to_string())
}

fn decode(body: &[u8], content_type: &str) -> String {
    let label = content_type.split(';').skip(1).find_map(|p| {
        p.trim()
            .strip_prefix("charset=")
            .map(|c| c.trim_matches('"').to_owned())
    });
    let enc = label
        .and_then(|l| encoding_rs::Encoding::for_label(l.as_bytes()))
        .unwrap_or(encoding_rs::UTF_8);
    enc.decode(body).0.into_owned()
}
