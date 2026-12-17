//! Killable, resource-limited extraction subprocess.
//!
//! HTML parsing is the one stage whose cost an attacker controls, and html5ever /
//! Readability can burn unbounded CPU and RSS (or abort) on crafted markup. No in-process
//! scan can make that safe, so extraction runs in `article-epub-extract`: a child that
//! reads one bounded JSON request on stdin and writes one bounded JSON result on stdout.
//! The parent enforces a wall timeout, an output cap and the exit status; on Unix the
//! child additionally gets `RLIMIT_CPU` / `RLIMIT_AS` before `exec`, failing closed.
use crate::extract::{Article, ExtractError, extract_article_until};
use serde::{Deserialize, Serialize};
use std::ffi::OsString;
use std::path::PathBuf;
use std::process::Stdio;
use std::time::{Duration, Instant};
use tokio::io::{AsyncReadExt, AsyncWriteExt};
use tokio::process::{Child, Command};
use tokio::sync::OwnedSemaphorePermit;
use url::Url;

/// File name of the worker binary; it must sit next to the main binary.
pub const WORKER_BIN: &str = "article-epub-extract";

pub const WORKER_WALL_TIMEOUT: Duration = Duration::from_secs(20);
pub const WORKER_CPU_SECONDS: u64 = 10;
pub const WORKER_ADDRESS_SPACE_BYTES: u64 = 1024 * 1024 * 1024;
pub const WORKER_MAX_REQUEST_BYTES: usize = 48 * 1024 * 1024;
pub const WORKER_MAX_OUTPUT_BYTES: usize = 8 * 1024 * 1024;
/// Stack for the worker's extraction thread (virtual; counted inside the AS limit).
const WORKER_STACK_BYTES: usize = 64 * 1024 * 1024;

#[derive(Debug, Clone)]
pub struct WorkerLimits {
    pub wall_timeout: Duration,
    pub cpu_seconds: u64,
    pub address_space_bytes: u64,
    pub max_request_bytes: usize,
    pub max_output_bytes: usize,
}

impl Default for WorkerLimits {
    fn default() -> Self {
        Self {
            wall_timeout: WORKER_WALL_TIMEOUT,
            cpu_seconds: WORKER_CPU_SECONDS,
            address_space_bytes: WORKER_ADDRESS_SPACE_BYTES,
            max_request_bytes: WORKER_MAX_REQUEST_BYTES,
            max_output_bytes: WORKER_MAX_OUTPUT_BYTES,
        }
    }
}

#[derive(Serialize, Deserialize)]
struct WorkerRequest {
    html: String,
    url: String,
}

#[derive(Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
enum WorkerResponse {
    Ok(Article),
    Unreadable,
    TooComplex,
    DeadlineExceeded,
}

/// Parent-side handle: how to launch the worker and what limits it runs under.
#[derive(Debug, Clone)]
pub struct Extractor {
    program: PathBuf,
    args: Vec<OsString>,
    limits: WorkerLimits,
}

impl Extractor {
    /// Production constructor: the worker is the sibling `article-epub-extract` binary.
    pub fn beside_current_exe() -> std::io::Result<Self> {
        let exe = std::env::current_exe()?;
        let program = exe
            .parent()
            .ok_or_else(|| std::io::Error::other("executable has no parent directory"))?
            .join(WORKER_BIN);
        if !program.is_file() {
            return Err(std::io::Error::other(format!(
                "worker binary not found at {}",
                program.display()
            )));
        }
        Ok(Self {
            program,
            args: Vec::new(),
            limits: WorkerLimits::default(),
        })
    }

    /// Inject any command and limits. Test-support only: never compiled into production.
    #[cfg(any(test, feature = "test-support"))]
    pub fn with_command_for_tests(
        program: PathBuf,
        args: Vec<OsString>,
        limits: WorkerLimits,
    ) -> Self {
        Self {
            program,
            args,
            limits,
        }
    }

    /// Run one extraction in a fresh child. `permit` is held until the child is dead and
    /// reaped, whether it finished, failed, timed out or this future was dropped.
    pub async fn extract(
        &self,
        html: &str,
        url: &Url,
        permit: OwnedSemaphorePermit,
    ) -> Result<Article, ExtractError> {
        let request = serde_json::to_vec(&WorkerRequest {
            html: html.to_owned(),
            url: url.to_string(),
        })
        .map_err(|_| ExtractError::WorkerFailed)?;
        if request.len() > self.limits.max_request_bytes {
            return Err(ExtractError::WorkerFailed);
        }

        let mut cmd = Command::new(&self.program);
        cmd.args(&self.args)
            .env_clear()
            .stdin(Stdio::piped())
            .stdout(Stdio::piped())
            .stderr(Stdio::null())
            .kill_on_drop(true);
        #[cfg(unix)]
        {
            let (cpu, asz) = (self.limits.cpu_seconds, self.limits.address_space_bytes);
            // SAFETY: the closure only calls setrlimit (async-signal-safe) and allocates nothing.
            unsafe {
                cmd.pre_exec(move || apply_rlimits(cpu, asz));
            }
        }
        let child = cmd.spawn().map_err(|_| ExtractError::WorkerFailed)?;
        let mut guard = ChildGuard::new(child, permit);
        let result = self.drive(&mut guard, request).await;
        // Always leave the child dead and reaped before the permit is released.
        guard.finish().await;
        result
    }

    async fn drive(
        &self,
        guard: &mut ChildGuard,
        request: Vec<u8>,
    ) -> Result<Article, ExtractError> {
        let max = self.limits.max_output_bytes;
        let child = guard.child();
        let mut stdin = child.stdin.take().ok_or(ExtractError::WorkerFailed)?;
        let mut stdout = child.stdout.take().ok_or(ExtractError::WorkerFailed)?;
        let io = async {
            let write = async move {
                // The child may exit without reading; a broken pipe is not our error.
                let _ = stdin.write_all(&request).await;
                let _ = stdin.shutdown().await;
            };
            let read = async {
                let mut buf = Vec::new();
                (&mut stdout)
                    .take(max as u64 + 1)
                    .read_to_end(&mut buf)
                    .await
                    .map(|_| buf)
            };
            tokio::join!(write, read).1
        };
        let deadline = tokio::time::Instant::now() + self.limits.wall_timeout;
        let out = match tokio::time::timeout_at(deadline, io).await {
            Err(_) => return Err(ExtractError::WorkerTimeout),
            Ok(Err(_)) => return Err(ExtractError::WorkerFailed),
            Ok(Ok(buf)) => buf,
        };
        if out.len() > max {
            return Err(ExtractError::WorkerOutputTooLarge);
        }
        let status = match tokio::time::timeout_at(deadline, guard.child().wait()).await {
            Err(_) => return Err(ExtractError::WorkerTimeout),
            Ok(Err(_)) => return Err(ExtractError::WorkerFailed),
            Ok(Ok(s)) => s,
        };
        guard.mark_reaped();
        if !status.success() {
            return Err(ExtractError::WorkerFailed);
        }
        match serde_json::from_slice::<WorkerResponse>(&out) {
            Ok(WorkerResponse::Ok(a)) => Ok(a),
            Ok(WorkerResponse::Unreadable) => Err(ExtractError::Unreadable),
            Ok(WorkerResponse::TooComplex) => Err(ExtractError::TooComplex),
            Ok(WorkerResponse::DeadlineExceeded) => Err(ExtractError::DeadlineExceeded),
            Err(_) => Err(ExtractError::WorkerFailed),
        }
    }
}

/// Owns the child and the concurrency permit. If dropped mid-flight (request cancelled)
/// it SIGKILLs the child and hands both to a reaper task, so the permit is only released
/// once the process is really gone.
struct ChildGuard {
    child: Option<Child>,
    permit: Option<OwnedSemaphorePermit>,
    reaped: bool,
}

impl ChildGuard {
    fn new(child: Child, permit: OwnedSemaphorePermit) -> Self {
        Self {
            child: Some(child),
            permit: Some(permit),
            reaped: false,
        }
    }
    fn child(&mut self) -> &mut Child {
        self.child
            .as_mut()
            .expect("child present until finish/drop")
    }
    fn mark_reaped(&mut self) {
        self.reaped = true;
    }
    /// Kill (if still running) and reap, then release the permit.
    async fn finish(&mut self) {
        if let Some(mut c) = self.child.take()
            && !self.reaped
        {
            let _ = c.kill().await; // SIGKILL + wait
        }
        self.permit.take();
    }
}

impl Drop for ChildGuard {
    fn drop(&mut self) {
        let Some(mut child) = self.child.take() else {
            return;
        };
        let _ = child.start_kill();
        let permit = self.permit.take();
        match tokio::runtime::Handle::try_current() {
            Ok(h) => {
                h.spawn(async move {
                    let _ = child.wait().await;
                    drop(permit);
                });
            }
            Err(_) => {
                let _ = child.try_wait();
                drop(permit);
            }
        }
    }
}

#[cfg(unix)]
fn apply_rlimits(cpu_seconds: u64, address_space: u64) -> std::io::Result<()> {
    fn set(resource: libc::c_int, v: u64) -> std::io::Result<()> {
        let lim = libc::rlimit {
            rlim_cur: v as libc::rlim_t,
            rlim_max: v as libc::rlim_t,
        };
        // SAFETY: plain syscall with a valid pointer.
        if unsafe { libc::setrlimit(resource as _, &lim) } == 0 {
            Ok(())
        } else {
            Err(std::io::Error::last_os_error())
        }
    }
    set(libc::RLIMIT_CPU as _, cpu_seconds)?;
    // Linux enforces RLIMIT_AS; macOS/BSD reject or ignore it (setrlimit fails with
    // EINVAL), so there the in-worker RSS watchdog below is the memory bound instead.
    #[cfg(any(target_os = "linux", target_os = "android"))]
    set(libc::RLIMIT_AS as _, address_space)?;
    #[cfg(not(any(target_os = "linux", target_os = "android")))]
    let _ = address_space;
    set(libc::RLIMIT_CORE as _, 0)?;
    Ok(())
}

/// Defense in depth for platforms without an enforceable RLIMIT_AS: a thread that
/// `_exit`s the worker once its peak RSS passes `limit` (polled every 10 ms).
#[cfg(unix)]
fn spawn_rss_watchdog(limit: u64) {
    let _ = std::thread::Builder::new().spawn(move || {
        loop {
            // SAFETY: getrusage writes into a zeroed, correctly sized struct.
            let mut ru: libc::rusage = unsafe { std::mem::zeroed() };
            if unsafe { libc::getrusage(libc::RUSAGE_SELF, &mut ru) } == 0 {
                // ru_maxrss: bytes on macOS, KiB elsewhere.
                let unit: u64 = if cfg!(target_os = "macos") { 1 } else { 1024 };
                if (ru.ru_maxrss as u64).saturating_mul(unit) > limit {
                    unsafe { libc::_exit(4) };
                }
            }
            std::thread::sleep(Duration::from_millis(10));
        }
    });
}

/// Entry point of the `article-epub-extract` binary. Returns the process exit code.
pub fn worker_main() -> i32 {
    use std::io::{Read, Write};
    let mut buf = Vec::new();
    let cap = WORKER_MAX_REQUEST_BYTES as u64 + 1;
    if std::io::stdin()
        .lock()
        .take(cap)
        .read_to_end(&mut buf)
        .is_err()
        || buf.len() as u64 >= cap
    {
        return 2;
    }
    let Ok(req) = serde_json::from_slice::<WorkerRequest>(&buf) else {
        return 2;
    };
    drop(buf);
    let Ok(url) = Url::parse(&req.url) else {
        return 2;
    };
    #[cfg(unix)]
    spawn_rss_watchdog(WORKER_ADDRESS_SPACE_BYTES);
    // Big stack so legitimate-but-deep documents don't abort; still bounded by RLIMIT_AS.
    let handle = std::thread::Builder::new()
        .stack_size(WORKER_STACK_BYTES)
        .spawn(move || {
            let deadline = Instant::now() + WORKER_WALL_TIMEOUT;
            match extract_article_until(&req.html, &url, deadline) {
                Ok(a) => WorkerResponse::Ok(a),
                Err(ExtractError::TooComplex) => WorkerResponse::TooComplex,
                Err(ExtractError::DeadlineExceeded) => WorkerResponse::DeadlineExceeded,
                Err(_) => WorkerResponse::Unreadable,
            }
        });
    let Ok(resp) = handle.map(|h| h.join()).unwrap_or(Err(Box::new(()))) else {
        return 3;
    };
    let Ok(bytes) = serde_json::to_vec(&resp) else {
        return 3;
    };
    let mut out = std::io::stdout().lock();
    if out.write_all(&bytes).and_then(|_| out.flush()).is_err() {
        return 3;
    }
    0
}
