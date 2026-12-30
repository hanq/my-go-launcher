package main

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

func testWorkspace(ids ...string) *Workspace {
	ws := &Workspace{ID: "ws1", Name: "ws", Commands: []*LaunchCommand{}}
	for _, id := range ids {
		ws.Commands = append(ws.Commands, &LaunchCommand{ID: id, Name: id})
	}
	return ws
}

func TestLegacyOrchestrationMigration(t *testing.T) {
	ws := testWorkspace("base", "panel", "other")
	ws.Orchestration = &Orchestration{Nodes: []OrchestrationNode{
		{CommandID: "base", StopBefore: []string{"panel", "other"}, StartWaitMs: 200},
		{CommandID: "panel", DependsOn: []string{"base"}},
		{CommandID: "other", DependsOn: []string{"base"}, StopTimeoutMs: 1000},
	}}
	got, err := (&App{store: &Store{data: &stateFile{Workspaces: []*Workspace{ws}}}}).GetOrchestration(ws.ID)
	if err != nil || got == nil {
		t.Fatalf("GetOrchestration: %v, %v", got, err)
	}
	order := make([]string, 0, len(got.Steps))
	for _, s := range got.Steps {
		order = append(order, s.CommandID)
	}
	if !reflect.DeepEqual(order, []string{"base", "panel", "other"}) {
		t.Fatalf("migrated step order = %v", order)
	}
	if !reflect.DeepEqual(got.StopOrder, []string{"base", "panel", "other"}) {
		t.Fatalf("migrated stop order = %v", got.StopOrder)
	}
	if got.Steps[0].StartWaitMs != 200 {
		t.Fatalf("StartWaitMs not preserved: %+v", got.Steps[0])
	}
	if err := ValidateOrchestration(ws, got); err != nil {
		t.Fatalf("migrated orchestration invalid: %v", err)
	}
}

func TestPipelineValidationAndEmptySave(t *testing.T) {
	a := newTestApp(t)
	ws := testWorkspace("a", "b")
	a.store.data.Workspaces = append(a.store.data.Workspaces, ws)

	valid := &Orchestration{Steps: []OrchestrationStep{
		{ID: "s1", Kind: "command", CommandID: "a"},
		{ID: "s2", Kind: "probe", Probe: &Probe{Type: "http", HTTP: &HTTPProbe{URL: "http://127.0.0.1:1"}}},
		{ID: "s3", Kind: "command", CommandID: "b"},
	}}
	if err := a.SaveOrchestration(ws.ID, valid); err != nil {
		t.Fatalf("save valid: %v", err)
	}
	got, _ := a.GetOrchestration(ws.ID)
	if got == nil || len(got.Steps) != 3 {
		t.Fatalf("get saved = %+v", got)
	}
	if err := a.SaveOrchestration(ws.ID, &Orchestration{}); err == nil {
		t.Fatalf("空管道应当被拒绝，避免误恢复默认顺序")
	}
	dup := &Orchestration{Steps: []OrchestrationStep{
		{ID: "s1", Kind: "command", CommandID: "a"},
		{ID: "s2", Kind: "command", CommandID: "a"},
	}}
	if err := a.SaveOrchestration(ws.ID, dup); err == nil || !strings.Contains(err.Error(), "重复") {
		t.Fatalf("duplicate command should fail: %v", err)
	}
	badProbe := &Orchestration{Steps: []OrchestrationStep{
		{ID: "s1", Kind: "command", CommandID: "a"},
		{ID: "s2", Kind: "probe", Probe: &Probe{Type: "nats"}},
	}}
	if err := a.SaveOrchestration(ws.ID, badProbe); err == nil {
		t.Fatalf("missing nats config should fail")
	}
	if err := a.ResetOrchestration(ws.ID); err != nil {
		t.Fatalf("ResetOrchestration: %v", err)
	}
	if got, _ := a.GetOrchestration(ws.ID); got != nil {
		t.Fatalf("after reset should be nil: %+v", got)
	}
}

func TestDefaultStopOrderReverse(t *testing.T) {
	ws := testWorkspace("a", "b", "c")
	ws.Orchestration = &Orchestration{Steps: []OrchestrationStep{
		{ID: "s1", Kind: "command", CommandID: "a"},
		{ID: "s2", Kind: "command", CommandID: "b"},
		{ID: "s3", Kind: "probe", Probe: &Probe{Type: "tcp", TCP: &TCPProbe{Address: "127.0.0.1:1"}}},
		{ID: "s4", Kind: "command", CommandID: "c"},
	}}
	plan, err := buildOrchestrationPlan(ws)
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	if !reflect.DeepEqual(plan.StopOrder, []string{"c", "b", "a"}) {
		t.Fatalf("default stop order = %v", plan.StopOrder)
	}
}

func TestWhenStepSkippedAndProbeFailureResult(t *testing.T) {
	a := newTestApp(t)
	ws := testWorkspace("c1")
	ws.Orchestration = &Orchestration{Steps: []OrchestrationStep{
		{ID: "s1", Kind: "command", CommandID: "c1"},
		{ID: "p1", Kind: "probe", WhenStepID: "not-in-pipeline", Probe: &Probe{
			Type: "http", TimeoutMs: 5000, IntervalMs: 100, HTTP: &HTTPProbe{URL: "http://127.0.0.1:1"},
		}},
	}}
	a.store.data.Workspaces = append(a.store.data.Workspaces, ws)
	a.runner.procs["c1"] = &proc{appID: "c1", done: make(chan struct{})}
	begin := time.Now()
	res, err := a.StartAll(ws.ID)
	if err != nil {
		t.Fatalf("StartAll: %v", err)
	}
	if time.Since(begin) > 800*time.Millisecond {
		t.Fatalf("whenStepId missing should skip immediately, elapsed=%v", time.Since(begin))
	}
	ev, _ := a.GetOrchestrationState(ws.ID)
	if ev == nil || ev.Steps[1].Status != "skipped" || !strings.Contains(ev.Steps[1].Message, "不在管道") {
		t.Fatalf("probe step should be skipped: %+v", ev)
	}
	_ = res

	ws.Orchestration = &Orchestration{Steps: []OrchestrationStep{
		{ID: "s1", Kind: "command", CommandID: "c1"},
		{ID: "p2", Kind: "probe", ContinueOnError: true, Probe: &Probe{
			Type: "http", TimeoutMs: 250, IntervalMs: 30, HTTP: &HTTPProbe{URL: "http://127.0.0.1:1", ExpectedStatus: []int{200}},
		}},
	}}
	_ = a.store.Update(ws)
	res, err = a.StartAll(ws.ID)
	if err != nil {
		t.Fatalf("StartAll failure case: %v", err)
	}
	if _, ok := res["step:p2"]; !ok {
		t.Fatalf("probe failure missing from result map: %+v", res)
	}
	ev, _ = a.GetOrchestrationState(ws.ID)
	if ev == nil || ev.Error == "" || ev.Steps[1].Status != "failed" {
		t.Fatalf("probe failure missing in event: %+v", ev)
	}
}

func TestStopAllCancelsWaitingProbe(t *testing.T) {
	a := newTestApp(t)
	ws := testWorkspace("c1")
	ws.Orchestration = &Orchestration{Steps: []OrchestrationStep{
		{ID: "p1", Kind: "probe", Probe: &Probe{
			Type: "http", TimeoutMs: 10000, IntervalMs: 100, HTTP: &HTTPProbe{URL: "http://127.0.0.1:1"},
		}},
		{ID: "s1", Kind: "command", CommandID: "c1"},
	}}
	a.store.data.Workspaces = append(a.store.data.Workspaces, ws)

	startRes := make(chan map[string]string, 1)
	startErr := make(chan error, 1)
	go func() {
		res, err := a.StartAll(ws.ID)
		startRes <- res
		startErr <- err
	}()
	deadline := time.Now().Add(2 * time.Second)
	for {
		ev, _ := a.GetOrchestrationState(ws.ID)
		if ev != nil && len(ev.Steps) > 0 && ev.Steps[0].Status == "waiting" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("probe never entered waiting")
		}
		time.Sleep(20 * time.Millisecond)
	}
	stopDone := make(chan error, 1)
	go func() { stopDone <- a.StopAll(ws.ID) }()
	select {
	case err := <-stopDone:
		if err != nil {
			t.Fatalf("StopAll: %v", err)
		}
	case <-time.After(1500 * time.Millisecond):
		t.Fatal("StopAll blocked by waiting probe")
	}
	select {
	case res := <-startRes:
		if res["c1"] != "skipped" {
			t.Fatalf("command after canceled probe should be skipped: %+v", res)
		}
	case <-time.After(1500 * time.Millisecond):
		t.Fatal("StartAll did not return after cancel")
	}
	select {
	case err := <-startErr:
		if err != nil {
			t.Fatalf("StartAll after cancel: %v", err)
		}
	case <-time.After(1500 * time.Millisecond):
		t.Fatal("StartAll error channel not returned")
	}
	ev, _ := a.GetOrchestrationState(ws.ID)
	if ev == nil || ev.Action != "stop" || ev.Phase != "done" {
		t.Fatalf("latest event should be stop done: %+v", ev)
	}
	if ev.Steps[0].CommandID != "c1" || ev.Steps[0].Message != "未在运行" {
		t.Fatalf("command should not have been started after cancel: %+v", ev.Steps[0])
	}
}

func TestDeleteCommandCleansOrchestration(t *testing.T) {
	a := newTestApp(t)
	ws := testWorkspace("a", "b", "c")
	ws.Orchestration = &Orchestration{Steps: []OrchestrationStep{
		{ID: "cmd:a", Kind: "command", CommandID: "a"},
		{ID: "p", Kind: "probe", Probe: &Probe{Type: "tcp", TCP: &TCPProbe{Address: "127.0.0.1:1"}}},
		{ID: "cmd:b", Kind: "command", CommandID: "b"},
	}}
	a.store.data.Workspaces = append(a.store.data.Workspaces, ws)
	if err := a.DeleteCommand(ws.ID, "b"); err != nil {
		t.Fatalf("DeleteCommand: %v", err)
	}
	got := a.store.Get(ws.ID)
	if got == nil || got.Orchestration == nil || len(got.Orchestration.Steps) != 2 {
		t.Fatalf("orchestration not cleaned: %+v", got)
	}
	for _, s := range got.Orchestration.Steps {
		if s.CommandID == "b" {
			t.Fatalf("removed command still in steps: %+v", s)
		}
	}
}
