//! Outbound fetch policy: what the service may connect to.
use std::net::IpAddr;
use std::time::Duration;
use url::Url;

#[derive(Debug, Clone)]
pub struct FetchPolicy {
    // Address/port rules are private so no dependent can loosen them by field access.
    allowed_ports: Vec<u16>,
    /// Addresses allowed even if non-public (test-support only; empty in production).
    address_exceptions: Vec<IpAddr>,
    // Tunable limits (cannot relax the address rules).
    pub max_redirects: usize,
    pub max_bytes: usize,
    pub article_timeout: Duration,
    pub request_deadline: Duration,
    pub concurrency: usize,
    /// Digest requests processed at once; further requests get 503 instead of queueing.
    pub max_inflight_digests: usize,
}

/// URL for errors, chapters and logs: userinfo is always stripped.
pub fn display_url(url: &Url) -> String {
    let mut u = url.clone();
    let _ = u.set_username("");
    let _ = u.set_password(None);
    u.to_string()
}

/// Origin + path only: no userinfo, query or fragment. Used for chapter sources,
/// failure lists and fallback titles, where query strings often carry tokens.
pub fn redacted_url(url: &Url) -> String {
    let mut u = url.clone();
    let _ = u.set_username("");
    let _ = u.set_password(None);
    u.set_query(None);
    u.set_fragment(None);
    u.to_string()
}

#[derive(Debug, Clone, PartialEq, Eq, thiserror::Error)]
pub enum PolicyError {
    #[error("scheme not allowed")]
    Scheme,
    #[error("credentials in URL not allowed")]
    Credentials,
    #[error("port not allowed")]
    Port,
    #[error("host not allowed")]
    Host,
    #[error("address not allowed")]
    Address,
}

/// True only for globally routable IPv4 addresses. Every IPv6 address is
/// rejected (including IPv4-mapped and NAT64 forms) because v1 is IPv4-only.
pub fn is_public_ip(ip: IpAddr) -> bool {
    let IpAddr::V4(v4) = ip else {
        return false;
    };
    let [a, b, c, _] = v4.octets();
    !(a == 0
        || a == 10
        || (a == 100 && (64..=127).contains(&b))
        || a == 127
        || (a == 169 && b == 254)
        || (a == 172 && (16..=31).contains(&b))
        || (a == 192 && b == 0 && c == 0)
        || (a == 192 && b == 0 && c == 2)
        || (a == 192 && b == 88 && c == 99)
        || (a == 192 && b == 168)
        || (a == 198 && (b == 18 || b == 19))
        || (a == 198 && b == 51 && c == 100)
        || (a == 203 && b == 0 && c == 113)
        || a >= 224)
}

impl FetchPolicy {
    pub fn production() -> Self {
        Self {
            allowed_ports: vec![80, 443],
            address_exceptions: Vec::new(),
            max_redirects: 5,
            max_bytes: 2 * 1024 * 1024,
            article_timeout: Duration::from_secs(15),
            request_deadline: Duration::from_secs(90),
            concurrency: 4,
            max_inflight_digests: 2,
        }
    }

    /// Production rules with extra allowed ports (address rules unchanged).
    #[cfg(any(test, feature = "test-support"))]
    pub fn production_with_ports_for_tests(mut ports: Vec<u16>) -> Self {
        let mut p = Self::production();
        ports.extend(p.allowed_ports.iter().copied());
        p.allowed_ports = ports;
        p.article_timeout = Duration::from_secs(5);
        p.request_deadline = Duration::from_secs(20);
        p
    }

    /// Production rules, except that `127.0.0.1` is reachable on the given ports.
    /// Lets loopback servers exercise the real redirect/address checks.
    #[cfg(any(test, feature = "test-support"))]
    pub fn loopback_only_for_tests(ports: Vec<u16>) -> Self {
        let mut p = Self::production_with_ports_for_tests(ports);
        p.address_exceptions = vec![IpAddr::V4(std::net::Ipv4Addr::LOCALHOST)];
        p
    }

    pub fn check_url(&self, url: &Url) -> Result<(), PolicyError> {
        if !matches!(url.scheme(), "http" | "https") {
            return Err(PolicyError::Scheme);
        }
        if !url.username().is_empty() || url.password().is_some() {
            return Err(PolicyError::Credentials);
        }
        let port = url.port_or_known_default().ok_or(PolicyError::Port)?;
        if !self.allowed_ports.contains(&port) {
            return Err(PolicyError::Port);
        }
        match url.host().ok_or(PolicyError::Host)? {
            url::Host::Ipv4(v4) => self.check_ip(IpAddr::V4(v4)),
            url::Host::Ipv6(v6) => self.check_ip(IpAddr::V6(v6)),
            url::Host::Domain(d) => {
                let d = d.trim_end_matches('.').to_ascii_lowercase();
                let reserved = [
                    "localhost",
                    "local",
                    "localdomain",
                    "internal",
                    "home",
                    "lan",
                ];
                let blocked = d.is_empty()
                    || reserved
                        .iter()
                        .any(|r| d == *r || d.ends_with(&format!(".{r}")));
                if blocked {
                    Err(PolicyError::Host)
                } else {
                    Ok(())
                }
            }
        }
    }

    /// Validate a resolved address (used for literals and after DNS).
    pub fn check_ip(&self, ip: IpAddr) -> Result<(), PolicyError> {
        if self.address_exceptions.contains(&ip) || is_public_ip(ip) {
            Ok(())
        } else {
            Err(PolicyError::Address)
        }
    }
}
