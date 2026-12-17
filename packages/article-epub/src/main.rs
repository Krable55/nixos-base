use article_epub::{app::router, policy::FetchPolicy, worker::Extractor};
use std::{net::SocketAddr, time::Duration};

fn env_parse<T: std::str::FromStr>(key: &str, default: T) -> T {
    std::env::var(key)
        .ok()
        .and_then(|v| v.parse().ok())
        .unwrap_or(default)
}

#[tokio::main]
async fn main() {
    // Production policy only; tunables may tighten or loosen limits, never the address rules.
    let mut policy = FetchPolicy::production();
    policy.max_redirects = env_parse("ARTICLE_EPUB_MAX_REDIRECTS", policy.max_redirects).min(10);
    policy.max_bytes =
        env_parse("ARTICLE_EPUB_MAX_RESPONSE_BYTES", policy.max_bytes).min(16 * 1024 * 1024);
    policy.article_timeout =
        Duration::from_secs(env_parse("ARTICLE_EPUB_ARTICLE_TIMEOUT_SECS", 15));
    policy.request_deadline =
        Duration::from_secs(env_parse("ARTICLE_EPUB_REQUEST_DEADLINE_SECS", 90));
    policy.concurrency = env_parse("ARTICLE_EPUB_CONCURRENCY", policy.concurrency).clamp(1, 16);
    policy.max_inflight_digests = env_parse(
        "ARTICLE_EPUB_MAX_INFLIGHT_DIGESTS",
        policy.max_inflight_digests,
    )
    .clamp(1, 16);

    let bind: SocketAddr = env_parse("ARTICLE_EPUB_BIND", "0.0.0.0:8080".parse().unwrap());
    let extractor = Extractor::beside_current_exe().expect("locate article-epub-extract worker");
    let app = router(policy, extractor).expect("build router");
    let listener = tokio::net::TcpListener::bind(bind).await.expect("bind");
    eprintln!("article-epub listening on {bind}");
    axum::serve(listener, app)
        .with_graceful_shutdown(shutdown_signal())
        .await
        .expect("serve");
}

/// Resolves on Ctrl-C (SIGINT) or, on Unix, SIGTERM (what container runtimes send).
async fn shutdown_signal() {
    let ctrl_c = async {
        let _ = tokio::signal::ctrl_c().await;
    };
    #[cfg(unix)]
    {
        use tokio::signal::unix::{SignalKind, signal};
        match signal(SignalKind::terminate()) {
            Ok(mut term) => tokio::select! {
                _ = ctrl_c => {},
                _ = term.recv() => {},
            },
            Err(_) => ctrl_c.await,
        }
    }
    #[cfg(not(unix))]
    ctrl_c.await;
}
