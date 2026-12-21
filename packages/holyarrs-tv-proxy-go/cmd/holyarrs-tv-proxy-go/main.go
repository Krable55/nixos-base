// Command holyarrs-tv-proxy-go is the HolyArrs TV proxy process: serve.py's argv, the write
// switch (writes.go), when on a startup write capability evaluation and a live re-probing gate,
// the Library's media server and its probe loop when configured (media.go), one tcp4 listener,
// the frozen internal/server shell, and a graceful stop on SIGINT/SIGTERM.
package main

import (
	"context"
	"io"
	"net"
	"os"
	"os/signal"
	"strconv"
	"sync/atomic"
	"syscall"
	"time"

	"holyarrs-tv-proxy-go/internal/capability"
	"holyarrs-tv-proxy-go/internal/server"
	"holyarrs-tv-proxy-go/internal/upstream"
)

const (
	shutdownGrace = 10 * time.Second
	serveExitWait = 5 * time.Second
	// writeCheckWait bounds a whole capability round, at startup and after it (/auth/me plus
	// four write gate probes, each already capped at upstream.DefaultTimeout).
	writeCheckWait = 30 * time.Second
)

// writeCheck evaluates the current key once; production is capability.Evaluator.
type writeCheck func(ctx context.Context, up *upstream.Client, key func() string) capability.Result

// startup is what run uses before serving. Zero fields take the production values.
type startup struct {
	check     writeCheck
	wait      time.Duration
	newServer func(server.Config) (*server.Server, error)
	tick      <-chan time.Time                     // re-probe ticks; nil is a ticker of capability.ReprobeEvery
	mediaTick func(time.Duration) <-chan time.Time // media gate waits; nil is time.After
}

// evaluateWrites is the all-or-nothing capability evaluation of the current read/write key,
// through the shared upstream client (which it never closes).
func evaluateWrites(ctx context.Context, up *upstream.Client, key func() string) capability.Result {
	return capability.New(up, upstream.NewWriteKey(key)).Evaluate(ctx)
}

// main runs in the foreground (no daemonizing, no fork): systemd supervises the process.
func main() {
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM)
	// Python ignores SIGPIPE; without this a closed stderr (journald gone) would kill the
	// process on its next log line. Writes then fail with EPIPE and are dropped.
	signal.Ignore(syscall.SIGPIPE)
	os.Exit(run(os.Args[1:], os.LookupEnv, net.Listen, signals, os.Stdout, os.Stderr))
}

// openFile is how KeyReader opens $CREDENTIALS_DIRECTORY/api-key.
func openFile(name string) (io.ReadCloser, error) { return os.Open(name) }

func run(args []string, env func(string) (string, bool), listen func(network, address string) (net.Listener, error),
	signals <-chan os.Signal, stdout, stderr io.Writer) int {
	return runWith(startup{}, args, env, listen, signals, stdout, stderr)
}

func runWith(st startup, args []string, env func(string) (string, bool), listen func(network, address string) (net.Listener, error),
	signals <-chan os.Signal, stdout, stderr io.Writer) int {
	if st.check == nil {
		st.check = evaluateWrites
	}
	if st.wait <= 0 {
		st.wait = writeCheckWait
	}
	if st.newServer == nil {
		st.newServer = server.New
	}
	// The key is never taken from argv or an environment value: only the
	// CREDENTIALS_DIRECTORY path is looked up, and api-key under it is re-read per use.
	o, out := parseArgs(args, server.KeyReader(env, openFile))
	switch out {
	case outcomeHelp:
		_, _ = io.WriteString(stdout, helpText)
		return 0
	case outcomeInvalid:
		_, _ = io.WriteString(stderr, usageText+invalidText)
		return 2
	}
	cfg := o.cfg
	cfg.Log = server.WriterLogger(stderr)
	cfg.AllowHosts = o.hosts
	// writes.enable off: no probe, no gate, every write route absent (pairing.v2 rule 8).
	var gate *capability.Gate
	if !writesEnabled(env) {
		cfg.Writes, cfg.Allowed = false, nil
		cfg.Log(server.Info, "writes off")
	} else {
		// On: the server's upstream client reports refusals to the gate. Wire already accepted
		// this base URL, so New refusing it is an invariant failure: exit before binding.
		var live atomic.Pointer[capability.Gate]
		up, err := upstream.New(upstream.Config{BaseURL: o.upstream, Key: cfg.Key,
			Transport: refusalWatch{inner: upstreamTransport(), refused: func() { live.Load().Refused() }}})
		if err != nil {
			cfg.Log(server.Error, "config refused")
			return 1
		}
		cfg.Upstream.Close()
		cfg.Upstream = up
		// The first round runs before the listener exists; later ones replace its reading.
		res, stopped := checkWrites(st, cfg, signals)
		if stopped {
			cfg.Log(server.Info, "shutting down")
			return 0
		}
		log, key := cfg.Log, cfg.Key
		gate = capability.NewGate(func(ctx context.Context) capability.Result {
			return boundedCheck(ctx, st, up, key)
		}, func(r capability.Result) {
			if r.Allowed() {
				log(server.Info, "writes enabled")
			} else {
				log(server.Info, "writes disabled "+reasonCode(r.Reason()))
			}
		})
		gate.Set(res)
		live.Store(gate)
		// Writes stays on for the process: the gate decides each action (pairing.v2 rule 9).
		cfg.Writes, cfg.Allowed = true, gate.Allowed
	}
	// tcp4: Go's "tcp" on 0.0.0.0 would also take IPv6, unlike Python's AF_INET socket.
	// Bind first, as serve.py's make_server does; the error text (it may name the address)
	// is not logged.
	l, err := listen("tcp4", net.JoinHostPort(o.listen, strconv.Itoa(o.port)))
	if err != nil {
		cfg.Log(server.Error, "listen failed")
		return 1
	}
	// The Library's media server, from the final Upstream (its image budget is shared). It never
	// stops the process: a refused setting turns off only the Library, and no round runs yet.
	cfg.MediaServer = wireMedia(env, openFile, cfg.Upstream, cfg.Log)
	s, err := st.newServer(cfg)
	if err != nil {
		_ = l.Close()
		if cfg.MediaServer != nil {
			cfg.MediaServer.Client.Close()
		}
		cfg.Log(server.Error, "config refused")
		return 1
	}
	cfg.Log(server.Info, "listening on "+l.Addr().String())
	stopRefresh := startRefresh(st, gate)
	defer stopRefresh()
	stopMedia := startMedia(cfg.MediaServer, st.mediaTick)
	defer stopMedia()
	served := make(chan error, 1)
	go func() { served <- s.Serve(l) }()
	select {
	case <-signals:
		stopRefresh()
		stopMedia()
		// Shutdown drains for at most server Timeouts.Drain, force-closes, then waits at most
		// Drain again for handlers; shutdownGrace only caps that drain from outside.
		ctx, cancel := context.WithTimeout(context.Background(), shutdownGrace)
		_ = s.Shutdown(ctx)
		cancel()
		_ = s.Close()
		select {
		case <-served:
			return 0
		case <-time.After(serveExitWait):
			cfg.Log(server.Error, "shutdown incomplete")
			return 1
		}
	case <-served: // any return without a signal is a failure; its text is not logged
		_ = s.Close()
		cfg.Log(server.Error, "serve failed")
		return 1
	}
}

// checkWrites runs the startup capability round under its deadline, with no retry. A stop
// signal cancels it (stopped). A timeout, cancel, panic or check that overruns the deadline
// fails closed; a panic's Result has no reason, logged as "internal".
func checkWrites(st startup, cfg server.Config, signals <-chan os.Signal) (res capability.Result, stopped bool) {
	ctx, cancel := context.WithTimeout(context.Background(), st.wait)
	defer cancel()
	done := runCheck(ctx, st, cfg.Upstream, cfg.Key)
	select {
	case r := <-done:
		return r, false
	case <-ctx.Done():
		return capability.Denied(capability.ReasonUpstreamTimeout), false
	case <-signals:
		cancel()
		select { // let the canceled round end; it holds no listener, so bound the wait only
		case <-done:
		case <-time.After(serveExitWait):
		}
		return capability.Denied(capability.ReasonCanceled), true
	}
}

// boundedCheck is one later round (a tick or a refusal) under the same deadline. Ending parent
// cancels it; a check that ignores its context is abandoned closed.
func boundedCheck(parent context.Context, st startup, up *upstream.Client, key func() string) capability.Result {
	ctx, cancel := context.WithTimeout(parent, st.wait)
	defer cancel()
	select {
	case r := <-runCheck(ctx, st, up, key):
		return r
	case <-ctx.Done():
		if parent.Err() != nil {
			return capability.Denied(capability.ReasonCanceled)
		}
		return capability.Denied(capability.ReasonUpstreamTimeout)
	}
}

// runCheck runs st.check in its own goroutine. A panic gives the zero (closed) Result and its
// value is never logged.
func runCheck(ctx context.Context, st startup, up *upstream.Client, key func() string) <-chan capability.Result {
	done := make(chan capability.Result, 1)
	go func() {
		var r capability.Result
		defer func() {
			_ = recover()
			done <- r
		}()
		r = st.check(ctx, up, key)
	}()
	return done
}

// startRefresh runs gate's re-probe loop until the returned stop is called; stop cancels the
// round in flight and waits for it, bounded. With no gate (writes off) it starts nothing.
func startRefresh(st startup, gate *capability.Gate) (stop func()) {
	if gate == nil {
		return func() {}
	}
	tick := st.tick
	var ticker *time.Ticker
	if tick == nil {
		ticker = time.NewTicker(capability.ReprobeEvery)
		tick = ticker.C
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		gate.Run(ctx, tick)
	}()
	var once atomic.Bool
	return func() {
		if !once.CompareAndSwap(false, true) {
			return
		}
		cancel()
		if ticker != nil {
			ticker.Stop()
		}
		select {
		case <-done:
		case <-time.After(serveExitWait):
		}
	}
}

// reasonCode is a denied Result's fixed log code.
func reasonCode(r capability.Reason) string {
	for _, known := range capability.AllReasons() {
		if r == known && r != capability.ReasonOK {
			return string(r)
		}
	}
	return "internal"
}
