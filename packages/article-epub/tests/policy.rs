use article_epub::policy::{FetchPolicy, is_public_ip};
use std::net::IpAddr;
use url::Url;

fn ip(s: &str) -> IpAddr {
    s.parse().unwrap()
}

#[test]
fn blocks_non_public_ipv4_ranges() {
    for s in [
        "0.0.0.0",
        "0.1.2.3",
        "10.0.0.1",
        "10.255.255.255",
        "100.64.0.1",
        "100.127.255.255",
        "127.0.0.1",
        "127.255.255.254",
        "169.254.169.254",
        "172.16.0.1",
        "172.31.255.255",
        "192.0.0.1",
        "192.0.2.5",
        "192.88.99.1",
        "192.168.1.1",
        "198.18.0.1",
        "198.19.255.255",
        "198.51.100.7",
        "203.0.113.9",
        "224.0.0.1",
        "239.255.255.255",
        "240.0.0.1",
        "255.255.255.255",
    ] {
        assert!(!is_public_ip(ip(s)), "{s} must be blocked");
    }
}

#[test]
fn allows_public_ipv4_boundaries() {
    for s in [
        "1.1.1.1",
        "8.8.8.8",
        "9.255.255.255",
        "11.0.0.0",
        "100.63.255.255",
        "100.128.0.0",
        "126.255.255.255",
        "128.0.0.1",
        "169.253.255.255",
        "169.255.0.0",
        "172.15.255.255",
        "172.32.0.0",
        "192.167.255.255",
        "192.169.0.0",
        "198.17.255.255",
        "198.20.0.0",
        "223.255.255.255",
    ] {
        assert!(is_public_ip(ip(s)), "{s} must be allowed");
    }
}

#[test]
fn blocks_every_ipv6_form() {
    for s in [
        "::1",
        "::",
        "fe80::1",
        "fc00::1",
        "2001:4860:4860::8888",
        "::ffff:127.0.0.1",
        "::ffff:8.8.8.8",
        "64:ff9b::808:808",
        "2002:7f00:1::1",
    ] {
        assert!(!is_public_ip(ip(s)), "{s} must be blocked");
    }
}

fn check(s: &str) -> bool {
    FetchPolicy::production()
        .check_url(&Url::parse(s).unwrap())
        .is_ok()
}

#[test]
fn production_url_rules() {
    assert!(check("http://example.com/a"));
    assert!(check("https://example.com/a?x=1#f"));
    assert!(check("https://example.com:443/a"));
    assert!(check("http://example.com:80/a"));
    assert!(check("https://8.8.8.8/a"));
    for bad in [
        "ftp://example.com/",
        "file:///etc/passwd",
        "javascript:alert(1)",
        "https://user:pw@example.com/",
        "https://user@example.com/",
        "http://example.com:8080/",
        "https://example.com:22/",
        "http://localhost/",
        "http://LOCALHOST./",
        "http://foo.localhost/",
        "http://127.0.0.1/",
        "http://2130706433/",
        "http://0x7f.1/",
        "http://10.1.2.3/",
        "http://169.254.169.254/latest/meta-data",
        "http://[::1]/",
        "http://[2606:4700::1111]/",
        "http://[::ffff:127.0.0.1]/",
    ] {
        assert!(!check(bad), "{bad} must be rejected");
    }
}
