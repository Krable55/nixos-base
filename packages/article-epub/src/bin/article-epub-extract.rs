//! Sandboxed extraction worker: one JSON request on stdin, one JSON result on stdout.
//! Launched (and killed, rlimited and reaped) by the main `article-epub` process only.
fn main() {
    std::process::exit(article_epub::worker::worker_main());
}
