//! Extraction stays inside the concurrency budget and dies with its request.
use article_epub::{
    digest,
    fetch::Fetcher,
    policy::FetchPolicy,
    worker::{Extractor, WorkerLimits},
};
use axum::{Router, http::header, routing::get};
use std::sync::Arc;
use std::time::{Duration, Instant};
use tokio::sync::Semaphore;
use url::Url;

fn prose() -> String {
    (0..8).map(|i| format!("<p>paragraph {i}: the quick brown fox jumps over the lazy dog, again and again, with commas, clauses, and enough words to look like prose.</p>")).collect()
}

async fn serve(heavy: String) -> u16 {
    let ok = format!("<html><body><article>{}</article></body></html>", prose());
    let app = Router::new()
        .route(
            "/heavy",
            get(move || {
                let h = heavy.clone();
                async move { ([(header::CONTENT_TYPE, "text/html")], h) }
            }),
        )
        .route(
            "/ok",
            get(move || {
                let h = ok.clone();
                async move { ([(header::CONTENT_TYPE, "text/html")], h) }
            }),
        );
    let l = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let port = l.local_addr().unwrap().port();
    tokio::spawn(async move { axum::serve(l, app).await.unwrap() });
    port
}

fn real_worker() -> Arc<Extractor> {
    Arc::new(Extractor::with_command_for_tests(
        env!("CARGO_BIN_EXE_article-epub-extract").into(),
        vec![],
        WorkerLimits::default(),
    ))
}

async fn permits_return(sem: &Semaphore, n: usize, within: Duration) {
    let t = Instant::now();
    while sem.available_permits() != n {
        assert!(
            t.elapsed() < within,
            "permit not released within {within:?}"
        );
        tokio::time::sleep(Duration::from_millis(25)).await;
    }
}

#[tokio::test]
async fn deadline_kills_the_worker_and_returns_the_permit() {
    let heavy = format!("<html><body>{}", "<div><p>x</p></div>".repeat(60_000));
    let port = serve(heavy).await;
    let fetcher = Arc::new(Fetcher::new(FetchPolicy::loopback_only_for_tests(vec![port])).unwrap());
    let sem = Arc::new(Semaphore::new(1));
    let url = Url::parse(&format!("http://127.0.0.1:{port}/heavy")).unwrap();
    let deadline = tokio::time::Instant::now() + Duration::from_millis(500);
    let out = digest::collect(fetcher, real_worker(), sem.clone(), vec![url], deadline).await;
    assert_eq!(out.failures.len(), 1);
    assert!(
        out.failures[0].reason.contains("deadline"),
        "{}",
        out.failures[0].reason
    );
    // Not detached: the child is killed, so the slot comes back promptly.
    permits_return(&sem, 1, Duration::from_secs(5)).await;
}

#[cfg(unix)]
#[tokio::test]
async fn dropping_collect_kills_children_and_does_not_starve_later_requests() {
    let port = serve(String::new()).await;
    let fetcher = Arc::new(Fetcher::new(FetchPolicy::loopback_only_for_tests(vec![port])).unwrap());
    let sem = Arc::new(Semaphore::new(1));
    let pidfile = std::env::temp_dir().join(format!("ae-collect-{}", std::process::id()));
    let _ = std::fs::remove_file(&pidfile);
    let hang = Arc::new(Extractor::with_command_for_tests(
        "/bin/sh".into(),
        vec![
            "-c".into(),
            format!("echo $$ > {}; exec sleep 30", pidfile.display()).into(),
        ],
        WorkerLimits::default(),
    ));
    let url = Url::parse(&format!("http://127.0.0.1:{port}/ok")).unwrap();
    let far = tokio::time::Instant::now() + Duration::from_secs(60);
    // Simulates a client disconnect: the handler future is dropped mid-extraction.
    let r = tokio::time::timeout(
        Duration::from_millis(800),
        digest::collect(fetcher.clone(), hang, sem.clone(), vec![url.clone()], far),
    )
    .await;
    assert!(r.is_err(), "collect should still be running");
    let pid: i32 = std::fs::read_to_string(&pidfile)
        .unwrap()
        .trim()
        .parse()
        .unwrap();
    permits_return(&sem, 1, Duration::from_secs(5)).await;
    let alive = std::process::Command::new("kill")
        .args(["-0", &pid.to_string()])
        .stderr(std::process::Stdio::null())
        .status()
        .unwrap()
        .success();
    assert!(!alive, "worker {pid} survived cancellation");
    // A later request on the same single-permit semaphore completes.
    let t = Instant::now();
    let out = digest::collect(fetcher, real_worker(), sem.clone(), vec![url], far).await;
    assert_eq!(
        out.chapters.len(),
        1,
        "{:?}",
        out.failures.first().map(|f| &f.reason)
    );
    assert!(t.elapsed() < Duration::from_secs(10));
}
