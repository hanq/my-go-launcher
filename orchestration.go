package main

import (
	"fmt"
	"strings"
	"time"
)

const orchestrationEventName = "orchestration:progress"

// OrchestrationPlan 由编排配置计算出的启动/停止顺序。
type OrchestrationPlan struct {
	StartOrder []string
	StopOrder  []string
	Nodes      map[string]OrchestrationNode
}

// GetOrchestration 返回工作区显式配置的编排；未配置返回 nil。
func (a *App) GetOrchestration(workspaceID string) (*Orchestration, error) {
	ws := a.store.Get(workspaceID)
	if ws == nil {
		return nil, fmt.Errorf("工作区不存在")
	}
	if ws.Orchestration == nil {
		return nil, nil
	}
	return ws.Orchestration.Clone(), nil
}

// SaveOrchestration 校验并持久化编排配置。空配置等价于清除编排。
func (a *App) SaveOrchestration(workspaceID string, o *Orchestration) error {
	ws := a.store.Get(workspaceID)
	if ws == nil {
		return fmt.Errorf("工作区不存在")
	}
	normalized := normalizeOrchestration(o)
	if err := ValidateOrchestration(ws, normalized); err != nil {
		return err
	}
	if normalized == nil || len(normalized.Nodes) == 0 {
		ws.Orchestration = nil
	} else {
		ws.Orchestration = normalized
	}
	return a.store.Update(ws)
}

// ValidateOrchestration 校验编排配置（不持久化），供保存前与前端实时校验。
func (a *App) ValidateOrchestration(workspaceID string, o *Orchestration) error {
	ws := a.store.Get(workspaceID)
	if ws == nil {
		return fmt.Errorf("工作区不存在")
	}
	return ValidateOrchestration(ws, normalizeOrchestration(o))
}

// ResetOrchestration 清除编排配置，恢复为按工作区指令列表顺序执行。
func (a *App) ResetOrchestration(workspaceID string) error {
	ws := a.store.Get(workspaceID)
	if ws == nil {
		return fmt.Errorf("工作区不存在")
	}
	ws.Orchestration = nil
	return a.store.Update(ws)
}

// GetOrchestrationState 返回最近一次编排执行进度。
func (a *App) GetOrchestrationState(workspaceID string) (*OrchestrationEvent, error) {
	a.orchStateMu.Lock()
	defer a.orchStateMu.Unlock()
	ev, ok := a.orchState[workspaceID]
	if !ok {
		return nil, nil
	}
	copied := ev
	copied.Steps = append([]OrchestrationStepResult(nil), ev.Steps...)
	return &copied, nil
}

// normalizeOrchestration trim、去空、去重并归零负数参数。
func normalizeOrchestration(o *Orchestration) *Orchestration {
	if o == nil {
		return nil
	}
	out := &Orchestration{Nodes: make([]OrchestrationNode, 0, len(o.Nodes))}
	seen := map[string]bool{}
	for _, n := range o.Nodes {
		id := strings.TrimSpace(n.CommandID)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		node := OrchestrationNode{
			CommandID:       id,
			DependsOn:       normalizeRefs(n.DependsOn, id),
			StopBefore:      normalizeRefs(n.StopBefore, id),
			StartWaitMs:     n.StartWaitMs,
			StopTimeoutMs:   n.StopTimeoutMs,
			ContinueOnError: n.ContinueOnError,
		}
		if node.StartWaitMs < 0 {
			node.StartWaitMs = 0
		}
		if node.StopTimeoutMs < 0 {
			node.StopTimeoutMs = 0
		}
		out.Nodes = append(out.Nodes, node)
	}
	return out
}

func normalizeRefs(refs []string, self string) []string {
	if len(refs) == 0 {
		return nil
	}
	out := make([]string, 0, len(refs))
	seen := map[string]bool{}
	for _, r := range refs {
		id := strings.TrimSpace(r)
		if id == "" || id == self || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// ValidateOrchestration 校验节点引用、重复定义、自依赖以及启动/停止 DAG 无环。
func ValidateOrchestration(ws *Workspace, o *Orchestration) error {
	if o == nil || len(o.Nodes) == 0 {
		return nil
	}
	cmdSet := map[string]bool{}
	for _, c := range ws.Commands {
		cmdSet[c.ID] = true
	}
	nodeSet := map[string]bool{}
	for _, n := range o.Nodes {
		if n.CommandID == "" {
			return fmt.Errorf("编排节点 commandId 不能为空")
		}
		if !cmdSet[n.CommandID] {
			return fmt.Errorf("编排节点引用了不存在的启动指令：%s", n.CommandID)
		}
		if nodeSet[n.CommandID] {
			return fmt.Errorf("编排节点重复：%s", n.CommandID)
		}
		nodeSet[n.CommandID] = true
	}
	for _, n := range o.Nodes {
		for _, dep := range n.DependsOn {
			if dep == n.CommandID {
				return fmt.Errorf("编排节点 %s 不能依赖自身", n.CommandID)
			}
			if !nodeSet[dep] {
				return fmt.Errorf("编排节点 %s 的依赖不存在：%s", n.CommandID, dep)
			}
		}
		for _, before := range n.StopBefore {
			if before == n.CommandID {
				return fmt.Errorf("编排节点 %s 不能配置自身停止优先", n.CommandID)
			}
			if !nodeSet[before] {
				return fmt.Errorf("编排节点 %s 的停止优先目标不存在：%s", n.CommandID, before)
			}
		}
	}
	if _, err := buildStartOrder(o.Nodes); err != nil {
		return err
	}
	if _, err := buildStopOrder(o.Nodes); err != nil {
		return err
	}
	return nil
}

func buildStartOrder(nodes []OrchestrationNode) ([]string, error) {
	ids := make([]string, 0, len(nodes))
	edges := map[string][]string{}
	for _, n := range nodes {
		ids = append(ids, n.CommandID)
	}
	for _, n := range nodes {
		for _, dep := range n.DependsOn {
			edges[dep] = append(edges[dep], n.CommandID) // dep -> node
		}
	}
	return topoSort(ids, edges, "启动")
}

func buildStopOrder(nodes []OrchestrationNode) ([]string, error) {
	ids := make([]string, 0, len(nodes))
	for _, n := range nodes {
		ids = append(ids, n.CommandID)
	}
	// 显式 stopBefore 优先于依赖关系推导出的默认停止顺序：
	// 例如 panel-app dependsOn base-app（启动顺序），但 base-app stopBefore panel-app
	//（先切断自动拉起再停子应用）时，显式停止方向覆盖默认反向依赖，不构成循环。
	explicit := map[string][]string{}
	for _, n := range nodes {
		for _, before := range n.StopBefore {
			explicit[n.CommandID] = append(explicit[n.CommandID], before)
		}
	}
	if _, err := topoSort(ids, copyEdges(explicit), "停止"); err != nil {
		return nil, err
	}
	edges := copyEdges(explicit)
	for _, n := range nodes {
		for _, dep := range n.DependsOn {
			// 依赖者先停：n -> dep；若显式约束已要求 dep 先于 n 停，则跳过该默认边
			if hasPath(explicit, dep, n.CommandID) {
				continue
			}
			candidate := copyEdges(edges)
			candidate[n.CommandID] = append(candidate[n.CommandID], dep)
			if _, err := topoSort(ids, copyEdges(candidate), "停止"); err != nil {
				continue // 跳过会与已有停止约束成环的默认反向依赖边
			}
			edges = candidate
		}
	}
	return topoSort(ids, edges, "停止")
}

func copyEdges(src map[string][]string) map[string][]string {
	out := make(map[string][]string, len(src))
	for k, v := range src {
		out[k] = append([]string(nil), v...)
	}
	return out
}

func hasPath(edges map[string][]string, from, to string) bool {
	if from == to {
		return true
	}
	seen := map[string]bool{from: true}
	queue := []string{from}
	for len(queue) > 0 {
		u := queue[0]
		queue = queue[1:]
		for _, v := range edges[u] {
			if v == to {
				return true
			}
			if !seen[v] {
				seen[v] = true
				queue = append(queue, v)
			}
		}
	}
	return false
}

func topoSort(ids []string, edges map[string][]string, label string) ([]string, error) {
	index := make(map[string]int, len(ids))
	for i, id := range ids {
		index[id] = i
	}
	indeg := make(map[string]int, len(ids))
	for _, id := range ids {
		indeg[id] = 0
	}
	// 去重边，避免重复依赖导致入度重复计算
	for u, targets := range edges {
		seen := map[string]bool{}
		clean := make([]string, 0, len(targets))
		for _, v := range targets {
			if seen[v] || u == v {
				continue
			}
			seen[v] = true
			clean = append(clean, v)
			indeg[v]++
		}
		edges[u] = clean
	}
	used := map[string]bool{}
	order := make([]string, 0, len(ids))
	for len(order) < len(ids) {
		picked := ""
		pickedIdx := len(ids) + 1
		for _, id := range ids {
			if used[id] || indeg[id] != 0 {
				continue
			}
			if index[id] < pickedIdx {
				picked = id
				pickedIdx = index[id]
			}
		}
		if picked == "" {
			remaining := make([]string, 0)
			for _, id := range ids {
				if !used[id] {
					remaining = append(remaining, id)
				}
			}
			return nil, fmt.Errorf("%s编排存在循环依赖：%s", label, strings.Join(remaining, " → "))
		}
		used[picked] = true
		order = append(order, picked)
		for _, v := range edges[picked] {
			indeg[v]--
		}
	}
	return order, nil
}

// effectiveOrchestration 返回用于执行的编排：未配置时按指令列表顺序生成等价节点。
func effectiveOrchestration(ws *Workspace) *Orchestration {
	if ws.Orchestration != nil && len(ws.Orchestration.Nodes) > 0 {
		return normalizeOrchestration(ws.Orchestration)
	}
	nodes := make([]OrchestrationNode, 0, len(ws.Commands))
	for _, c := range ws.Commands {
		nodes = append(nodes, OrchestrationNode{CommandID: c.ID})
	}
	return &Orchestration{Nodes: nodes}
}

func buildOrchestrationPlan(ws *Workspace) (*OrchestrationPlan, error) {
	o := effectiveOrchestration(ws)
	if err := ValidateOrchestration(ws, o); err != nil {
		return nil, err
	}
	start, err := buildStartOrder(o.Nodes)
	if err != nil {
		return nil, err
	}
	stop, err := buildStopOrder(o.Nodes)
	if err != nil {
		return nil, err
	}
	nodes := make(map[string]OrchestrationNode, len(o.Nodes))
	for _, n := range o.Nodes {
		nodes[n.CommandID] = n
	}
	return &OrchestrationPlan{StartOrder: start, StopOrder: stop, Nodes: nodes}, nil
}

func commandName(ws *Workspace, commandID string) string {
	for _, c := range ws.Commands {
		if c.ID == commandID {
			return c.Name
		}
	}
	return commandID
}

func removeOrchestrationCommand(ws *Workspace, commandID string) {
	if ws == nil || ws.Orchestration == nil {
		return
	}
	out := make([]OrchestrationNode, 0, len(ws.Orchestration.Nodes))
	for _, n := range ws.Orchestration.Nodes {
		if n.CommandID == commandID {
			continue
		}
		n.DependsOn = removeRef(n.DependsOn, commandID)
		n.StopBefore = removeRef(n.StopBefore, commandID)
		out = append(out, n)
	}
	if len(out) == 0 {
		ws.Orchestration = nil
		return
	}
	ws.Orchestration.Nodes = out
}

func removeRef(refs []string, target string) []string {
	if len(refs) == 0 {
		return refs
	}
	out := make([]string, 0, len(refs))
	for _, r := range refs {
		if r != target {
			out = append(out, r)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func (a *App) emitOrchestration(ev OrchestrationEvent) {
	copied := ev
	copied.Steps = append([]OrchestrationStepResult(nil), ev.Steps...)
	a.orchStateMu.Lock()
	a.orchState[ev.WorkspaceID] = copied
	a.orchStateMu.Unlock()
	a.emit(orchestrationEventName, copied)
}

func makeSteps(ws *Workspace, order []string) []OrchestrationStepResult {
	steps := make([]OrchestrationStepResult, len(order))
	for i, cid := range order {
		steps[i] = OrchestrationStepResult{
			CommandID: cid,
			Name:      commandName(ws, cid),
			Status:    "pending",
		}
	}
	return steps
}

// startAllOrchestrated 按启动 DAG 顺序执行全部启动。
func (a *App) startAllOrchestrated(ws *Workspace) (map[string]string, error) {
	plan, err := buildOrchestrationPlan(ws)
	if err != nil {
		return nil, err
	}
	steps := makeSteps(ws, plan.StartOrder)
	result := map[string]string{}
	a.emitOrchestration(OrchestrationEvent{
		WorkspaceID: ws.ID,
		Action:      "start",
		Phase:       "running",
		Steps:       steps,
	})

	aborted := false
	for i, cid := range plan.StartOrder {
		node := plan.Nodes[cid]
		if aborted {
			steps[i].Status = "skipped"
			steps[i].Message = "前置步骤失败，未执行"
			result[cid] = "skipped"
			continue
		}
		if a.runner.IsRunning(cid) {
			steps[i].Status = "skipped"
			steps[i].Message = "已在运行"
			steps[i].PID = a.runner.ManagedPID(cid)
			result[cid] = "skipped"
			a.emitOrchestration(OrchestrationEvent{
				WorkspaceID: ws.ID,
				Action:      "start",
				Phase:       "running",
				Current:     cid,
				Steps:       steps,
			})
			continue
		}

		steps[i].Status = "starting"
		steps[i].Message = ""
		a.emitOrchestration(OrchestrationEvent{
			WorkspaceID: ws.ID,
			Action:      "start",
			Phase:       "running",
			Current:     cid,
			Steps:       steps,
		})

		if err := a.start(cid, "run"); err != nil {
			steps[i].Status = "failed"
			steps[i].Message = err.Error()
			steps[i].PID = 0
			result[cid] = err.Error()
			a.emitOrchestration(OrchestrationEvent{
				WorkspaceID: ws.ID,
				Action:      "start",
				Phase:       "running",
				Current:     cid,
				Steps:       steps,
			})
			if !node.ContinueOnError {
				aborted = true
			}
			continue
		}
		steps[i].PID = a.runner.ManagedPID(cid)

		if node.StartWaitMs > 0 {
			steps[i].Status = "waiting"
			steps[i].Message = fmt.Sprintf("等待 %dms", node.StartWaitMs)
			a.emitOrchestration(OrchestrationEvent{
				WorkspaceID: ws.ID,
				Action:      "start",
				Phase:       "running",
				Current:     cid,
				Steps:       steps,
			})
			time.Sleep(time.Duration(node.StartWaitMs) * time.Millisecond)
			if !a.runner.IsRunning(cid) {
				msg := "启动后进程已退出"
				steps[i].Status = "failed"
				steps[i].Message = msg
				steps[i].PID = 0
				result[cid] = msg
				a.emitOrchestration(OrchestrationEvent{
					WorkspaceID: ws.ID,
					Action:      "start",
					Phase:       "running",
					Current:     cid,
					Steps:       steps,
				})
				if !node.ContinueOnError {
					aborted = true
				}
				continue
			}
		}

		steps[i].Status = "running"
		steps[i].Message = ""
		result[cid] = "started"
		a.emitOrchestration(OrchestrationEvent{
			WorkspaceID: ws.ID,
			Action:      "start",
			Phase:       "running",
			Current:     cid,
			Steps:       steps,
		})
	}

	a.emitOrchestration(OrchestrationEvent{
		WorkspaceID: ws.ID,
		Action:      "start",
		Phase:       "done",
		Steps:       steps,
	})
	return result, nil
}

// stopAllOrchestrated 按停止 DAG 顺序执行全部停止：前一步确认退出后再执行下一步。
func (a *App) stopAllOrchestrated(ws *Workspace) error {
	plan, err := buildOrchestrationPlan(ws)
	if err != nil {
		return err
	}
	steps := makeSteps(ws, plan.StopOrder)
	a.emitOrchestration(OrchestrationEvent{
		WorkspaceID: ws.ID,
		Action:      "stop",
		Phase:       "running",
		Steps:       steps,
	})

	var failures []string
	aborted := false
	for i, cid := range plan.StopOrder {
		node := plan.Nodes[cid]
		if aborted {
			steps[i].Status = "skipped"
			steps[i].Message = "前置步骤失败，未执行"
			continue
		}
		if !a.runner.IsRunning(cid) {
			steps[i].Status = "skipped"
			steps[i].Message = "未在运行"
			a.emitOrchestration(OrchestrationEvent{
				WorkspaceID: ws.ID,
				Action:      "stop",
				Phase:       "running",
				Current:     cid,
				Steps:       steps,
			})
			continue
		}

		steps[i].Status = "stopping"
		steps[i].PID = a.runner.ManagedPID(cid)
		a.emitOrchestration(OrchestrationEvent{
			WorkspaceID: ws.ID,
			Action:      "stop",
			Phase:       "running",
			Current:     cid,
			Steps:       steps,
		})

		timeout := time.Duration(node.StopTimeoutMs) * time.Millisecond
		err := a.runner.StopWithTimeout(cid, timeout, false)
		if err == nil && a.runner.IsRunning(cid) {
			err = fmt.Errorf("停止后进程仍存活")
		}
		if err != nil {
			steps[i].Status = "failed"
			steps[i].Message = err.Error()
			failures = append(failures, fmt.Sprintf("%s: %v", steps[i].Name, err))
			a.emitOrchestration(OrchestrationEvent{
				WorkspaceID: ws.ID,
				Action:      "stop",
				Phase:       "running",
				Current:     cid,
				Steps:       steps,
			})
			if !node.ContinueOnError {
				aborted = true
			}
			continue
		}

		steps[i].Status = "stopped"
		steps[i].Message = ""
		steps[i].PID = 0
		a.emitOrchestration(OrchestrationEvent{
			WorkspaceID: ws.ID,
			Action:      "stop",
			Phase:       "running",
			Current:     cid,
			Steps:       steps,
		})
	}

	errMsg := strings.Join(failures, "；")
	a.emitOrchestration(OrchestrationEvent{
		WorkspaceID: ws.ID,
		Action:      "stop",
		Phase:       "done",
		Error:       errMsg,
		Steps:       steps,
	})
	if errMsg != "" {
		return fmt.Errorf("部分应用停止失败：%s", errMsg)
	}
	return nil
}
