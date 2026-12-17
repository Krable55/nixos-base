//! Readable-article extraction, sanitising and XHTML serialisation.
use dom_query::{Document, NodeRef};
use dom_smoothie::Readability;
use std::collections::HashSet;
use std::time::{Duration, Instant};
use url::Url;

#[derive(Debug, Clone, PartialEq, Eq, serde::Serialize, serde::Deserialize)]
pub struct Article {
    pub title: String,
    pub byline: Option<String>,
    /// Well-formed XHTML fragment (no wrapper element).
    pub body_xhtml: String,
}

#[derive(Debug, thiserror::Error)]
pub enum ExtractError {
    #[error("no readable article content")]
    Unreadable,
    #[error("document too complex")]
    TooComplex,
    #[error("request deadline exceeded")]
    DeadlineExceeded,
    #[error("extraction timed out")]
    WorkerTimeout,
    #[error("extraction failed")]
    WorkerFailed,
    #[error("extraction output too large")]
    WorkerOutputTooLarge,
}

pub const MAX_DOM_DEPTH: usize = 256;
pub const MAX_DOM_NODES: usize = 100_000;
pub const MAX_DOM_ATTRS: usize = 50_000;

const MIN_TEXT_CHARS: usize = 80;

const VOID: &[&str] = &["br", "hr", "col", "wbr"];

pub fn extract_article(html: &str, url: &Url) -> Result<Article, ExtractError> {
    extract_article_until(html, url, Instant::now() + Duration::from_secs(3600))
}

fn check_deadline(deadline: Instant) -> Result<(), ExtractError> {
    if Instant::now() >= deadline {
        Err(ExtractError::DeadlineExceeded)
    } else {
        Ok(())
    }
}

/// Iteratively verify the DOM is within `MAX_DOM_DEPTH` / `MAX_DOM_NODES`.
fn check_complexity(doc: &Document, deadline: Instant) -> Result<(), ExtractError> {
    let mut stack = vec![(doc.root(), 0usize)];
    let (mut nodes, mut attrs) = (0usize, 0usize);
    while let Some((node, depth)) = stack.pop() {
        nodes += 1;
        if node.is_element() {
            attrs += node.attrs().len();
        }
        if nodes > MAX_DOM_NODES || attrs > MAX_DOM_ATTRS || depth > MAX_DOM_DEPTH {
            return Err(ExtractError::TooComplex);
        }
        if nodes.is_multiple_of(4096) {
            check_deadline(deadline)?;
        }
        stack.extend(node.children().into_iter().map(|c| (c, depth + 1)));
    }
    Ok(())
}

pub fn extract_article_until(
    html: &str,
    url: &Url,
    deadline: Instant,
) -> Result<Article, ExtractError> {
    check_deadline(deadline)?;
    // Exact post-parse limits (defense in depth). The security boundary is the
    // rlimited, killable worker process (`crate::worker`): this runs inside it, so a
    // parser bomb is bounded by the OS, not by anything in this function.
    check_complexity(&Document::from(html), deadline)?;
    check_deadline(deadline)?;
    let mut readability = Readability::new(html.to_owned(), Some(url.as_str()), None)
        .map_err(|_| ExtractError::Unreadable)?;
    let parsed = readability.parse().map_err(|_| ExtractError::Unreadable)?;
    check_deadline(deadline)?;

    let with_alts = replace_images_with_alt(&parsed.content);
    check_deadline(deadline)?;
    let clean = sanitize(&with_alts);
    check_deadline(deadline)?;
    let body_xhtml = to_xhtml(&clean);
    check_deadline(deadline)?;

    let text_len = Document::from(format!("<body>{clean}</body>"))
        .text()
        .trim()
        .chars()
        .count();
    if text_len < MIN_TEXT_CHARS {
        return Err(ExtractError::Unreadable);
    }
    let title = parsed.title.trim();
    let byline = parsed
        .byline
        .map(|b| b.trim().to_owned())
        .filter(|b| !b.is_empty());
    Ok(Article {
        title: if title.is_empty() {
            crate::policy::redacted_url(url)
        } else {
            title.to_owned()
        },
        byline,
        body_xhtml,
    })
}

fn escape(s: &str) -> String {
    s.replace('&', "&amp;")
        .replace('<', "&lt;")
        .replace('>', "&gt;")
        .replace('"', "&quot;")
}

/// Text-only v1: swap each `<img>` for its alt text (when meaningful).
fn replace_images_with_alt(content: &str) -> String {
    let doc = Document::from(format!("<body>{content}</body>"));
    for img in doc.select("img").iter() {
        let alt = img
            .attr("alt")
            .map(|a| a.trim().to_owned())
            .unwrap_or_default();
        if alt.is_empty() {
            img.remove();
        } else {
            img.replace_with_html(format!("<em>[Image: {}]</em>", escape(&alt)));
        }
    }
    doc.select("body").inner_html().to_string()
}

fn sanitize(html: &str) -> String {
    let tags: HashSet<&str> = [
        "a",
        "abbr",
        "b",
        "blockquote",
        "br",
        "caption",
        "cite",
        "code",
        "dd",
        "del",
        "dl",
        "dt",
        "em",
        "figcaption",
        "figure",
        "h1",
        "h2",
        "h3",
        "h4",
        "h5",
        "h6",
        "hr",
        "i",
        "ins",
        "li",
        "mark",
        "ol",
        "p",
        "pre",
        "q",
        "s",
        "small",
        "span",
        "strong",
        "sub",
        "sup",
        "table",
        "tbody",
        "td",
        "tfoot",
        "th",
        "thead",
        "tr",
        "u",
        "ul",
        "div",
    ]
    .into_iter()
    .collect();
    let schemes: HashSet<&str> = ["http", "https", "mailto"].into_iter().collect();
    let drop_with_content: HashSet<&str> = [
        "script", "style", "iframe", "noscript", "template", "object", "embed", "svg", "math",
        "head", "title",
    ]
    .into_iter()
    .collect();
    ammonia::Builder::empty()
        .tags(tags)
        .clean_content_tags(drop_with_content)
        .url_schemes(schemes)
        .link_rel(Some("noopener noreferrer"))
        .add_tag_attributes("a", &["href"])
        // Ids are not allowed through, so same-page fragment links would dangle: drop them.
        .attribute_filter(|el, attr, value| {
            if el == "a" && attr == "href" && value.trim_start().starts_with('#') {
                None
            } else {
                Some(value.into())
            }
        })
        .add_tag_attributes("td", &["colspan", "rowspan"])
        .add_tag_attributes("th", &["colspan", "rowspan"])
        .clean(html)
        .to_string()
}

fn to_xhtml(sanitized: &str) -> String {
    let doc = Document::from(format!("<body>{sanitized}</body>"));
    let mut out = String::new();
    if let Some(body) = doc.body() {
        for child in body.children() {
            write_node(&child, &mut out);
        }
    }
    out
}

/// Iterative pre/post-order serialisation: depth is bounded by heap, not the call stack.
fn write_node(root: &NodeRef, out: &mut String) {
    enum Step<'a> {
        Open(NodeRef<'a>),
        Close(String),
    }
    let mut stack = vec![Step::Open(*root)];
    while let Some(step) = stack.pop() {
        let node = match step {
            Step::Close(name) => {
                out.push_str("</");
                out.push_str(&name);
                out.push('>');
                continue;
            }
            Step::Open(n) => n,
        };
        if node.is_text() {
            out.push_str(&escape_text(&node.text()));
            continue;
        }
        if !node.is_element() {
            continue;
        }
        let Some(name) = node.node_name() else {
            continue;
        };
        let name = name.to_ascii_lowercase();
        out.push('<');
        out.push_str(&name);
        for attr in node.attrs() {
            out.push(' ');
            out.push_str(&attr.name.local);
            out.push_str("=\"");
            out.push_str(&escape(&attr.value));
            out.push('"');
        }
        if VOID.contains(&name.as_str()) {
            out.push_str("/>");
            continue;
        }
        out.push('>');
        stack.push(Step::Close(name));
        for child in node.children().into_iter().rev() {
            stack.push(Step::Open(child));
        }
    }
}

fn escape_text(s: &str) -> String {
    s.replace('&', "&amp;")
        .replace('<', "&lt;")
        .replace('>', "&gt;")
}

#[cfg(test)]
mod tests {
    use super::*;

    /// B1 regression: serialising ~20,000 nested inline tags must not recurse.
    #[test]
    fn to_xhtml_survives_20k_nested_inline_tags() {
        let n = 20_000;
        let html = format!("{}deep{}", "<b>".repeat(n), "</b>".repeat(n));
        let out = to_xhtml(&html);
        assert_eq!(out.matches("<b>").count(), n);
        assert_eq!(out.matches("</b>").count(), n);
        assert!(out.contains("deep"));
    }
}
