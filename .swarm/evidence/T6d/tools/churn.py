"""T6d macOS process churn harness. Owns exactly: one proxy child pid and in-process mock upstream threads.
Never uses pgrep/pkill. Samples only the owned pid."""
import http.client, http.server, json, os, random, re, signal, socket, subprocess, sys, threading, time, socketserver

T6D = os.environ["T6D"]; MOCKMODE = sys.argv[1] == "--mock"; BIN = sys.argv[1]; ROUNDS = int(sys.argv[2]) if len(sys.argv) > 2 else 6
random.seed(20261204)
KEY = "hak_" + "A" * 43
cred = os.path.join(T6D, "tmp", "cred"); os.makedirs(cred, exist_ok=True)
open(os.path.join(cred, "api-key"), "w").write(KEY)
mockslow = []
stats = {"up_calls": 0, "up_nokey": 0}
lock = threading.Lock()

def titles(n, tag):
    return {"items": [{"kind": random.choice(["movie", "show"]), "tmdb_id": str(1000 + i), "name": f"Title {tag} {i} é中",
            "overview": "x" * random.randint(10, 900), "year": 1990 + i % 30,
            "poster": f"/img/t/w342/p{i}.jpg", "backdrop": f"/img/t/w780/b{i}.jpg"} for i in range(n)]}

class H(http.server.BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"
    def log_message(self, *a): pass
    def do_GET(self):
        t0 = time.time()
        try: self._get()
        finally:
            if time.time() - t0 > 1.0:
                with lock: mockslow.append((self.path, round(time.time() - t0, 2)))
    def _get(self):
        with lock:
            stats["up_calls"] += 1
            if self.headers.get("X-Api-Key") != KEY: stats["up_nokey"] += 1
        p = self.path
        try:
            if p.startswith("/api/v1/artwork"):
                n = 300_000; self.send_response(200); self.send_header("Content-Type", "image/jpeg")
                self.send_header("Content-Length", str(n)); self.end_headers()
                for _ in range(n // 10000): self.wfile.write(b"\xff" * 10000)
                return
            body = json.dumps(titles(random.randint(0, 30), p[-12:])).encode()
            if random.random() < 0.05: body = b"{not json"
            self.send_response(200); self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(body))); self.end_headers(); self.wfile.write(body)
        except (BrokenPipeError, ConnectionResetError): pass

class S(socketserver.ThreadingMixIn, http.server.HTTPServer):
    daemon_threads = True; request_queue_size = 128

if MOCKMODE:
    mock = S(("127.0.0.1", 0), H); print(mock.server_address[1], flush=True); mock.serve_forever(); sys.exit(0)
mockp = subprocess.Popen([os.path.join(T6D, "tmp", "gomock")] if os.environ.get("GOMOCK") else [sys.executable, "-I", os.path.abspath(__file__), "--mock"], stdout=subprocess.PIPE, env={"T6D": T6D, "PATH": "/usr/bin:/bin"})
mport = int(mockp.stdout.readline())
log = open(os.path.join(T6D, "raw", "churn-proxy-stderr.txt"), "wb")
env = {"CREDENTIALS_DIRECTORY": cred, "PATH": "/usr/bin:/bin"}
child = subprocess.Popen([BIN, "--upstream", f"http://127.0.0.1:{mport}", "--listen", "127.0.0.1", "--port", "0", "--allow-host", "tv.lan:5410"],
                         env=env, stderr=log, stdout=subprocess.PIPE)
PID = child.pid
port = None
for _ in range(200):
    m = re.search(rb"listening on 127.0.0.1:(\d+)", open(log.name, "rb").read())
    if m: port = int(m.group(1)); break
    time.sleep(0.05)
assert port, "no listening line"

def sh(*a): return subprocess.run(a, capture_output=True, text=True).stdout
def sample(tag):
    rss = int(sh("ps", "-o", "rss=", "-p", str(PID)).strip() or 0)
    fds = max(0, len(sh("lsof", "-n", "-P", "-p", str(PID)).splitlines()) - 1)
    thr = max(0, len(sh("ps", "-M", "-p", str(PID)).splitlines()) - 1)
    kids = sum(1 for l in sh("ps", "-axo", "pid=,ppid=").splitlines() if l.split()[1] == str(PID))
    socks = sum(1 for l in sh("lsof", "-n", "-P", "-a", "-p", str(PID), "-iTCP").splitlines() if "ESTABLISHED" in l)
    s = dict(tag=tag, t=round(time.time(), 1), rss_kb=rss, fds=fds, threads=thr, children=kids, established=socks)
    out.append(s); print(json.dumps(s), flush=True); return s
out = []
HOST = {"Host": f"127.0.0.1:{port}"}
PATHS = ["/healthz", "/tv/v1/home", "/tv/v2/home", "/tv/v2/home/rows", "/tv/v2/browse", "/tv/v2/new", "/tv/v2/downloads",
         "/tv/v2/search?type=movie&q=alpha", "/tv/v2/search?type=people&q=bob", "/tv/v2/title/movie:603", "/nope", "/tv/v1/media/" + "a" * 32,
         "/tv/v2/preview/movie:603", "/tv/v1/preview/show:1399"]
ART = ["/img/t/w342/p%d.jpg" % i for i in range(40)]
codes = {}
slowlog = []
inflight = {}
def track(key, path, on):
    with lock:
        if on: inflight[key] = (time.time(), path)
        else: inflight.pop(key, None)
def watchdog():
    while True:
        time.sleep(0.2)
        with lock: old = sorted(inflight.values())[:1]
        if old and time.time() - old[0][0] > 2.5 and os.environ.get("STALLDUMP"):
            print("STALL on", old[0][1], "round", CUR[0], flush=True)
            time.sleep(0.5); os.kill(PID, signal.SIGQUIT)
            try: child.wait(10)
            except Exception: pass
            err = open(log.name, "rb").read().decode("utf-8", "replace")
            open(os.path.join(T6D, "raw", "stall-goroutines.txt"), "w").write("stall path %s round %s\n" % (old[0][1], CUR[0]) + err)
            mockp.terminate(); os._exit(3)
CUR = ["pre"]
def slow(p, t0):
    d = time.time() - t0
    if d > 2.0:
        with lock: slowlog.append((CUR[0], p, round(d, 2)))
def note(c): 
    with lock: codes[c] = codes.get(c, 0) + 1
def json_worker(n, keep):
    c = None
    for _ in range(n):
        try:
            if c is None or not keep: 
                if c: c.close()
                c = http.client.HTTPConnection("127.0.0.1", port, timeout=15)
            p = random.choice(PATHS); t0 = time.time(); track(threading.get_ident(), p, True); c.request("GET", p, headers=HOST); r = c.getresponse(); r.read(); note(r.status); track(threading.get_ident(), p, False)
            slow(p, t0)
        except Exception as e:
            note("exc:" + type(e).__name__); track(threading.get_ident(), p, False); slow("EXC json " + p, t0); c = None
    if c: c.close()
def art_worker(n):
    for _ in range(n):
        try:
            c = http.client.HTTPConnection("127.0.0.1", port, timeout=15)
            ap = random.choice(ART); t0 = time.time(); track(threading.get_ident(), ap, True); c.request("GET", ap, headers=HOST); r = c.getresponse()
            if random.random() < 0.5: r.read(random.randint(1, 50000))  # abrupt client leave mid-body
            else: r.read()
            note("art%d" % r.status); track(threading.get_ident(), ap, False); slow(ap, t0); c.close()
        except Exception as e: note("exc:" + type(e).__name__); track(threading.get_ident(), ap, False); slow("EXC art " + ap, t0)
def junk_worker(n):
    for _ in range(n):
        try:
            s = socket.create_connection(("127.0.0.1", port), timeout=3)
            k = random.randint(0, 4)
            if k == 0: s.sendall(b"GET /healthz HTTP/1.1\r\nHost: 127.0.0.1:%d\r\n" % port)  # incomplete head
            elif k == 1: s.sendall(b"\x00\xff garbage\r\n\r\n")
            elif k == 2: s.sendall(b"GET /" + b"A" * 70000 + b" HTTP/1.1\r\n\r\n")
            elif k == 3: s.sendall(b"GET /healthz HTTP/1.1\r\nHost: evil:1\r\n\r\n"); s.recv(200)
            s.close()
        except Exception: pass
def run(fn, nthreads, *a):
    ts = [threading.Thread(target=fn, args=a) for _ in range(nthreads)]
    [t.start() for t in ts]; [t.join(120) for t in ts]
    assert not any(t.is_alive() for t in ts), "worker hung"

threading.Thread(target=watchdog, daemon=True).start()
base = sample("start")
run(json_worker, 4, 30, True); sample("warm")
peak = []
for r in range(ROUNDS):
    CUR[0] = r
    W = os.environ.get("WORK", "json,art,junk").split(",")
    ts = ([threading.Thread(target=json_worker, args=(150, True)) for _ in range(8)] + \
         [threading.Thread(target=json_worker, args=(100, False)) for _ in range(4)] if "json" in W else []) + \
         ([threading.Thread(target=art_worker, args=(40,)) for _ in range(6)] if "art" in W else []) + \
         ([threading.Thread(target=junk_worker, args=(40,)) for _ in range(2)] if "junk" in W else [])
    [t.start() for t in ts]; time.sleep(1.0); peak.append(sample(f"round{r}-mid")); [t.join(180) for t in ts]
    assert not any(t.is_alive() for t in ts), "worker hung"
    sample(f"round{r}-end")
time.sleep(float(os.environ.get("SETTLE1","6"))); settled = sample("settled-6s")
time.sleep(float(os.environ.get("SETTLE2","20"))); final = sample("settled-26s")
# graceful stop
t0 = time.time(); child.send_signal(signal.SIGTERM)
try: rc = child.wait(15)
except subprocess.TimeoutExpired: child.kill(); rc = "KILLED-after-15s"
exit_s = round(time.time() - t0, 2)
alive = subprocess.run(["ps", "-p", str(PID)], capture_output=True).returncode == 0
try: socket.create_connection(("127.0.0.1", port), timeout=1).close(); still = True
except OSError: still = False
mockp.terminate(); mockout = mockp.communicate(timeout=10)[0].decode(); print("mock:", mockout.strip())
err = open(log.name, "rb").read().decode("utf-8", "replace")
res = dict(slow=slowlog[:40], mock_slow=mockslow[:40], pid=PID, port=port, rc=rc, exit_seconds=exit_s, pid_alive_after=alive, listener_open_after=still, codes=codes, stats=stats,
           rss_start=base["rss_kb"], rss_peak=max(s["rss_kb"] for s in out), rss_final=final["rss_kb"],
           fds_start=base["fds"], fds_peak=max(s["fds"] for s in out), fds_final=final["fds"],
           threads_peak=max(s["threads"] for s in out), children_max=max(s["children"] for s in out),
           established_final=final["established"], key_in_stderr=(KEY in err), stderr_lines=len(err.splitlines()))
json.dump(dict(result=res, samples=out), open(os.path.join(T6D, "raw", "churn-result.json"), "w"), indent=1)
print(json.dumps(res, indent=1))
