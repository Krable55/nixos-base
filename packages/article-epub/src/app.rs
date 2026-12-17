//! HTTP API.
use crate::digest;
use crate::epub::build_epub;
use crate::fetch::{FetchError, Fetcher};
use crate::policy::{FetchPolicy, redacted_url};
use crate::worker::Extractor;
use axum::{
    Json, Router,
    body::Bytes,
    extract::{DefaultBodyLimit, State},
    http::{HeaderMap, HeaderValue, StatusCode, header},
    response::{IntoResponse, Response},
    routing::{get, post},
};
use serde::Deserialize;
use serde_json::json;
use std::sync::Arc;
use tokio::sync::Semaphore;
use url::Url;

pub const MAX_URLS: usize = 30;
pub const MAX_TITLE_CHARS: usize = 200;
pub const MAX_BODY_BYTES: usize = 64 * 1024;

#[derive(Clone)]
struct AppState {
    fetcher: Arc<Fetcher>,
    extractor: Arc<Extractor>,
    sem: Arc<Semaphore>,
    inflight: Arc<Semaphore>,
    policy: FetchPolicy,
}

#[derive(Deserialize)]
struct DigestRequest {
    title: String,
    urls: Vec<String>,
}

pub fn router(policy: FetchPolicy, extractor: Extractor) -> Result<Router, FetchError> {
    let state = AppState {
        fetcher: Arc::new(Fetcher::new(policy.clone())?),
        extractor: Arc::new(extractor),
        sem: Arc::new(Semaphore::new(policy.concurrency.max(1))),
        inflight: Arc::new(Semaphore::new(policy.max_inflight_digests.max(1))),
        policy,
    };
    Ok(Router::new()
        .route("/healthz", get(|| async { "ok" }))
        .route("/v1/digests", post(create_digest))
        .layer(DefaultBodyLimit::max(MAX_BODY_BYTES))
        .with_state(state))
}

fn error(status: StatusCode, msg: impl Into<String>) -> Response {
    (status, Json(json!({ "error": msg.into() }))).into_response()
}

fn bad(msg: impl Into<String>) -> Response {
    error(StatusCode::BAD_REQUEST, msg)
}

fn parse_request(body: &[u8]) -> Result<(String, Vec<Url>), Response> {
    // serde's messages can quote the offending value (and URLs may carry credentials),
    // so only the position is reported.
    let req: DigestRequest = serde_json::from_slice(body).map_err(|e| {
        bad(format!(
            "invalid JSON body (line {}, column {})",
            e.line(),
            e.column()
        ))
    })?;
    let title = req.title.trim().to_owned();
    if title.is_empty()
        || title.chars().count() > MAX_TITLE_CHARS
        || title.chars().any(char::is_control)
    {
        return Err(bad(format!(
            "title must be 1-{MAX_TITLE_CHARS} characters with no control characters"
        )));
    }
    if req.urls.is_empty() || req.urls.len() > MAX_URLS {
        return Err(bad(format!("urls must contain 1-{MAX_URLS} entries")));
    }
    let urls = req
        .urls
        .iter()
        .enumerate()
        .map(|(i, s)| {
            let n = i + 1;
            let Ok(u) = Url::parse(s.trim()) else {
                return Err(bad(format!("urls[{n}] is not an absolute http(s) URL")));
            };
            if !matches!(u.scheme(), "http" | "https") || u.host().is_none() {
                return Err(bad(format!("urls[{n}] is not an absolute http(s) URL")));
            }
            if !u.username().is_empty() || u.password().is_some() {
                return Err(bad(format!(
                    "urls[{n}] ({}) must not contain credentials",
                    redacted_url(&u)
                )));
            }
            Ok(u)
        })
        .collect::<Result<Vec<_>, _>>()?;
    Ok((title, urls))
}

fn slug(title: &str) -> String {
    let s: String = title
        .chars()
        .map(|c| {
            if c.is_ascii_alphanumeric() {
                c.to_ascii_lowercase()
            } else {
                '-'
            }
        })
        .collect();
    let s = s
        .split('-')
        .filter(|p| !p.is_empty())
        .collect::<Vec<_>>()
        .join("-");
    if s.is_empty() {
        "digest".into()
    } else {
        s.chars().take(60).collect()
    }
}

fn is_json(headers: &HeaderMap) -> bool {
    let Some(ct) = headers
        .get(header::CONTENT_TYPE)
        .and_then(|v| v.to_str().ok())
    else {
        return false;
    };
    let mime = ct
        .split(';')
        .next()
        .unwrap_or("")
        .trim()
        .to_ascii_lowercase();
    mime == "application/json" || (mime.starts_with("application/") && mime.ends_with("+json"))
}

async fn create_digest(State(st): State<AppState>, headers: HeaderMap, body: Bytes) -> Response {
    if !is_json(&headers) {
        return error(
            StatusCode::UNSUPPORTED_MEDIA_TYPE,
            "Content-Type must be application/json",
        );
    }
    let (title, urls) = match parse_request(&body) {
        Ok(v) => v,
        Err(r) => return r,
    };
    // Single-flight cap: refuse rather than queue unbounded digest jobs.
    let Ok(_slot) = st.inflight.clone().try_acquire_owned() else {
        let mut r = error(
            StatusCode::SERVICE_UNAVAILABLE,
            "too many digests in progress; retry shortly",
        );
        r.headers_mut()
            .insert(header::RETRY_AFTER, HeaderValue::from_static("5"));
        return r;
    };
    let deadline = tokio::time::Instant::now() + st.policy.request_deadline;
    let out = digest::collect(
        st.fetcher.clone(),
        st.extractor.clone(),
        st.sem.clone(),
        urls,
        deadline,
    )
    .await;
    if out.chapters.is_empty() {
        let failures: Vec<_> = out
            .failures
            .iter()
            .map(|f| json!({"url": f.url, "reason": f.reason}))
            .collect();
        let mut r = (
            StatusCode::UNPROCESSABLE_ENTITY,
            Json(
                json!({"error": "no article could be fetched and extracted", "failures": failures}),
            ),
        )
            .into_response();
        r.headers_mut()
            .insert("x-digest-succeeded", HeaderValue::from(0usize));
        r.headers_mut()
            .insert("x-digest-failures", HeaderValue::from(out.failures.len()));
        return r;
    }
    let (succeeded, failed) = (out.chapters.len(), out.failures.len());
    let (title2, chapters, failures) = (title.clone(), out.chapters, out.failures);
    let epub = match tokio::task::spawn_blocking(move || build_epub(&title2, &chapters, &failures))
        .await
    {
        Ok(Ok(b)) => b,
        _ => return error(StatusCode::INTERNAL_SERVER_ERROR, "failed to build EPUB"),
    };
    let mut resp = (StatusCode::OK, epub).into_response();
    let h = resp.headers_mut();
    h.insert(
        header::CONTENT_TYPE,
        HeaderValue::from_static("application/epub+zip"),
    );
    h.insert(
        header::CONTENT_DISPOSITION,
        HeaderValue::from_str(&format!("attachment; filename=\"{}.epub\"", slug(&title)))
            .expect("ascii slug"),
    );
    h.insert("x-digest-succeeded", HeaderValue::from(succeeded));
    h.insert("x-digest-failures", HeaderValue::from(failed));
    resp
}
