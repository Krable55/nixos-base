package main

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// binary is the real executable, built with CGO_ENABLED=0 on first use (fuzz workers never
// build it) into a temporary directory that TestMain removes.
var (
	buildOnce sync.Once
	buildDir  string
	binary    string
	buildErr  error
)

func buildBinary(t *testing.T) string {
	t.Helper()
	buildOnce.Do(func() {
		buildDir, buildErr = os.MkdirTemp("", "holyarrs-cli-")
		if buildErr != nil {
			return
		}
		binary = filepath.Join(buildDir, "holyarrs-tv-proxy-go")
		build := exec.Command(filepath.Join(runtime.GOROOT(), "bin", "go"), "build", "-o", binary, ".")
		build.Env = append(os.Environ(), "CGO_ENABLED=0")
		if out, err := build.CombinedOutput(); err != nil {
			buildErr = fmt.Errorf("build: %v\n%s", err, out)
		}
	})
	if buildErr != nil {
		t.Fatal(buildErr)
	}
	return binary
}

func TestMain(m *testing.M) {
	code := m.Run()
	if buildDir != "" {
		os.RemoveAll(buildDir)
	}
	os.Exit(code)
}

// child is one started binary. Cleanup kills only this pid if it is still running.
type child struct {
	cmd    *exec.Cmd
	stdout *syncBuf
	stderr *syncBuf
	errR   *os.File
	copied chan struct{}
	exited chan error
}

func startChild(t *testing.T, args []string, env []string) *child {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	c := &child{cmd: exec.Command(buildBinary(t), args...), stdout: &syncBuf{}, stderr: &syncBuf{}, errR: r,
		copied: make(chan struct{}), exited: make(chan error, 1)}
	c.cmd.Env = env
	c.cmd.Stdout = c.stdout
	c.cmd.Stderr = w
	if err := c.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	w.Close()
	go func() { _, _ = io.Copy(c.stderr, r); close(c.copied) }()
	go func() { c.exited <- c.cmd.Wait() }()
	t.Cleanup(func() {
		select {
		case err := <-c.exited:
			c.exited <- err
		default:
			_ = c.cmd.Process.Kill() // this child's own pid only
			<-c.exited
			t.Errorf("child %d was still running at cleanup", c.cmd.Process.Pid)
		}
		r.Close()
	})
	return c
}

// exitCode waits (bounded) and returns the exit status; -signal when killed by a signal.
func (c *child) exitCode(t *testing.T, limit time.Duration) int {
	t.Helper()
	select {
	case err := <-c.exited:
		c.exited <- err
		var ee *exec.ExitError
		switch {
		case err == nil:
			return 0
		case errors.As(err, &ee):
			if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
				return -int(ws.Signal())
			}
			return ee.ExitCode()
		}
		t.Fatalf("wait: %v", err)
	case <-time.After(limit):
		t.Fatalf("child did not exit within %v; stderr %q", limit, c.stderr.String())
	}
	return 0
}

func (c *child) listening(t *testing.T) string {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if m := listeningLine.FindStringSubmatch(c.stderr.String()); m != nil {
			return m[2]
		}
		select {
		case err := <-c.exited:
			c.exited <- err
			t.Fatalf("child exited before listening: %v %q", err, c.stderr.String())
		default:
		}
		if time.Now().After(deadline) {
			t.Fatalf("no listening line: %q", c.stderr.String())
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func keyDir(t *testing.T) string {
	dir := t.TempDir()
	writeKey(t, dir, testKey)
	return dir
}

func TestProcessSignals(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGINT} {
		t.Run(sig.String(), func(t *testing.T) {
			dir := keyDir(t)
			c := startChild(t, localArgs("--allow-host", "tv.lan:5410"),
				[]string{"CREDENTIALS_DIRECTORY=" + dir, "HOLYARRS_API_KEY=" + testKey2})
			port := c.listening(t)
			p := &proc{port: port}
			if s, ready := health(t, p); s != "ok" || !ready {
				t.Fatalf("health %q ready=%v", s, ready)
			}
			if code, _ := get(t, p.addr(), "tv.lan:5410", "/healthz"); code != 200 {
				t.Fatalf("allowed host: %d", code)
			}
			if n, ok := lsofCount(c.cmd.Process.Pid); ok {
				t.Logf("child open files (lsof): %d", n)
				if n > 64 {
					t.Errorf("child holds %d open files", n)
				}
			}
			start := time.Now()
			if err := c.cmd.Process.Signal(sig); err != nil {
				t.Fatal(err)
			}
			if code := c.exitCode(t, 12*time.Second); code != 0 {
				t.Fatalf("exit %d; stderr %q", code, c.stderr.String())
			}
			<-c.copied
			t.Logf("%v: exit 0 after %v", sig, time.Since(start))
			want := "INFO writes off\nINFO listening on 127.0.0.1:" + port + "\nINFO shutting down\n"
			if got := c.stderr.String(); got != want || c.stdout.String() != "" {
				t.Fatalf("stderr %q stdout %q", got, c.stdout.String())
			}
		})
	}
}

func lsofCount(pid int) (int, bool) {
	path, err := exec.LookPath("lsof")
	if err != nil {
		return 0, false
	}
	out, err := exec.Command(path, "-n", "-P", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return 0, false
	}
	return strings.Count(string(out), "\n") - 1, true
}

func TestProcessBindFailure(t *testing.T) {
	held, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	_, port, _ := net.SplitHostPort(held.Addr().String())
	c := startChild(t, []string{"--upstream", "http://127.0.0.1:9", "--listen", "127.0.0.1", "--port", port}, nil)
	if code := c.exitCode(t, 5*time.Second); code != 1 {
		t.Fatalf("exit %d", code)
	}
	<-c.copied
	if got := c.stderr.String(); got != "INFO writes off\nERROR listen failed\n" || c.stdout.String() != "" {
		t.Fatalf("stderr %q stdout %q", got, c.stdout.String())
	}
}

func TestProcessArgv(t *testing.T) {
	for _, tc := range []struct {
		args           []string
		code           int
		stdout, stderr string
	}{
		{[]string{"--key", testKey}, 2, "", usageText + invalidText},
		{[]string{"--upstream", "http://u:" + testKey + "@h", "--listen", "x", "--port", "1"}, 2, "", usageText + invalidText},
		{valid("--port", testKey), 2, "", usageText + invalidText},
		{nil, 2, "", usageText + invalidText},
		{[]string{"--help"}, 0, helpText, ""},
	} {
		c := startChild(t, tc.args, []string{"HOLYARRS_API_KEY=" + testKey})
		if code := c.exitCode(t, 5*time.Second); code != tc.code {
			t.Fatalf("%q: exit %d", tc.args, code)
		}
		<-c.copied
		if c.stdout.String() != tc.stdout || c.stderr.String() != tc.stderr {
			t.Fatalf("%q: stdout %q stderr %q", tc.args, c.stdout.String(), c.stderr.String())
		}
	}
}

// journald going away must not kill the process: SIGPIPE on stderr is ignored, as Python does.
func TestProcessClosedStderr(t *testing.T) {
	c := startChild(t, localArgs(), nil)
	c.listening(t)
	c.errR.Close()
	<-c.copied
	if err := c.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if code := c.exitCode(t, 12*time.Second); code != 0 {
		t.Fatalf("exit %d (negative: killed by that signal)", code)
	}
}
