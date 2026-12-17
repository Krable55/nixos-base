//! Worker-supervision tests: the parent must survive, kill and reap a misbehaving
//! child, release its permit only once the child is gone, and report an article failure.
#![cfg(unix)]
use article_epub::extract::ExtractError;
use article_epub::worker::{Extractor, WorkerLimits};
use std::sync::Arc;
use std::time::{Duration, Instant};
use tokio::sync::Semaphore;
use url::Url;

fn url() -> Url {
    Url::parse("https://example.com/a").unwrap()
}

fn sh(script: &str, limits: WorkerLimits) -> Extractor {
    Extractor::with_command_for_tests("/bin/sh".into(), vec!["-c".into(), script.into()], limits)
}

fn alive(pid: i32) -> bool {
    std::process::Command::new("kill")
        .args(["-0", &pid.to_string()])
        .stderr(std::process::Stdio::null())
        .status()
        .unwrap()
        .success()
}

fn tmp(name: &str) -> std::path::PathBuf {
    let p = std::env::temp_dir().join(format!("ae-{}-{name}", std::process::id()));
    let _ = std::fs::remove_file(&p);
    p
}

async fn pid_of(p: &std::path::Path) -> i32 {
    for _ in 0..200 {
        if let Ok(s) = std::fs::read_to_string(p)
            && let Ok(n) = s.trim().parse()
        {
            return n;
        }
        tokio::time::sleep(Duration::from_millis(25)).await;
    }
    panic!("pid file never written");
}

async fn gone(pid: i32) {
    for _ in 0..200 {
        if !alive(pid) {
            return;
        }
        tokio::time::sleep(Duration::from_millis(25)).await;
    }
    panic!("child {pid} still alive");
}

#[tokio::test]
async fn aborting_worker_is_an_article_failure() {
    let sem = Arc::new(Semaphore::new(1));
    let p = sem.clone().acquire_owned().await.unwrap();
    let r = sh("kill -ABRT $$", WorkerLimits::default())
        .extract("<p>x</p>", &url(), p)
        .await;
    assert!(matches!(r, Err(ExtractError::WorkerFailed)), "{r:?}");
    assert_eq!(sem.available_permits(), 1);
}

#[tokio::test]
async fn nonzero_exit_and_garbage_output_are_failures() {
    for script in ["exit 3", "echo not-json", "true"] {
        let sem = Arc::new(Semaphore::new(1));
        let p = sem.clone().acquire_owned().await.unwrap();
        let r = sh(script, WorkerLimits::default())
            .extract("<p>x</p>", &url(), p)
            .await;
        assert!(
            matches!(r, Err(ExtractError::WorkerFailed)),
            "{script}: {r:?}"
        );
        assert_eq!(sem.available_permits(), 1);
    }
}

#[tokio::test]
async fn sleeping_worker_is_killed_at_the_wall_timeout_and_reaped() {
    let pidfile = tmp("sleep");
    let script = format!("echo $$ > {}; exec sleep 30", pidfile.display());
    let limits = WorkerLimits {
        wall_timeout: Duration::from_millis(700),
        ..WorkerLimits::default()
    };
    let sem = Arc::new(Semaphore::new(1));
    let p = sem.clone().acquire_owned().await.unwrap();
    let t = Instant::now();
    let r = sh(&script, limits).extract("<p>x</p>", &url(), p).await;
    assert!(matches!(r, Err(ExtractError::WorkerTimeout)), "{r:?}");
    assert!(t.elapsed() < Duration::from_secs(5));
    // Permit is back and the child is really dead when extract() returns.
    assert_eq!(sem.available_permits(), 1);
    assert!(!alive(pid_of(&pidfile).await));
}

#[tokio::test]
async fn oversized_output_is_cut_off_and_killed() {
    let pidfile = tmp("big");
    let script = format!(
        "echo $$ > {}; exec yes aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
        pidfile.display()
    );
    let limits = WorkerLimits {
        max_output_bytes: 64 * 1024,
        ..WorkerLimits::default()
    };
    let sem = Arc::new(Semaphore::new(1));
    let p = sem.clone().acquire_owned().await.unwrap();
    let t = Instant::now();
    let r = sh(&script, limits).extract("<p>x</p>", &url(), p).await;
    assert!(
        matches!(r, Err(ExtractError::WorkerOutputTooLarge)),
        "{r:?}"
    );
    assert!(t.elapsed() < Duration::from_secs(5));
    assert_eq!(sem.available_permits(), 1);
    assert!(!alive(pid_of(&pidfile).await));
}

#[tokio::test]
async fn dropping_the_future_kills_the_child_and_releases_the_permit_after_it_dies() {
    let pidfile = tmp("drop");
    let script = format!("echo $$ > {}; exec sleep 30", pidfile.display());
    let ex = Arc::new(sh(&script, WorkerLimits::default()));
    let sem = Arc::new(Semaphore::new(1));
    let p = sem.clone().acquire_owned().await.unwrap();
    let h = tokio::spawn(async move { ex.extract("<p>x</p>", &url(), p).await });
    let pid = pid_of(&pidfile).await;
    assert!(alive(pid));
    assert_eq!(sem.available_permits(), 0);
    h.abort();
    let _ = h.await;
    gone(pid).await;
    for _ in 0..200 {
        if sem.available_permits() == 1 {
            return;
        }
        tokio::time::sleep(Duration::from_millis(25)).await;
    }
    panic!("permit leaked after cancellation");
}

#[tokio::test]
async fn rlimit_setup_failure_fails_closed() {
    // Lower this process's hard CPU limit, then ask the child for more: the child's
    // setrlimit gets EPERM in pre_exec, so spawn must fail instead of running unbounded.
    let lim = libc::rlimit {
        rlim_cur: 100_000,
        rlim_max: 100_000,
    };
    assert_eq!(unsafe { libc::setrlimit(libc::RLIMIT_CPU as _, &lim) }, 0);
    let limits = WorkerLimits {
        cpu_seconds: 200_000,
        ..WorkerLimits::default()
    };
    let pidfile = tmp("failclosed");
    let script = format!("echo $$ > {}; echo '\"unreadable\"'", pidfile.display());
    let sem = Arc::new(Semaphore::new(1));
    let p = sem.clone().acquire_owned().await.unwrap();
    let r = sh(&script, limits).extract("<p>x</p>", &url(), p).await;
    assert!(matches!(r, Err(ExtractError::WorkerFailed)), "{r:?}");
    assert!(!pidfile.exists(), "child ran despite failed rlimit setup");
    assert_eq!(sem.available_permits(), 1);
}
