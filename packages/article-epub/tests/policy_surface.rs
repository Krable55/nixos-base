//! M4 guard: permissive constructors must not be reachable by production dependents.
const POLICY_SRC: &str = include_str!("../src/policy.rs");

#[test]
fn unrestricted_constructor_and_bypass_flag_are_gone() {
    assert!(!POLICY_SRC.contains("unrestricted_for_loopback_tests"));
    assert!(!POLICY_SRC.contains("allow_any_address"));
}

#[test]
fn address_rule_fields_are_private() {
    for field in ["allowed_ports", "address_exceptions"] {
        assert!(
            !POLICY_SRC.contains(&format!("pub {field}")),
            "{field} must be private"
        );
    }
}

#[test]
fn test_constructors_are_feature_gated() {
    for f in ["loopback_only_for_tests", "production_with_ports_for_tests"] {
        let at = POLICY_SRC.find(&format!("pub fn {f}")).expect(f);
        let before = &POLICY_SRC[at.saturating_sub(120)..at];
        assert!(
            before.contains("cfg(any(test, feature = \"test-support\"))"),
            "{f} must be gated"
        );
    }
}

#[test]
fn redacted_url_is_origin_and_path_only() {
    let u = url::Url::parse("https://user:pw@Example.com:8443/a/b?token=SECRET#frag").unwrap();
    assert_eq!(
        article_epub::policy::redacted_url(&u),
        "https://example.com:8443/a/b"
    );
    let u = url::Url::parse("http://example.com?x=1").unwrap();
    assert_eq!(
        article_epub::policy::redacted_url(&u),
        "http://example.com/"
    );
}
