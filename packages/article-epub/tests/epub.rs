use article_epub::epub::{Chapter, Failure, build_epub};
use std::io::Read;

fn chapter(n: usize) -> Chapter {
    Chapter {
        title: format!("Article {n} & <More>"),
        source_url: format!("https://example.com/a/{n}?x=1&y=2"),
        byline: if n % 2 == 1 {
            Some(format!("Author {n}"))
        } else {
            None
        },
        body_xhtml: format!("<p>Body of article {n} with <b>bold</b><br/>text.</p>"),
    }
}

fn open(bytes: Vec<u8>) -> zip::ZipArchive<std::io::Cursor<Vec<u8>>> {
    zip::ZipArchive::new(std::io::Cursor::new(bytes)).expect("valid zip")
}

fn read(z: &mut zip::ZipArchive<std::io::Cursor<Vec<u8>>>, name: &str) -> String {
    let mut s = String::new();
    z.by_name(name)
        .unwrap_or_else(|_| panic!("missing {name}"))
        .read_to_string(&mut s)
        .unwrap();
    s
}

fn names(z: &mut zip::ZipArchive<std::io::Cursor<Vec<u8>>>) -> Vec<String> {
    (0..z.len())
        .map(|i| z.by_index(i).unwrap().name().unwrap().into_owned())
        .collect()
}

#[test]
fn zip_structure_is_a_valid_epub_container() {
    let bytes = build_epub("My Digest", &[chapter(1), chapter(2)], &[]).unwrap();
    let mut z = open(bytes);
    // mimetype first, stored, exact content
    {
        let f = z.by_index(0).unwrap();
        assert_eq!(f.name().unwrap(), "mimetype");
        assert_eq!(f.compression(), zip::CompressionMethod::Stored);
    }
    assert_eq!(read(&mut z, "mimetype"), "application/epub+zip");
    let container = read(&mut z, "META-INF/container.xml");
    assert!(
        container.contains("full-path=\"OEBPS/content.opf\""),
        "{container}"
    );
    let opf = read(&mut z, "OEBPS/content.opf");
    parse_xml(&opf).unwrap();
    assert!(opf.contains("My Digest"));
    assert!(opf.contains("version=\"3.0\""));
}

#[test]
fn chapters_are_ordered_well_formed_and_carry_source_and_byline() {
    let bytes = build_epub("D", &[chapter(1), chapter(2), chapter(3)], &[]).unwrap();
    let mut z = open(bytes);
    let n = names(&mut z);
    let xhtml: Vec<_> = n
        .iter()
        .filter(|s| s.contains("chapter_"))
        .cloned()
        .collect();
    assert_eq!(xhtml.len(), 3, "{n:?}");
    let opf = read(&mut z, "OEBPS/content.opf");
    let p: Vec<_> = (1..=3)
        .map(|i| {
            opf.find(&format!("chapter_{i}.xhtml"))
                .unwrap_or_else(|| panic!("{opf}"))
        })
        .collect();
    assert!(p[0] < p[1] && p[1] < p[2], "spine order");
    for i in 1..=3 {
        let c = read(&mut z, &format!("OEBPS/chapter_{i}.xhtml"));
        parse_xml(&c).unwrap_or_else(|e| panic!("chapter {i}: {e}\n{c}"));
        assert!(c.contains(&format!("Body of article {i}")));
        assert!(
            c.contains(&format!("https://example.com/a/{i}?x=1&amp;y=2")),
            "{c}"
        );
        assert_eq!(c.contains(&format!("Author {i}")), i % 2 == 1, "{c}");
        assert!(
            c.contains(&format!("Article {i} &amp; &lt;More&gt;")),
            "{c}"
        );
    }
}

#[test]
fn toc_lists_every_chapter_in_order() {
    let bytes = build_epub("D", &[chapter(1), chapter(2)], &[]).unwrap();
    let mut z = open(bytes);
    let nav = read(&mut z, "OEBPS/nav.xhtml");
    parse_xml(&nav).unwrap();
    let a = nav.find("Article 1 &amp; &lt;More&gt;").expect(&nav);
    let b = nav.find("Article 2 &amp; &lt;More&gt;").expect(&nav);
    assert!(a < b);
    let doc = parse_xml(&nav).unwrap();
    assert!(doc.descendants().any(|n| {
        n.tag_name().name() == "nav"
            && n.attributes()
                .any(|a| a.name() == "type" && a.value() == "toc")
    }));
}

#[test]
fn failures_add_final_not_included_chapter() {
    let failures = vec![
        Failure {
            url: "https://bad.example/1".into(),
            reason: "HTTP 404".into(),
        },
        Failure {
            url: "https://bad.example/2?a=1&b=2".into(),
            reason: "timed out".into(),
        },
    ];
    let bytes = build_epub("D", &[chapter(1), chapter(2)], &failures).unwrap();
    let mut z = open(bytes);
    let c = read(&mut z, "OEBPS/chapter_3.xhtml");
    parse_xml(&c).unwrap();
    assert!(c.contains("Not included"));
    assert!(c.contains("https://bad.example/1") && c.contains("HTTP 404"));
    assert!(c.contains("https://bad.example/2?a=1&amp;b=2") && c.contains("timed out"));
    let nav = read(&mut z, "OEBPS/nav.xhtml");
    assert!(nav.find("Article 2").unwrap() < nav.find("Not included").unwrap());
}

#[test]
fn no_not_included_chapter_without_failures() {
    let mut z = open(build_epub("D", &[chapter(1)], &[]).unwrap());
    assert!(!names(&mut z).iter().any(|n| n.contains("chapter_2")));
}

#[test]
fn xml_invalid_control_characters_are_stripped() {
    let mut ch = chapter(1);
    ch.title = "Bad\u{0b}Title".into();
    ch.body_xhtml = "<p>vertical\u{0b}tab and \u{0}nul</p>".into();
    let mut z = open(build_epub("D\u{1}x", &[ch], &[]).unwrap());
    let c = read(&mut z, "OEBPS/chapter_1.xhtml");
    parse_xml(&c).unwrap_or_else(|e| panic!("{e}\n{c}"));
    parse_xml(&read(&mut z, "OEBPS/content.opf")).unwrap();
}

/// `<!DOCTYPE html>` is legal in EPUB 3 XHTML; everything else must be well-formed XML.
fn parse_xml(s: &str) -> Result<roxmltree::Document<'_>, roxmltree::Error> {
    roxmltree::Document::parse_with_options(
        s,
        roxmltree::ParsingOptions {
            allow_dtd: true,
            ..Default::default()
        },
    )
}
