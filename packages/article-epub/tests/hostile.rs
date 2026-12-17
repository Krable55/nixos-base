//! Hostile-input regressions. The security boundary is the killable, rlimited
//! `article-epub-extract` worker, not any hand-written scan: every shape here must
//! come back as an article failure (never a hang, abort or OOM of the parent).
use article_epub::extract::{Article, ExtractError};
use article_epub::worker::{Extractor, WorkerLimits};
use std::sync::Arc;
use std::time::{Duration, Instant};
use tokio::sync::Semaphore;
use url::Url;

fn url() -> Url {
    Url::parse("https://example.com/a").unwrap()
}

fn limits() -> WorkerLimits {
    WorkerLimits {
        cpu_seconds: 4,
        wall_timeout: Duration::from_secs(8),
        ..WorkerLimits::default()
    }
}

fn extractor() -> Extractor {
    Extractor::with_command_for_tests(
        env!("CARGO_BIN_EXE_article-epub-extract").into(),
        vec![],
        limits(),
    )
}

fn prose() -> String {
    (0..8).map(|i| format!("<p>paragraph {i}: the quick brown fox jumps over the lazy dog, again and again, with commas, clauses, and enough words to look like prose.</p>")).collect()
}

async fn run(html: &str) -> (Result<Article, ExtractError>, Duration) {
    let sem = Arc::new(Semaphore::new(1));
    let permit = sem.clone().acquire_owned().await.unwrap();
    let t = Instant::now();
    let r = extractor().extract(html, &url(), permit).await;
    let el = t.elapsed();
    // The permit is back once extract() returns: the child is dead and reaped.
    assert_eq!(sem.available_permits(), 1, "permit not released");
    (r, el)
}

async fn assert_fails_bounded(name: &str, html: String) {
    let (r, el) = run(&html).await;
    assert!(r.is_err(), "{name}: expected failure, got {r:?}");
    assert!(el < Duration::from_secs(12), "{name}: took {el:?}");
}

#[tokio::test]
async fn documented_close_bracket_script_bypass_is_contained() {
    // `</ ` is a bogus comment, so the <script> that follows is *not* raw text for the
    // tokenizer and the 80k divs are real nesting.
    let divs = "<div>".repeat(80_000);
    assert_fails_bounded("</ <script>", format!("<html><body></ <script>{divs}")).await;
}

#[tokio::test]
async fn scriptx_and_foreign_state_variants_are_contained() {
    let divs = "<div>".repeat(80_000);
    let cases = [
        ("scriptx", format!("<body><scriptx>{divs}")),
        ("svg script", format!("<body><svg><script>{divs}")),
        ("math script", format!("<body><math><script>{divs}")),
        (
            "svg closed then script",
            format!("<body><svg></svg><script>{divs}"),
        ),
        ("svg title", format!("<body><svg><title><script>{divs}")),
        ("textarea-ish", format!("<body></ <textarea>{divs}")),
        (
            "plaintext after bogus",
            format!("<body></ <plaintext>{divs}"),
        ),
        ("foreignObject", format!("<body><svg><foreignObject>{divs}")),
    ];
    let all = cases.into_iter().map(|(n, h)| assert_fails_bounded(n, h));
    futures_util::future::join_all(all).await;
}

#[tokio::test]
async fn two_hundred_thousand_attributes_are_contained() {
    let attrs: String = (0..200_000).map(|i| format!(" a{i}=1")).collect();
    assert_fails_bounded("attrs", format!("<html><body><div{attrs}>x</div>")).await;
}

#[tokio::test]
async fn formatting_element_memory_case_is_contained() {
    // ~68KB of misnested formatting elements (adoption-agency / reconstruct-formatting).
    let html = format!("<body>{}", "<b><p>".repeat(11_000));
    assert!(html.len() < 70_000);
    let (r, el) = run(&html).await;
    assert!(r.is_err(), "{r:?}");
    assert!(el < Duration::from_secs(12), "{el:?}");
}

#[tokio::test]
async fn truncated_quoted_attribute_is_contained() {
    let html = format!("<html><body><div a=\"{}", "x".repeat(70_000));
    assert_fails_bounded("truncated attr", html).await;
}

#[tokio::test]
async fn deep_documents_fail() {
    assert_fails_bounded(
        "100k deep i",
        format!(
            "<html><body>{}x{}",
            "<i>".repeat(100_000),
            "</i>".repeat(100_000)
        ),
    )
    .await;
    assert_fails_bounded(
        "100k open div",
        format!("<body>{}", "<div>".repeat(100_000)),
    )
    .await;
    assert_fails_bounded(
        "20k nested b",
        format!(
            "<html><body><article>{}{}deep{}</article></body></html>",
            prose(),
            "<b>".repeat(20_000),
            "</b>".repeat(20_000)
        ),
    )
    .await;
}

#[tokio::test]
async fn excessive_node_count_fails() {
    assert_fails_bounded(
        "nodes",
        format!(
            "<html><body><article>{}</article></body></html>",
            "<span>x</span>".repeat(120_000)
        ),
    )
    .await;
}

#[tokio::test]
async fn legitimate_shapes_the_old_prescan_rejected_are_accepted() {
    // 700 unclosed <p>: real depth is 1, the heuristic counted 700.
    let unclosed: String = (0..700)
        .map(|i| format!("<p>Unclosed paragraph {i}: the quick brown fox jumps over the lazy dog, with commas, clauses and enough words"))
        .collect();
    let (r, _) = run(&format!(
        "<html><body><article>{unclosed}</article></body></html>"
    ))
    .await;
    assert!(r.is_ok(), "unclosed p: {r:?}");

    // Thousands of self-closing SVG paths: real depth is 2.
    let paths = "<path d=\"M0 0L1 1\"/>".repeat(3_000);
    let (r, _) = run(&format!(
        "<html><body><svg>{paths}</svg><article>{}</article></body></html>",
        prose()
    ))
    .await;
    assert!(r.is_ok(), "svg paths: {r:?}");
}

#[tokio::test]
async fn depth_just_over_limit_fails_and_just_under_is_accepted() {
    use article_epub::extract::MAX_DOM_DEPTH;
    let wrap = |d: usize| {
        format!(
            "<html><body>{}{}{}</body></html>",
            "<div>".repeat(d),
            prose(),
            "</div>".repeat(d)
        )
    };
    let (ok, _) = run(&wrap(MAX_DOM_DEPTH - 10)).await;
    assert!(ok.is_ok(), "{ok:?}");
    let (bad, _) = run(&wrap(MAX_DOM_DEPTH + 10)).await;
    assert!(matches!(bad, Err(ExtractError::TooComplex)), "{bad:?}");
}
