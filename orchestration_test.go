package main

import (
	"reflect"
	"strings"
	"testing"
)

func testWorkspace(ids ...string) *Workspace {
	ws := &Workspace{ID: "ws1", Name: "ws", Commands: []*LaunchCommand{}}
	for _, id := range ids {
		ws.Commands = append(ws.Commands, &LaunchCommand{ID: id, Name: id})
	}
	return ws
}

func TestOrchestrationPlanStartStopOrder(t *testing.T) {
	ws := testWorkspace("base", "panel", "other")
	ws.Orchestration = &Orchestration{Nodes: []OrchestrationNode{
		{CommandID: "base", StopBefore: []string{"panel", "other"}},
		{CommandID: "panel", DependsOn: []string{"base"}},
		{CommandID: "other", DependsOn: []string{"base"}},
	}}
	if err := ValidateOrchestration(ws, ws.Orchestration); err != nil {
		t.Fatalf("ValidateOrchestration: %v", err)
	}
	plan, err := buildOrchestrationPlan(ws)
	if err != nil {
		t.Fatalf("buildOrchestrationPlan: %v", err)
	}
	if !reflect.DeepEqual(plan.StartOrder, []string{"base", "panel", "other"}) {
		t.Fatalf("StartOrder = %v", plan.StartOrder)
	}
	// 显式 stopBefore 优先：base 必须最先停止，不被 panel dependsOn base 的反向依赖覆盖
	if len(plan.StopOrder) != 3 || plan.StopOrder[0] != "base" {
		t.Fatalf("StopOrder = %v, want base first", plan.StopOrder)
	}
	if !reflect.DeepEqual(plan.StopOrder, []string{"base", "panel", "other"}) {
		t.Fatalf("StopOrder = %v", plan.StopOrder)
	}
}

func TestOrchestrationValidationCycle(t *testing.T) {
	ws := testWorkspace("a", "b")
	o := &Orchestration{Nodes: []OrchestrationNode{
		{CommandID: "a", DependsOn: []string{"b"}},
		{CommandID: "b", DependsOn: []string{"a"}},
	}}
	err := ValidateOrchestration(ws, o)
	if err == nil || !strings.Contains(err.Error(), "循环依赖") {
		t.Fatalf("expected cycle error, got %v", err)
	}
}

func TestOrchestrationValidationMissingNode(t *testing.T) {
	ws := testWorkspace("a")
	o := &Orchestration{Nodes: []OrchestrationNode{
		{CommandID: "a", DependsOn: []string{"ghost"}},
	}}
	err := ValidateOrchestration(ws, o)
	if err == nil || !strings.Contains(err.Error(), "依赖不存在") {
		t.Fatalf("expected missing dependency error, got %v", err)
	}
}

func TestLegacyPlanFallsBackToCommandOrder(t *testing.T) {
	ws := testWorkspace("a", "b", "c")
	plan, err := buildOrchestrationPlan(ws)
	if err != nil {
		t.Fatalf("buildOrchestrationPlan: %v", err)
	}
	if !reflect.DeepEqual(plan.StartOrder, []string{"a", "b", "c"}) {
		t.Fatalf("StartOrder = %v", plan.StartOrder)
	}
	if !reflect.DeepEqual(plan.StopOrder, []string{"a", "b", "c"}) {
		t.Fatalf("StopOrder = %v", plan.StopOrder)
	}
}

func TestSaveGetResetOrchestration(t *testing.T) {
	a := newTestApp(t)
	ws := testWorkspace("a", "b")
	a.store.data.Workspaces = append(a.store.data.Workspaces, ws)

	o := &Orchestration{Nodes: []OrchestrationNode{
		{CommandID: "a", StopBefore: []string{"b"}, StartWaitMs: 200},
		{CommandID: "b", DependsOn: []string{"a"}},
	}}
	if err := a.SaveOrchestration(ws.ID, o); err != nil {
		t.Fatalf("SaveOrchestration: %v", err)
	}
	got, err := a.GetOrchestration(ws.ID)
	if err != nil || got == nil || len(got.Nodes) != 2 {
		t.Fatalf("GetOrchestration = %+v, err=%v", got, err)
	}
	if err := a.ResetOrchestration(ws.ID); err != nil {
		t.Fatalf("ResetOrchestration: %v", err)
	}
	got, err = a.GetOrchestration(ws.ID)
	if err != nil || got != nil {
		t.Fatalf("after reset GetOrchestration = %+v, err=%v", got, err)
	}
}

func TestDeleteCommandCleansOrchestration(t *testing.T) {
	a := newTestApp(t)
	ws := testWorkspace("a", "b", "c")
	ws.Orchestration = &Orchestration{Nodes: []OrchestrationNode{
		{CommandID: "a", StopBefore: []string{"b"}, DependsOn: []string{"b"}},
		{CommandID: "b"},
		{CommandID: "c", DependsOn: []string{"b"}, StopBefore: []string{"a"}},
	}}
	a.store.data.Workspaces = append(a.store.data.Workspaces, ws)

	if err := a.DeleteCommand(ws.ID, "b"); err != nil {
		t.Fatalf("DeleteCommand: %v", err)
	}
	got := a.store.Get(ws.ID)
	if got == nil || got.Orchestration == nil || len(got.Orchestration.Nodes) != 2 {
		t.Fatalf("orchestration not cleaned: %+v", got)
	}
	for _, n := range got.Orchestration.Nodes {
		for _, ref := range append(append([]string{}, n.DependsOn...), n.StopBefore...) {
			if ref == "b" {
				t.Fatalf("stale ref %q remains in %+v", ref, n)
			}
		}
	}
}
