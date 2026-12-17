use article_epub::extract::extract_article;
use url::Url;

fn page(body: &str) -> String {
    format!(
        r#"<!doctype html><html><head><title>Fallback Title | Site</title>
<meta name="author" content="Jane Doe"></head><body>
<nav><ul><li><a href="/home">Home</a></li><li><a href="/about">About us</a></li></ul></nav>
<article><h1>The Real Headline</h1>{body}</article>
<footer>Copyright junk footer text</footer></body></html>"#
    )
}

fn para(n: usize) -> String {
    (0..n)
        .map(|i| format!("<p>Paragraph {i}: the quick brown fox jumps over the lazy dog, again and again, with commas, clauses, and enough words to look like prose.</p>"))
        .collect()
}

fn url() -> Url {
    Url::parse("https://example.com/post/1").unwrap()
}

fn assert_well_formed(frag: &str) {
    let doc = format!(r#"<div xmlns="http://www.w3.org/1999/xhtml">{frag}</div>"#);
    roxmltree::Document::parse(&doc).unwrap_or_else(|e| panic!("not well-formed: {e}\n{frag}"));
}

#[test]
fn extracts_article_title_byline_and_drops_boilerplate() {
    let a = extract_article(&page(&para(8)), &url()).unwrap();
    assert!(
        a.title.contains("Real Headline") || a.title.contains("Fallback"),
        "{}",
        a.title
    );
    assert_eq!(a.byline.as_deref(), Some("Jane Doe"));
    assert!(a.body_xhtml.contains("Paragraph 3"));
    assert!(!a.body_xhtml.contains("Copyright junk"));
    assert!(!a.body_xhtml.contains("About us"));
    assert_well_formed(&a.body_xhtml);
}

#[test]
fn strips_scripts_handlers_and_unsafe_urls() {
    let body = format!(
        r#"{}<script>alert(1)</script><style>p{{color:red}}</style>
<iframe src="https://evil.example/"></iframe>
<p onclick="steal()">Click <a href="javascript:alert(2)">bad</a> and <a href="https://ok.example/x" onmouseover="x()">good</a> link.</p>
<form action="/x"><input name="q"></form>"#,
        para(6)
    );
    let a = extract_article(&page(&body), &url()).unwrap();
    let x = a.body_xhtml.to_lowercase();
    for bad in [
        "<script",
        "alert(1)",
        "<style",
        "<iframe",
        "onclick",
        "onmouseover",
        "javascript:",
        "<form",
        "<input",
    ] {
        assert!(!x.contains(bad), "{bad} survived: {x}");
    }
    assert!(a.body_xhtml.contains("https://ok.example/x"));
    assert_well_formed(&a.body_xhtml);
}

#[test]
fn removes_images_but_keeps_alt_text() {
    let body = format!(
        r#"{}<figure><img src="/a.png" alt="A red bicycle leaning on a wall"><figcaption>Caption here</figcaption></figure>
<p>Text <img src="/pixel.gif"> more text <img src="data:image/png;base64,AAAA" alt=""> end.</p>
<picture><source srcset="/x.webp"><img src="/x.jpg" alt="Chart of sales"></picture>"#,
        para(6)
    );
    let a = extract_article(&page(&body), &url()).unwrap();
    let x = &a.body_xhtml;
    assert!(
        !x.contains("<img") && !x.contains("src=") && !x.contains("srcset"),
        "{x}"
    );
    assert!(x.contains("A red bicycle leaning on a wall"), "{x}");
    assert!(x.contains("Chart of sales"), "{x}");
    assert!(x.contains("Caption here"));
    assert_well_formed(x);
}

#[test]
fn output_is_xhtml_safe() {
    let body = format!(
        "{}<p>Line one<br>line two&nbsp;nbsp &copy; 2024 &mdash; <b>bold &amp; AT&T</b> 1 &lt; 2</p><hr><ul><li>one<li>two</ul><table><tr><td>cell</td></tr></table>",
        para(6)
    );
    let a = extract_article(&page(&body), &url()).unwrap();
    let x = &a.body_xhtml;
    assert!(
        !x.contains("&nbsp;") && !x.contains("&copy;") && !x.contains("&mdash;"),
        "{x}"
    );
    assert!(x.contains("<br/>") || x.contains("<br />"), "{x}");
    assert_well_formed(x);
}

#[test]
fn unreadable_page_is_an_error() {
    assert!(extract_article("<html><body></body></html>", &url()).is_err());
    assert!(extract_article("", &url()).is_err());
}

#[test]
fn fragment_links_never_dangle() {
    // Ids are not allowed through the sanitiser, so same-page fragment links would
    // point at nothing: they must be stripped (text kept).
    let body = format!(
        r##"{}<p id="s1">Target</p><p>See <a href="#s1">section one</a> and <a href=" #x ">two</a> and <a href="https://ok.example/p#frag">ext</a>.</p>"##,
        para(6)
    );
    let a = extract_article(&page(&body), &url()).unwrap();
    let x = &a.body_xhtml;
    assert!(!x.contains("href=\"#"), "{x}");
    assert!(!x.contains("href=\" #"), "{x}");
    assert!(
        x.contains("section one") && x.contains("https://ok.example/p#frag"),
        "{x}"
    );
    assert_well_formed(x);
}

#[test]
fn fallback_title_never_carries_query_or_fragment() {
    let u = Url::parse("https://example.com/post/1?token=SECRET#frag").unwrap();
    let html = format!("<html><body>{}</body></html>", para(8));
    let a = extract_article(&html, &u).unwrap();
    assert!(
        !a.title.contains("SECRET") && !a.title.contains("frag"),
        "{}",
        a.title
    );
    assert_eq!(a.title, "https://example.com/post/1");
}

#[test]
fn legitimate_shapes_are_not_rejected_by_a_heuristic() {
    let unclosed: String = (0..700)
        .map(|i| format!("<p>Unclosed paragraph {i}: the quick brown fox jumps over the lazy dog, with commas, clauses and enough words"))
        .collect();
    assert!(
        extract_article(
            &format!("<html><body><article>{unclosed}</article></body></html>"),
            &url()
        )
        .is_ok()
    );
    let paths = "<path d=\"M0 0L1 1\"/>".repeat(3_000);
    assert!(
        extract_article(
            &format!(
                "<html><body><svg>{paths}</svg><article>{}</article></body></html>",
                para(8)
            ),
            &url()
        )
        .is_ok()
    );
}
