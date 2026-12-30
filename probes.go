package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/nats-io/nats.go"
)

const (
	defaultProbeTimeoutMs  = 30000
	defaultProbeIntervalMs = 200
)

var envVarPattern = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}`)

type probeMessage struct {
	Subject    string
	Payload    []byte
	ReceivedAt time.Time
}

type natsSubState struct {
	subject string
	err     error
	sub     *nats.Subscription
	mu      sync.Mutex
	msgs    []probeMessage
}

type probeRuntime struct {
	ctx      context.Context
	ws       *Workspace
	steps    []OrchestrationStep
	conns    map[string]*nats.Conn
	natsSubs map[string]*natsSubState // key: step ID
	mu       sync.Mutex
}

func newProbeRuntime(ctx context.Context, ws *Workspace, steps []OrchestrationStep) *probeRuntime {
	return &probeRuntime{
		ctx:      ctx,
		ws:       ws,
		steps:    steps,
		conns:    map[string]*nats.Conn{},
		natsSubs: map[string]*natsSubState{},
	}
}

func (rt *probeRuntime) Close() {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	for _, st := range rt.natsSubs {
		if st.sub != nil {
			_ = st.sub.Unsubscribe()
		}
	}
	for _, conn := range rt.conns {
		conn.Close()
	}
	rt.conns = map[string]*nats.Conn{}
	rt.natsSubs = map[string]*natsSubState{}
}

func (rt *probeRuntime) Prepare() {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	for _, s := range rt.steps {
		if s.Probe == nil || s.Probe.Type != "nats" || s.Probe.NATS == nil {
			continue
		}
		p, err := resolveProbe(rt.ws, s.Probe)
		if err != nil {
			rt.natsSubs[s.ID] = &natsSubState{err: err}
			continue
		}
		state := &natsSubState{}
		rt.natsSubs[s.ID] = state
		conn, err := rt.getOrCreateConn(p.NATS)
		if err != nil {
			state.err = fmt.Errorf("NATS 连接失败: %w", err)
			continue
		}
		sub, err := conn.Subscribe(p.NATS.Subject, func(msg *nats.Msg) {
			state.mu.Lock()
			state.msgs = append(state.msgs, probeMessage{
				Subject:    msg.Subject,
				Payload:    append([]byte(nil), msg.Data...),
				ReceivedAt: time.Now(),
			})
			state.mu.Unlock()
		})
		if err != nil {
			state.err = fmt.Errorf("NATS 订阅失败: %w", err)
			continue
		}
		_ = conn.Flush()
		state.sub = sub
		state.subject = p.NATS.Subject
	}
}

func (rt *probeRuntime) getOrCreateConn(np *NATSProbe) (*nats.Conn, error) {
	key := np.URL
	if np.Auth != nil {
		key += "|" + np.Auth.User + "|" + np.Auth.Token
	}
	if c, ok := rt.conns[key]; ok {
		return c, nil
	}
	opts := []nats.Option{
		nats.Timeout(3 * time.Second),
		nats.NoEcho(),
	}
	if np.Auth != nil {
		if np.Auth.User != "" || np.Auth.Password != "" {
			opts = append(opts, nats.UserInfo(np.Auth.User, np.Auth.Password))
		}
		if np.Auth.Token != "" {
			opts = append(opts, nats.Token(np.Auth.Token))
		}
	}
	conn, err := nats.Connect(np.URL, opts...)
	if err != nil {
		return nil, err
	}
	rt.conns[key] = conn
	return conn, nil
}

func (rt *probeRuntime) Wait(step OrchestrationStep, runStart time.Time) error {
	if step.Probe == nil {
		return fmt.Errorf("检测步骤缺少配置")
	}
	p, err := resolveProbe(rt.ws, step.Probe)
	if err != nil {
		return err
	}
	timeout := time.Duration(p.TimeoutMs) * time.Millisecond
	if timeout <= 0 {
		timeout = defaultProbeTimeoutMs * time.Millisecond
	}
	interval := time.Duration(p.IntervalMs) * time.Millisecond
	if interval <= 0 {
		interval = defaultProbeIntervalMs * time.Millisecond
	}
	ctx, cancel := context.WithTimeout(rt.ctx, timeout)
	defer cancel()
	switch p.Type {
	case "nats":
		return rt.waitNATS(ctx, step.ID, p.NATS, runStart)
	case "http":
		return waitHTTP(ctx, p.HTTP, interval)
	case "tcp":
		return waitTCP(ctx, p.TCP, interval)
	default:
		return fmt.Errorf("不支持的检测类型：%s", p.Type)
	}
}

func (rt *probeRuntime) waitNATS(ctx context.Context, stepID string, np *NATSProbe, runStart time.Time) error {
	rt.mu.Lock()
	state := rt.natsSubs[stepID]
	rt.mu.Unlock()
	if state == nil {
		return fmt.Errorf("NATS 检测未初始化")
	}
	if state.err != nil {
		return state.err
	}
	lower := runStart
	if np.FreshnessMs > 0 {
		lower = time.Now().Add(-time.Duration(np.FreshnessMs) * time.Millisecond)
	}
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	check := func() (bool, error) {
		state.mu.Lock()
		defer state.mu.Unlock()
		for _, m := range state.msgs {
			if m.ReceivedAt.Before(lower) {
				continue
			}
			ok, err := matchPayload(np.Match, m.Payload)
			if err != nil {
				return false, err
			}
			if ok {
				return true, nil
			}
		}
		return false, nil
	}
	for {
		if ok, err := check(); err != nil {
			return err
		} else if ok {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("NATS 检测超时：%s", np.Subject)
		case <-ticker.C:
		}
	}
}

func waitHTTP(ctx context.Context, hp *HTTPProbe, interval time.Duration) error {
	client := &http.Client{Timeout: 2 * time.Second}
	method := strings.ToUpper(strings.TrimSpace(hp.Method))
	if method == "" {
		method = http.MethodGet
	}
	check := func() (bool, error) {
		req, err := http.NewRequestWithContext(ctx, method, hp.URL, nil)
		if err != nil {
			return false, err
		}
		for k, v := range hp.Headers {
			req.Header.Set(k, v)
		}
		resp, err := client.Do(req)
		if err != nil {
			return false, nil
		}
		defer resp.Body.Close()
		_, _ = io.Copy(io.Discard, resp.Body)
		if len(hp.ExpectedStatus) == 0 {
			return resp.StatusCode >= 200 && resp.StatusCode < 400, nil
		}
		for _, st := range hp.ExpectedStatus {
			if resp.StatusCode == st {
				return true, nil
			}
		}
		return false, nil
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		if ok, err := check(); err != nil {
			return err
		} else if ok {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("HTTP 检测超时：%s", hp.URL)
		case <-ticker.C:
		}
	}
}

func waitTCP(ctx context.Context, tp *TCPProbe, interval time.Duration) error {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		d := net.Dialer{Timeout: 1 * time.Second}
		c, err := d.DialContext(ctx, "tcp", tp.Address)
		if err == nil {
			_ = c.Close()
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("TCP 检测超时：%s", tp.Address)
		case <-ticker.C:
		}
	}
}

func resolveProbe(ws *Workspace, p *Probe) (*Probe, error) {
	out := cloneProbe(p)
	var err error
	expand := func(s string) string {
		if err != nil {
			return s
		}
		var innerErr error
		s = envVarPattern.ReplaceAllStringFunc(s, func(m string) string {
			name := envVarPattern.FindStringSubmatch(m)[1]
			if ws != nil {
				if v, ok := ws.EnvVars[name]; ok {
					return v
				}
			}
			if v, ok := os.LookupEnv(name); ok {
				return v
			}
			innerErr = fmt.Errorf("环境变量未定义：%s", name)
			return m
		})
		if innerErr != nil {
			err = innerErr
		}
		return s
	}
	if out.NATS != nil {
		out.NATS.URL = expand(out.NATS.URL)
		out.NATS.Subject = expand(out.NATS.Subject)
		if out.NATS.Match != nil {
			out.NATS.Match.Value = expand(out.NATS.Match.Value)
		}
	}
	if out.HTTP != nil {
		out.HTTP.URL = expand(out.HTTP.URL)
		for k, v := range out.HTTP.Headers {
			out.HTTP.Headers[k] = expand(v)
		}
	}
	if out.TCP != nil {
		out.TCP.Address = expand(out.TCP.Address)
	}
	if err != nil {
		return nil, err
	}
	return out, nil
}

func matchPayload(m *PayloadMatch, payload []byte) (bool, error) {
	if m == nil || strings.TrimSpace(m.Mode) == "" || strings.EqualFold(strings.TrimSpace(m.Mode), "any") {
		return true, nil
	}
	switch strings.ToLower(strings.TrimSpace(m.Mode)) {
	case "contains":
		return bytes.Contains(payload, []byte(m.Value)), nil
	case "regex":
		re, err := regexp.Compile(m.Value)
		if err != nil {
			return false, fmt.Errorf("报文匹配正则无效: %w", err)
		}
		return re.Match(payload), nil
	case "jsonequals":
		var v any
		if err := json.Unmarshal(payload, &v); err != nil {
			return false, nil
		}
		for _, part := range strings.Split(strings.TrimSpace(m.Path), ".") {
			if part == "" {
				continue
			}
			obj, ok := v.(map[string]any)
			if !ok {
				return false, nil
			}
			v, ok = obj[part]
			if !ok {
				return false, nil
			}
		}
		return fmt.Sprint(v) == m.Value, nil
	default:
		return false, fmt.Errorf("不支持的报文匹配模式：%s", m.Mode)
	}
}
