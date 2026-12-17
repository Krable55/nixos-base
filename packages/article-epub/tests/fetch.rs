use article_epub::fetch::{FetchError, Fetcher, resolve_filtered};
use article_epub::policy::{FetchPolicy, PolicyError};
use axum::{
    Router,
    http::{HeaderMap, StatusCode, header},
    response::IntoResponse,
    routing::get,
};
use std::time::Duration;
use url::Url;

async fn serve() -> (u16, tokio::task::JoinHandle<()>) {
    let app = Router::new()
        .route(
            "/ok",
            get(|| async {
                (
                    [(header::CONTENT_TYPE, "text/html; charset=utf-8")],
                    "<html><body>hello é</body></html>",
                )
            }),
        )
        .route(
            "/redir",
            get(|| async { (StatusCode::FOUND, [(header::LOCATION, "/ok")]) }),
        )
        .route(
            "/loop",
            get(|| async { (StatusCode::FOUND, [(header::LOCATION, "/loop")]) }),
        )
        .route(
            "/to-ftp",
            get(|| async {
                (
                    StatusCode::FOUND,
                    [(header::LOCATION, "ftp://example.com/x")],
                )
            }),
        )
        .route(
            "/to-private",
            get(|| async { (StatusCode::FOUND, [(header::LOCATION, "http://10.0.0.1/")]) }),
        )
        .route(
            "/to-meta",
            get(|| async {
                (
                    StatusCode::FOUND,
                    [(header::LOCATION, "http://169.254.169.254/latest")],
                )
            }),
        )
        .route(
            "/to-other-loopback",
            get(|h: HeaderMap| async move {
                let host = h
                    .get(header::HOST)
                    .unwrap()
                    .to_str()
                    .unwrap()
                    .replace("127.0.0.1", "127.0.0.2");
                (
                    StatusCode::FOUND,
                    [(header::LOCATION, format!("http://{host}/ok"))],
                )
            }),
        )
        .route(
            "/to-creds",
            get(|h: HeaderMap| async move {
                let host = h.get(header::HOST).unwrap().to_str().unwrap().to_owned();
                (
                    StatusCode::FOUND,
                    [(header::LOCATION, format!("http://u:p@{host}/ok"))],
                )
            }),
        )
        .route(
            "/to-bad-port",
            get(|| async {
                (
                    StatusCode::FOUND,
                    [(header::LOCATION, "http://127.0.0.1:8080/ok")],
                )
            }),
        )
        .route("/no-location", get(|| async { StatusCode::FOUND }))
        .route(
            "/big",
            get(|| async { ([(header::CONTENT_TYPE, "text/html")], "x".repeat(200_000)) }),
        )
        .route(
            "/slow",
            get(|| async {
                tokio::time::sleep(Duration::from_secs(3)).await;
                ([(header::CONTENT_TYPE, "text/html")], "late")
            }),
        )
        .route("/404", get(|| async { (StatusCode::NOT_FOUND, "nope") }))
        .route(
            "/json",
            get(|| async { ([(header::CONTENT_TYPE, "application/json")], "{}") }),
        )
        .route(
            "/latin1",
            get(|| async {
                (
                    [(header::CONTENT_TYPE, "text/html; charset=iso-8859-1")],
                    b"caf\xe9".to_vec(),
                )
                    .into_response()
            }),
        );
    let l = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let port = l.local_addr().unwrap().port();
    (
        port,
        tokio::spawn(async move { axum::serve(l, app).await.unwrap() }),
    )
}

async fn get_path(
    path: &str,
    tweak: impl FnOnce(&mut FetchPolicy),
) -> Result<article_epub::fetch::Fetched, FetchError> {
    let (port, _h) = serve().await;
    let mut p = FetchPolicy::loopback_only_for_tests(vec![port]);
    tweak(&mut p);
    let f = Fetcher::new(p).unwrap();
    f.fetch(&Url::parse(&format!("http://127.0.0.1:{port}{path}")).unwrap())
        .await
}

#[tokio::test]
async fn fetches_html() {
    let r = get_path("/ok", |_| {}).await.unwrap();
    assert!(r.html.contains("hello é"));
    assert!(r.final_url.path() == "/ok");
}

#[tokio::test]
async fn follows_a_safe_redirect_and_reports_final_url() {
    let r = get_path("/redir", |_| {}).await.unwrap();
    assert_eq!(r.final_url.path(), "/ok");
    assert!(r.html.contains("hello"));
}

#[tokio::test]
async fn redirect_cap_is_enforced() {
    assert_eq!(
        get_path("/loop", |_| {}).await.unwrap_err(),
        FetchError::TooManyRedirects
    );
}

#[tokio::test]
async fn unsafe_redirects_are_blocked() {
    use PolicyError::*;
    assert_eq!(
        get_path("/to-ftp", |_| {}).await.unwrap_err(),
        FetchError::Policy(Scheme)
    );
    assert_eq!(
        get_path("/to-private", |_| {}).await.unwrap_err(),
        FetchError::Policy(Address)
    );
    assert_eq!(
        get_path("/to-meta", |_| {}).await.unwrap_err(),
        FetchError::Policy(Address)
    );
    assert_eq!(
        get_path("/to-other-loopback", |_| {}).await.unwrap_err(),
        FetchError::Policy(Address)
    );
    assert_eq!(
        get_path("/to-creds", |_| {}).await.unwrap_err(),
        FetchError::Policy(Credentials)
    );
    assert_eq!(
        get_path("/to-bad-port", |_| {}).await.unwrap_err(),
        FetchError::Policy(Port)
    );
    assert_eq!(
        get_path("/no-location", |_| {}).await.unwrap_err(),
        FetchError::BadRedirect
    );
}

#[tokio::test]
async fn production_policy_blocks_the_loopback_target_itself() {
    let (port, _h) = serve().await;
    let f = Fetcher::new(FetchPolicy::production()).unwrap();
    let e = f
        .fetch(&Url::parse(&format!("http://127.0.0.1:{port}/ok")).unwrap())
        .await
        .unwrap_err();
    assert!(matches!(e, FetchError::Policy(_)), "{e:?}");
}

#[tokio::test]
async fn response_size_cap_is_enforced() {
    let e = get_path("/big", |p| p.max_bytes = 10_000)
        .await
        .unwrap_err();
    assert_eq!(e, FetchError::TooLarge);
    assert!(get_path("/big", |p| p.max_bytes = 300_000).await.is_ok());
}

#[tokio::test]
async fn per_article_timeout_is_enforced() {
    let e = get_path("/slow", |p| p.article_timeout = Duration::from_millis(300))
        .await
        .unwrap_err();
    assert_eq!(e, FetchError::Timeout);
}

#[tokio::test]
async fn http_errors_and_non_html_are_rejected() {
    assert_eq!(
        get_path("/404", |_| {}).await.unwrap_err(),
        FetchError::Status(404)
    );
    assert_eq!(
        get_path("/json", |_| {}).await.unwrap_err(),
        FetchError::NotHtml
    );
}

#[tokio::test]
async fn honours_declared_charset() {
    assert!(
        get_path("/latin1", |_| {})
            .await
            .unwrap()
            .html
            .contains("café")
    );
}

#[tokio::test]
async fn dns_results_are_filtered_by_policy() {
    // localhost resolves to loopback addresses, none of which production allows.
    assert!(
        resolve_filtered("localhost", &FetchPolicy::production())
            .await
            .is_err()
    );
    let ok = resolve_filtered("localhost", &FetchPolicy::loopback_only_for_tests(vec![80]))
        .await
        .unwrap();
    assert!(!ok.is_empty() && ok.iter().all(|a| a.ip().is_ipv4()));
}

/// M1: a *hostname* (not a literal) that resolves to loopback must be refused by the
/// Fetcher's configured resolver, end to end. DNS is stubbed so the test is hermetic.
#[tokio::test]
async fn fetcher_resolver_blocks_hostname_resolving_to_loopback() {
    use std::net::{IpAddr, Ipv4Addr};
    let (port, _h) = serve().await;
    let host = "rebind.example";
    let dns = [(host.to_string(), vec![IpAddr::V4(Ipv4Addr::LOCALHOST)])];
    let target = Url::parse(&format!("http://{host}:{port}/ok")).unwrap();

    // Production address rules (only the port is opened): resolver must block.
    let f = Fetcher::with_static_dns_for_tests(
        FetchPolicy::production_with_ports_for_tests(vec![port]),
        dns.clone(),
    )
    .unwrap();
    assert_eq!(
        f.fetch(&target).await.unwrap_err(),
        FetchError::Policy(PolicyError::Address)
    );

    // Positive control: same hostname + stub DNS succeeds when loopback is excepted,
    // proving the request really went through the stubbed resolver to the server.
    let f =
        Fetcher::with_static_dns_for_tests(FetchPolicy::loopback_only_for_tests(vec![port]), dns)
            .unwrap();
    assert!(f.fetch(&target).await.unwrap().html.contains("hello"));
}
