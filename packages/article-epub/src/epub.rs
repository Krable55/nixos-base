//! EPUB 3 assembly.
use epub_builder::{EpubBuilder, EpubContent, EpubVersion, ReferenceType, ZipLibrary};

#[derive(Debug, Clone)]
pub struct Chapter {
    pub title: String,
    pub source_url: String,
    pub byline: Option<String>,
    pub body_xhtml: String,
}

#[derive(Debug, Clone)]
pub struct Failure {
    pub url: String,
    pub reason: String,
}

#[derive(Debug, thiserror::Error)]
pub enum EpubError {
    #[error("epub generation failed: {0}")]
    Build(String),
}

/// Remove characters that are illegal in XML 1.0.
pub fn xml_safe(s: &str) -> String {
    s.chars()
        .filter(|&c| matches!(c, '\t' | '\n' | '\r' | '\u{20}'..='\u{D7FF}' | '\u{E000}'..='\u{FFFD}' | '\u{10000}'..='\u{10FFFF}'))
        .collect()
}

fn esc(s: &str) -> String {
    xml_safe(s)
        .replace('&', "&amp;")
        .replace('<', "&lt;")
        .replace('>', "&gt;")
        .replace('"', "&quot;")
}

fn page(title: &str, inner: &str) -> String {
    format!(
        "<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<!DOCTYPE html>\n<html xmlns=\"http://www.w3.org/1999/xhtml\" xmlns:epub=\"http://www.idpf.org/2007/ops\" lang=\"en\" xml:lang=\"en\"><head><meta charset=\"utf-8\"/><title>{}</title></head><body>{}</body></html>",
        esc(title),
        inner
    )
}

fn chapter_page(c: &Chapter) -> String {
    let byline = c
        .byline
        .as_deref()
        .map(|b| format!("<p class=\"byline\"><em>By {}</em></p>", esc(b)))
        .unwrap_or_default();
    let url = esc(&c.source_url);
    page(
        &c.title,
        &format!(
            "<h1>{}</h1>{byline}<p class=\"source\">Source: <a href=\"{url}\">{url}</a></p><hr/>{}",
            esc(&c.title),
            xml_safe(&c.body_xhtml)
        ),
    )
}

fn failures_page(failures: &[Failure]) -> String {
    let items: String = failures
        .iter()
        .map(|f| {
            let u = esc(&f.url);
            format!(
                "<li><a href=\"{u}\">{u}</a> &#8212; {}</li>",
                esc(&f.reason)
            )
        })
        .collect();
    page(
        "Not included",
        &format!(
            "<h1>Not included</h1><p>These links could not be added to this digest:</p><ul>{items}</ul>"
        ),
    )
}

pub fn build_epub(
    title: &str,
    chapters: &[Chapter],
    failures: &[Failure],
) -> Result<Vec<u8>, EpubError> {
    let err = |e: epub_builder::Error| EpubError::Build(e.to_string());
    let zip = ZipLibrary::new().map_err(err)?;
    let mut b = EpubBuilder::new(zip).map_err(err)?;
    b.epub_version(EpubVersion::V30);
    b.metadata("title", xml_safe(title)).map_err(err)?;
    b.metadata("lang", "en").map_err(err)?;
    b.metadata("generator", "article-epub").map_err(err)?;
    let mut n = 0;
    for c in chapters {
        n += 1;
        b.add_content(
            EpubContent::new(format!("chapter_{n}.xhtml"), chapter_page(c).as_bytes())
                .title(xml_safe(&c.title))
                .reftype(ReferenceType::Text),
        )
        .map_err(err)?;
    }
    if !failures.is_empty() {
        n += 1;
        b.add_content(
            EpubContent::new(
                format!("chapter_{n}.xhtml"),
                failures_page(failures).as_bytes(),
            )
            .title("Not included")
            .reftype(ReferenceType::Text),
        )
        .map_err(err)?;
    }
    let mut out = Vec::new();
    b.generate(&mut out).map_err(err)?;
    Ok(out)
}
