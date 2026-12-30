package main

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
)

func startTestNATS(t *testing.T) (string, func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	cmd := exec.Command("nats-server", "-a", "127.0.0.1", "-p", fmt.Sprintf("%d", port))
	if err := cmd.Start(); err != nil {
		t.Fatalf("start nats-server: %v", err)
	}
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	deadline := time.Now().Add(5 * time.Second)
	for {
		c, err := net.DialTimeout("tcp", addr, 100*time.Millisecond)
		if err == nil {
			_ = c.Close()
			break
		}
		if time.Now().After(deadline) {
			_ = cmd.Process.Kill()
			t.Fatalf("nats-server not ready")
		}
		time.Sleep(50 * time.Millisecond)
	}
	return fmt.Sprintf("nats://%s", addr), func() {
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
	}
}

func TestNATSProbePreSubscribeCacheAndFreshness(t *testing.T) {
	url, stop := startTestNATS(t)
	defer stop()
	ws := &Workspace{ID: "ws", EnvVars: EnvMap{"NATS_URL": url}}
	step := OrchestrationStep{
		ID: "p1", Kind: "probe",
		Probe: &Probe{
			Type: "nats", TimeoutMs: 1500, IntervalMs: 30,
			NATS: &NATSProbe{
				URL: "${NATS_URL}", Subject: "project.heartbeat.panel",
				Match: &PayloadMatch{Mode: "jsonEquals", Path: "status", Value: "ready"},
			},
		},
	}
	runStart := time.Now()
	rt := newProbeRuntime(context.Background(), ws, []OrchestrationStep{step})
	rt.Prepare()
	defer rt.Close()

	nc, err := nats.Connect(url)
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	time.Sleep(50 * time.Millisecond)
	if err := nc.Publish("project.heartbeat.panel", []byte(`{"status":"ready"}`)); err != nil {
		t.Fatal(err)
	}
	_ = nc.Flush()
	time.Sleep(80 * time.Millisecond)

	begin := time.Now()
	if err := rt.Wait(step, runStart); err != nil {
		t.Fatalf("cached message should satisfy wait: %v", err)
	}
	if time.Since(begin) > 600*time.Millisecond {
		t.Fatalf("should pass immediately from cache, elapsed=%v", time.Since(begin))
	}

	step2 := step
	step2.ID = "p2"
	rt2 := newProbeRuntime(context.Background(), ws, []OrchestrationStep{step2})
	rt2.Prepare()
	defer rt2.Close()
	time.Sleep(30 * time.Millisecond)
	_ = nc.Publish("project.heartbeat.panel", []byte(`{"status":"ready"}`))
	_ = nc.Flush()
	time.Sleep(80 * time.Millisecond)
	staleStart := time.Now()
	step2.Probe = cloneProbe(step.Probe)
	step2.Probe.TimeoutMs = 400
	step2.Probe.IntervalMs = 20
	if err := rt2.Wait(step2, staleStart); err == nil {
		t.Fatalf("stale message older than runStart should not satisfy wait")
	}
}

func TestHTTPAndTCPProbes(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&calls, 1)
		if n < 3 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	ws := &Workspace{ID: "ws", EnvVars: EnvMap{"BASE_URL": srv.URL}}
	step := OrchestrationStep{ID: "h1", Kind: "probe", Probe: &Probe{
		Type: "http", TimeoutMs: 2000, IntervalMs: 30,
		HTTP: &HTTPProbe{URL: "${BASE_URL}/health", ExpectedStatus: []int{200}},
	}}
	rt := newProbeRuntime(context.Background(), ws, []OrchestrationStep{step})
	rt.Prepare()
	defer rt.Close()
	if err := rt.Wait(step, time.Now()); err != nil {
		t.Fatalf("http probe: %v", err)
	}
	if atomic.LoadInt32(&calls) < 3 {
		t.Fatalf("http probe should retry until 200, calls=%d", calls)
	}

	bad := step
	bad.ID = "h2"
	bad.Probe = &Probe{Type: "http", TimeoutMs: 250, IntervalMs: 30, HTTP: &HTTPProbe{URL: srv.URL, ExpectedStatus: []int{201}}}
	if err := rt.Wait(bad, time.Now()); err == nil || !strings.Contains(err.Error(), "超时") {
		t.Fatalf("expected timeout error, got %v", err)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	tcpStep := OrchestrationStep{ID: "t1", Kind: "probe", Probe: &Probe{
		Type: "tcp", TimeoutMs: 1000, IntervalMs: 30, TCP: &TCPProbe{Address: addr},
	}}
	if err := rt.Wait(tcpStep, time.Now()); err != nil {
		t.Fatalf("tcp probe while listening: %v", err)
	}
	_ = ln.Close()
	tcpBad := tcpStep
	tcpBad.ID = "t2"
	tcpBad.Probe = &Probe{Type: "tcp", TimeoutMs: 250, IntervalMs: 30, TCP: &TCPProbe{Address: addr}}
	if err := rt.Wait(tcpBad, time.Now()); err == nil {
		t.Fatalf("tcp probe should timeout after close")
	}

	missing := &Probe{Type: "http", HTTP: &HTTPProbe{URL: "${NOT_DEFINED}/health"}}
	if _, err := resolveProbe(ws, missing); err == nil {
		t.Fatalf("missing env var should fail")
	}
}
