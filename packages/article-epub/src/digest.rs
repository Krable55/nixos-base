//! Fetch → extract → assemble, preserving input order.
use crate::epub::{Chapter, Failure};
use crate::fetch::Fetcher;
use crate::policy::redacted_url;
use crate::worker::Extractor;
use std::sync::Arc;
use tokio::sync::Semaphore;
use tokio::task::JoinSet;
use tokio::time::Instant;
use url::Url;

pub struct DigestOutcome {
    pub chapters: Vec<Chapter>,
    pub failures: Vec<Failure>,
}

async fn one(
    fetcher: Arc<Fetcher>,
    extractor: Arc<Extractor>,
    sem: Arc<Semaphore>,
    url: Url,
) -> Result<Chapter, String> {
    let permit = sem
        .acquire_owned()
        .await
        .map_err(|_| "shutting down".to_string())?;
    let fetched = fetcher.fetch(&url).await.map_err(|e| e.to_string())?;
    // The permit moves into the extractor, which holds it until the child process is
    // dead and reaped (also when this task is aborted).
    let article = extractor
        .extract(&fetched.html, &fetched.final_url, permit)
        .await
        .map_err(|e| e.to_string())?;
    Ok(Chapter {
        title: article.title,
        source_url: redacted_url(&url),
        byline: article.byline,
        body_xhtml: article.body_xhtml,
    })
}

/// `sem` is shared across requests and bounds total in-flight fetches and extractions.
/// All work lives in one `JoinSet`: dropping this future (client disconnect) or hitting
/// the deadline aborts every task, which kills their worker children.
pub async fn collect(
    fetcher: Arc<Fetcher>,
    extractor: Arc<Extractor>,
    sem: Arc<Semaphore>,
    urls: Vec<Url>,
    deadline: Instant,
) -> DigestOutcome {
    let mut set = JoinSet::new();
    let mut ids = std::collections::HashMap::new();
    for (i, u) in urls.iter().enumerate() {
        let h = set.spawn(one(
            fetcher.clone(),
            extractor.clone(),
            sem.clone(),
            u.clone(),
        ));
        ids.insert(h.id(), i);
    }
    let mut results: Vec<Option<Result<Chapter, String>>> = (0..urls.len()).map(|_| None).collect();
    loop {
        match tokio::time::timeout_at(deadline, set.join_next_with_id()).await {
            Ok(None) => break,
            Ok(Some(Ok((id, r)))) => results[ids[&id]] = Some(r),
            Ok(Some(Err(e))) => results[ids[&e.id()]] = Some(Err("internal error".into())),
            Err(_) => {
                set.abort_all();
                // Wait for the aborted tasks to be dropped so their children are killed.
                while set.join_next().await.is_some() {}
                break;
            }
        }
    }
    let mut chapters = Vec::new();
    let mut failures = Vec::new();
    for (url, r) in urls.iter().zip(results) {
        match r {
            Some(Ok(ch)) => chapters.push(ch),
            Some(Err(reason)) => failures.push(Failure {
                url: redacted_url(url),
                reason,
            }),
            None => failures.push(Failure {
                url: redacted_url(url),
                reason: "request deadline exceeded".into(),
            }),
        }
    }
    DigestOutcome { chapters, failures }
}
