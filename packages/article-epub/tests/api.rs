use article_epub::app::router;
use article_epub::policy::FetchPolicy;
use axum::{
    Router,
    body::Body,
    extract::State,
    http::{Request, StatusCode, header},
    routing::get,
};
use http_body_util::BodyExt;
use std::io::Read;
use std::sync::{
    Arc,
    atomic::{AtomicUsize, Ordering},
};
use std::time::Duration;
use tower::ServiceExt;

fn para(tag: &str) -> String {
    (0..8).map(|i| format!("<p>{tag} paragraph {i}: the quick brown fox jumps over the lazy dog, again and again, with commas, clauses, and enough words to look like prose.</p>")).collect()
}

fn article_html(tag: &str) -> String {
    format!(
        "<html><head><title>Title {tag}</title><meta name=\"author\" content=\"Writer {tag}\"></head><body><nav><a href=\"/\">menu</a></nav><article><h1>Headline {tag}</h1>{}</article></body></html>",
        para(tag)
    )
}

#[derive(Clone, Default)]
struct Gauge {
    now: Arc<AtomicUsize>,
    max: Arc<AtomicUsize>,
}

async fn serve() -> (u16, Gauge) {
    let g = Gauge::default();
    let app = Router::new()
        .route(
            "/a/{tag}",
            get(
                |axum::extract::Path(tag): axum::extract::Path<String>| async move {
                    ([(header::CONTENT_TYPE, "text/html")], article_html(&tag))
                },
            ),
        )
        .route(
            "/slowfirst",
            get(|| async {
                tokio::time::sleep(Duration::from_millis(400)).await;
                (
                    [(header::CONTENT_TYPE, "text/html")],
                    article_html("slowfirst"),
                )
            }),
        )
        .route(
            "/hang",
            get(|| async {
                tokio::time::sleep(Duration::from_secs(10)).await;
                ([(header::CONTENT_TYPE, "text/html")], article_html("hang"))
            }),
        )
        .route(
            "/gauge",
            get(|State(g): State<Gauge>| async move {
                let n = g.now.fetch_add(1, Ordering::SeqCst) + 1;
                g.max.fetch_max(n, Ordering::SeqCst);
                tokio::time::sleep(Duration::from_millis(150)).await;
                g.now.fetch_sub(1, Ordering::SeqCst);
                ([(header::CONTENT_TYPE, "text/html")], article_html("gauge"))
            }),
        )
        .route(
            "/empty",
            get(|| async {
                (
                    [(header::CONTENT_TYPE, "text/html")],
                    "<html><body></body></html>",
                )
            }),
        )
        .route("/404", get(|| async { StatusCode::NOT_FOUND }))
        .with_state(g.clone());
    let l = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let port = l.local_addr().unwrap().port();
    tokio::spawn(async move { axum::serve(l, app).await.unwrap() });
    (port, g)
}

fn extractor() -> article_epub::worker::Extractor {
    article_epub::worker::Extractor::with_command_for_tests(
        env!("CARGO_BIN_EXE_article-epub-extract").into(),
        vec![],
        Default::default(),
    )
}

fn app(port: u16, tweak: impl FnOnce(&mut FetchPolicy)) -> Router {
    let mut p = FetchPolicy::loopback_only_for_tests(vec![port]);
    tweak(&mut p);
    router(p, extractor()).unwrap()
}

async fn post(
    app: &Router,
    body: serde_json::Value,
) -> (StatusCode, axum::http::HeaderMap, Vec<u8>) {
    post_raw(app, "application/json", body.to_string()).await
}

async fn post_raw(
    app: &Router,
    ct: &str,
    body: String,
) -> (StatusCode, axum::http::HeaderMap, Vec<u8>) {
    let req = Request::post("/v1/digests")
        .header(header::CONTENT_TYPE, ct)
        .body(Body::from(body))
        .unwrap();
    let resp = app.clone().oneshot(req).await.unwrap();
    let (parts, body) = resp.into_parts();
    (
        parts.status,
        parts.headers,
        body.collect().await.unwrap().to_bytes().to_vec(),
    )
}

fn u(port: u16, path: &str) -> String {
    format!("http://127.0.0.1:{port}{path}")
}

fn chapters(epub: Vec<u8>) -> Vec<(String, String)> {
    let mut z = zip::ZipArchive::new(std::io::Cursor::new(epub)).expect("epub is a zip");
    let mut v = Vec::new();
    for i in 1.. {
        let name = format!("OEBPS/chapter_{i}.xhtml");
        let Ok(mut f) = z.by_name(&name) else { break };
        let mut s = String::new();
        f.read_to_string(&mut s).unwrap();
        v.push((name, s));
    }
    v
}

#[tokio::test]
async fn healthz() {
    let (port, _) = serve().await;
    let r = app(port, |_| {})
        .oneshot(Request::get("/healthz").body(Body::empty()).unwrap())
        .await
        .unwrap();
    assert_eq!(r.status(), StatusCode::OK);
}

#[tokio::test]
async fn builds_digest_in_input_order_even_when_first_is_slow() {
    let (port, _) = serve().await;
    let urls = [
        u(port, "/slowfirst"),
        u(port, "/a/two"),
        u(port, "/a/three"),
    ];
    let (st, h, body) = post(
        &app(port, |_| {}),
        serde_json::json!({"title": "Morning Reads", "urls": urls}),
    )
    .await;
    assert_eq!(st, StatusCode::OK, "{}", String::from_utf8_lossy(&body));
    assert_eq!(h[header::CONTENT_TYPE], "application/epub+zip");
    assert!(
        h[header::CONTENT_DISPOSITION]
            .to_str()
            .unwrap()
            .contains("morning-reads.epub")
    );
    assert_eq!(h["x-digest-succeeded"], "3");
    assert_eq!(h["x-digest-failures"], "0");
    let ch = chapters(body);
    assert_eq!(ch.len(), 3);
    assert!(
        ch[0].1.contains("slowfirst paragraph")
            && ch[1].1.contains("two paragraph")
            && ch[2].1.contains("three paragraph")
    );
    assert!(ch[1].1.contains(&u(port, "/a/two")), "source URL present");
    assert!(ch[1].1.contains("Writer two"), "byline present");
}

#[tokio::test]
async fn partial_failure_still_returns_digest_with_not_included_chapter() {
    let (port, _) = serve().await;
    let urls = [
        u(port, "/a/one"),
        u(port, "/404"),
        u(port, "/empty"),
        u(port, "/a/four"),
        "http://127.0.0.2/x".to_string(),
    ];
    let (st, h, body) = post(
        &app(port, |_| {}),
        serde_json::json!({"title": "T", "urls": urls}),
    )
    .await;
    assert_eq!(st, StatusCode::OK);
    assert_eq!(h["x-digest-succeeded"], "2");
    assert_eq!(h["x-digest-failures"], "3");
    let ch = chapters(body);
    assert_eq!(ch.len(), 3);
    assert!(ch[0].1.contains("one paragraph") && ch[1].1.contains("four paragraph"));
    let last = &ch[2].1;
    assert!(last.contains("Not included"));
    assert!(last.contains(&u(port, "/404")) && last.contains("404"));
    assert!(last.contains(&u(port, "/empty")) && last.contains("readable"));
    assert!(last.contains("http://127.0.0.2/x"));
}

#[tokio::test]
async fn all_failures_is_422_json() {
    let (port, _) = serve().await;
    let (st, h, body) = post(
        &app(port, |_| {}),
        serde_json::json!({"title": "T", "urls": [u(port, "/404"), u(port, "/empty")]}),
    )
    .await;
    assert_eq!(st, StatusCode::UNPROCESSABLE_ENTITY);
    assert!(
        h[header::CONTENT_TYPE]
            .to_str()
            .unwrap()
            .starts_with("application/json")
    );
    let v: serde_json::Value = serde_json::from_slice(&body).unwrap();
    assert!(v["error"].is_string());
    assert_eq!(v["failures"].as_array().unwrap().len(), 2);
    assert_eq!(v["failures"][0]["url"], u(port, "/404"));
    assert!(v["failures"][0]["reason"].is_string());
}

#[tokio::test]
async fn request_validation() {
    let (port, _) = serve().await;
    let a = app(port, |_| {});
    let ok = u(port, "/a/x");
    let thirty_one: Vec<_> = (0..31).map(|_| ok.clone()).collect();
    let thirty: Vec<_> = (0..30).map(|_| ok.clone()).collect();
    for (name, body) in [
        ("no urls", serde_json::json!({"title": "T", "urls": []})),
        (
            "31 urls",
            serde_json::json!({"title": "T", "urls": thirty_one}),
        ),
        (
            "ftp",
            serde_json::json!({"title": "T", "urls": ["ftp://example.com/x"]}),
        ),
        (
            "not a url",
            serde_json::json!({"title": "T", "urls": ["nonsense"]}),
        ),
        (
            "empty title",
            serde_json::json!({"title": "  ", "urls": [ok.clone()]}),
        ),
        ("missing title", serde_json::json!({"urls": [ok.clone()]})),
        (
            "long title",
            serde_json::json!({"title": "x".repeat(300), "urls": [ok.clone()]}),
        ),
        (
            "urls not array",
            serde_json::json!({"title": "T", "urls": ok.clone()}),
        ),
    ] {
        let (st, h, b) = post(&a, body).await;
        assert_eq!(
            st,
            StatusCode::BAD_REQUEST,
            "{name}: {}",
            String::from_utf8_lossy(&b)
        );
        assert!(
            h[header::CONTENT_TYPE]
                .to_str()
                .unwrap()
                .starts_with("application/json"),
            "{name}"
        );
        let v: serde_json::Value = serde_json::from_slice(&b).unwrap();
        assert!(v["error"].is_string(), "{name}");
    }
    let (st, _, _) = post_raw(&a, "application/json", "{not json".into()).await;
    assert_eq!(st, StatusCode::BAD_REQUEST);
    // exactly 30 is accepted
    let (st, h, _) = post(&a, serde_json::json!({"title": "T", "urls": thirty})).await;
    assert_eq!(st, StatusCode::OK);
    assert_eq!(h["x-digest-succeeded"], "30");
}

#[tokio::test]
async fn oversized_body_is_rejected() {
    let (port, _) = serve().await;
    let (st, _, _) = post(
        &app(port, |_| {}),
        serde_json::json!({"title": "x".repeat(200_000), "urls": [u(port, "/a/x")]}),
    )
    .await;
    assert!(
        st == StatusCode::PAYLOAD_TOO_LARGE || st == StatusCode::BAD_REQUEST,
        "{st}"
    );
}

#[tokio::test]
async fn concurrency_is_capped() {
    let (port, g) = serve().await;
    let urls: Vec<_> = (0..8).map(|_| u(port, "/gauge")).collect();
    let (st, _, _) = post(
        &app(port, |p| p.concurrency = 2),
        serde_json::json!({"title": "T", "urls": urls}),
    )
    .await;
    assert_eq!(st, StatusCode::OK);
    let max = g.max.load(Ordering::SeqCst);
    assert!(max >= 2, "should actually run in parallel, saw {max}");
    assert!(max <= 2, "cap exceeded: {max}");
}

#[tokio::test]
async fn request_deadline_returns_partial_digest() {
    let (port, _) = serve().await;
    let started = std::time::Instant::now();
    let urls = [u(port, "/a/fast"), u(port, "/hang")];
    let (st, h, body) = post(
        &app(port, |p| {
            p.article_timeout = Duration::from_secs(8);
            p.request_deadline = Duration::from_millis(600);
        }),
        serde_json::json!({"title": "T", "urls": urls}),
    )
    .await;
    assert!(
        started.elapsed() < Duration::from_secs(4),
        "deadline not enforced"
    );
    assert_eq!(st, StatusCode::OK);
    assert_eq!(h["x-digest-succeeded"], "1");
    assert_eq!(h["x-digest-failures"], "1");
    assert!(chapters(body).last().unwrap().1.contains("deadline"));
}

#[tokio::test]
async fn all_failures_422_carries_digest_headers() {
    let (port, _) = serve().await;
    let (st, h, _) = post(
        &app(port, |_| {}),
        serde_json::json!({"title": "T", "urls": [u(port, "/404"), u(port, "/empty")]}),
    )
    .await;
    assert_eq!(st, StatusCode::UNPROCESSABLE_ENTITY);
    assert_eq!(h["x-digest-succeeded"], "0");
    assert_eq!(h["x-digest-failures"], "2");
}

#[tokio::test]
async fn inflight_cap_returns_503_with_retry_after_instead_of_queueing() {
    let (port, _) = serve().await;
    let a = app(port, |p| {
        p.max_inflight_digests = 1;
        p.request_deadline = Duration::from_secs(2);
        p.article_timeout = Duration::from_secs(8);
    });
    let a2 = a.clone();
    let first = tokio::spawn(async move {
        post(
            &a2,
            serde_json::json!({"title": "T", "urls": [u(port, "/hang")]}),
        )
        .await
    });
    tokio::time::sleep(Duration::from_millis(300)).await;
    let t = std::time::Instant::now();
    let (st, h, b) = post(
        &a,
        serde_json::json!({"title": "T", "urls": [u(port, "/a/x")]}),
    )
    .await;
    assert_eq!(st, StatusCode::SERVICE_UNAVAILABLE);
    assert!(t.elapsed() < Duration::from_millis(500), "must not queue");
    assert!(h.contains_key(header::RETRY_AFTER));
    let v: serde_json::Value = serde_json::from_slice(&b).unwrap();
    assert!(v["error"].is_string());
    // Once the first finishes (422: its only URL hit the deadline), capacity returns.
    let (st1, _, _) = first.await.unwrap();
    assert_eq!(st1, StatusCode::UNPROCESSABLE_ENTITY);
    let (st, _, _) = post(
        &a,
        serde_json::json!({"title": "T", "urls": [u(port, "/a/x")]}),
    )
    .await;
    assert_eq!(st, StatusCode::OK);
}

#[tokio::test]
async fn content_type_is_enforced() {
    let (port, _) = serve().await;
    let a = app(port, |_| {});
    let body = serde_json::json!({"title": "T", "urls": [u(port, "/a/x")]}).to_string();
    for ct in ["text/plain", "application/x-www-form-urlencoded", ""] {
        let mut req = Request::post("/v1/digests");
        if !ct.is_empty() {
            req = req.header(header::CONTENT_TYPE, ct);
        }
        let r = a
            .clone()
            .oneshot(req.body(Body::from(body.clone())).unwrap())
            .await
            .unwrap();
        assert_eq!(r.status(), StatusCode::UNSUPPORTED_MEDIA_TYPE, "ct={ct:?}");
    }
    for ct in [
        "application/json",
        "Application/JSON; charset=utf-8",
        "application/vnd.api+json",
    ] {
        let (st, _, b) = post_raw(&a, ct, body.clone()).await;
        assert_eq!(
            st,
            StatusCode::OK,
            "ct={ct}: {}",
            String::from_utf8_lossy(&b)
        );
    }
}

#[tokio::test]
async fn url_credentials_are_rejected_and_never_echoed() {
    let (port, _) = serve().await;
    let a = app(port, |_| {});
    for (name, body) in [
        (
            "creds",
            serde_json::json!({"title": "T", "urls": ["https://alice:hunter2@example.com/x"]}),
        ),
        (
            "user only",
            serde_json::json!({"title": "T", "urls": ["https://hunter2@example.com/x"]}),
        ),
        (
            "unparseable with creds",
            serde_json::json!({"title": "T", "urls": ["http://alice:hunter2@/x"]}),
        ),
        (
            "wrong json type",
            serde_json::json!({"title": "T", "urls": "https://alice:hunter2@example.com/x"}),
        ),
        (
            "wrong scheme",
            serde_json::json!({"title": "T", "urls": ["ftp://alice:hunter2@example.com/x"]}),
        ),
    ] {
        let (st, _, b) = post(&a, body).await;
        let text = String::from_utf8_lossy(&b);
        assert_eq!(st, StatusCode::BAD_REQUEST, "{name}: {text}");
        assert!(!text.contains("hunter2"), "{name} leaked: {text}");
        assert!(!text.contains("alice"), "{name} leaked: {text}");
    }
}

#[tokio::test]
async fn query_and_fragment_are_redacted_from_sources_and_failures() {
    let (port, _) = serve().await;
    let a = app(port, |_| {});
    let ok = format!("{}?token=SECRET#frag", u(port, "/a/one"));
    let bad = format!("{}?token=SECRET#frag", u(port, "/404"));
    let (st, _, body) = post(
        &a,
        serde_json::json!({"title": "T", "urls": [ok, bad.clone()]}),
    )
    .await;
    assert_eq!(st, StatusCode::OK);
    for (name, page) in chapters(body) {
        assert!(
            !page.contains("SECRET") && !page.contains("#frag"),
            "{name}: {page}"
        );
    }
    let (st, _, body) = post(&a, serde_json::json!({"title": "T", "urls": [bad]})).await;
    assert_eq!(st, StatusCode::UNPROCESSABLE_ENTITY);
    let text = String::from_utf8_lossy(&body);
    assert!(
        !text.contains("SECRET") && text.contains(&u(port, "/404")),
        "{text}"
    );
}

#[tokio::test]
async fn control_characters_in_digest_title_are_rejected() {
    let (port, _) = serve().await;
    let a = app(port, |_| {});
    for t in ["a\nb", "a\u{7}b", "a\tb", "a\u{85}b", "a\r\nb", "a\u{0}b"] {
        let (st, _, b) = post(
            &a,
            serde_json::json!({"title": t, "urls": [u(port, "/a/x")]}),
        )
        .await;
        assert_eq!(
            st,
            StatusCode::BAD_REQUEST,
            "{t:?}: {}",
            String::from_utf8_lossy(&b)
        );
    }
}
