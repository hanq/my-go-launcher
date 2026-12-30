package main

import (
	"context"
	"fmt"
	"strings"
	"time"
)

const orchestrationEventName = "orchestration:progress"

type OrchestrationPlan struct {
	Steps     []OrchestrationStep
	StopOrder []string // commandID 列表
}

func (a *App) GetOrchestration(workspaceID string) (*Orchestration, error) {
	ws := a.store.Get(workspaceID)
	if ws == nil {
		return nil, fmt.Errorf("工作区不存在")
	}
	if ws.Orchestration == nil {
		return nil, nil
	}
	return normalizeOrchestration(ws.Orchestration), nil
}

func (a *App) SaveOrchestration(workspaceID string, o *Orchestration) error {
	ws := a.store.Get(workspaceID)
	if ws == nil {
		return fmt.Errorf("工作区不存在")
	}
	normalized := normalizeOrchestration(o)
	if err := ValidateOrchestration(ws, normalized); err != nil {
		return err
	}
	ws.Orchestration = normalized
	return a.store.Update(ws)
}

func (a *App) ValidateOrchestration(workspaceID string, o *Orchestration) error {
	ws := a.store.Get(workspaceID)
	if ws == nil {
		return fmt.Errorf("工作区不存在")
	}
	return ValidateOrchestration(ws, normalizeOrchestration(o))
}

func (a *App) ResetOrchestration(workspaceID string) error {
	ws := a.store.Get(workspaceID)
	if ws == nil {
		return fmt.Errorf("工作区不存在")
	}
	ws.Orchestration = nil
	return a.store.Update(ws)
}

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

// normalizeOrchestration 归一化并对旧 DAG 节点做一次性迁移；保持幂等、不修改原对象。
func normalizeOrchestration(o *Orchestration) *Orchestration {
	if o == nil {
		return nil
	}
	if len(o.Steps) == 0 && len(o.Nodes) > 0 {
		return migrateLegacyOrchestration(o.Nodes)
	}
	out := &Orchestration{Steps: make([]OrchestrationStep, 0, len(o.Steps)), StopOrder: append([]string(nil), o.StopOrder...)}
	for i, raw := range o.Steps {
		s := cloneStep(raw)
		s.ID = strings.TrimSpace(s.ID)
		s.Kind = strings.ToLower(strings.TrimSpace(s.Kind))
		s.CommandID = strings.TrimSpace(s.CommandID)
		s.WhenStepID = strings.TrimSpace(s.WhenStepID)
		if s.Kind == "" {
			switch {
			case s.CommandID != "":
				s.Kind = "command"
			case s.Probe != nil:
				s.Kind = "probe"
			}
		}
		if s.ID == "" {
			if s.Kind == "command" && s.CommandID != "" {
				s.ID = "cmd:" + s.CommandID
			} else {
				s.ID = fmt.Sprintf("step-%d", i+1)
			}
		}
		if s.StartWaitMs < 0 {
			s.StartWaitMs = 0
		}
		if s.StopTimeoutMs < 0 {
			s.StopTimeoutMs = 0
		}
		if s.Probe != nil {
			s.Probe.Type = strings.ToLower(strings.TrimSpace(s.Probe.Type))
			if s.Probe.TimeoutMs < 0 {
				s.Probe.TimeoutMs = 0
			}
			if s.Probe.IntervalMs < 0 {
				s.Probe.IntervalMs = 0
			}
		}
		out.Steps = append(out.Steps, s)
	}
	return out
}

// migrateLegacyOrchestration 把旧 nodes（DAG）转换为线性 steps，并保留旧启动/停止顺序。
func migrateLegacyOrchestration(nodes []OrchestrationNode) *Orchestration {
	startOrder, err := buildLegacyStartOrder(nodes)
	if err != nil {
		startOrder = make([]string, 0, len(nodes))
		for _, n := range nodes {
			startOrder = append(startOrder, n.CommandID)
		}
	}
	stopOrder, err := buildLegacyStopOrder(nodes)
	if err != nil {
		stopOrder = nil
	}
	nodeMap := make(map[string]OrchestrationNode, len(nodes))
	for _, n := range nodes {
		nodeMap[n.CommandID] = n
	}
	out := &Orchestration{Steps: make([]OrchestrationStep, 0, len(startOrder)), StopOrder: stopOrder}
	for _, cid := range startOrder {
		n := nodeMap[cid]
		out.Steps = append(out.Steps, OrchestrationStep{
			ID:              "cmd:" + cid,
			Kind:            "command",
			CommandID:       cid,
			StartWaitMs:     n.StartWaitMs,
			StopTimeoutMs:   n.StopTimeoutMs,
			ContinueOnError: n.ContinueOnError,
		})
	}
	return out
}

// ValidateOrchestration 校验管道配置（纯函数）。
func ValidateOrchestration(ws *Workspace, o *Orchestration) error {
	if o == nil || len(o.Steps) == 0 {
		return fmt.Errorf("编排至少需要一个启动指令步骤")
	}
	cmdSet := map[string]bool{}
	for _, c := range ws.Commands {
		cmdSet[c.ID] = true
	}
	stepSet := map[string]bool{}
	cmdSteps := map[string]bool{}
	cmdCount := 0
	for _, s := range o.Steps {
		if s.ID == "" {
			return fmt.Errorf("编排步骤缺少 ID")
		}
		if stepSet[s.ID] {
			return fmt.Errorf("编排步骤 ID 重复：%s", s.ID)
		}
		stepSet[s.ID] = true
		switch s.Kind {
		case "command":
			if s.CommandID == "" {
				return fmt.Errorf("步骤 %s 缺少 commandId", s.ID)
			}
			if !cmdSet[s.CommandID] {
				return fmt.Errorf("编排节点引用了不存在的启动指令：%s", s.CommandID)
			}
			if cmdSteps[s.CommandID] {
				return fmt.Errorf("启动指令在管道中重复：%s", s.CommandID)
			}
			cmdSteps[s.CommandID] = true
			cmdCount++
		case "probe":
			if s.Probe == nil {
				return fmt.Errorf("检测步骤 %s 缺少 Probe 配置", s.ID)
			}
			if err := validateProbe(s.Probe); err != nil {
				return fmt.Errorf("检测步骤 %s: %w", s.ID, err)
			}
		default:
			return fmt.Errorf("未知步骤类型：%s", s.Kind)
		}
		if s.WhenStepID != "" && s.WhenStepID == s.ID {
			return fmt.Errorf("检测步骤 %s 的 whenStepId 不能指向自身", s.ID)
		}
	}
	if cmdCount == 0 {
		return fmt.Errorf("编排至少需要一个启动指令步骤")
	}
	if len(o.StopOrder) > 0 {
		seen := map[string]bool{}
		for _, cid := range o.StopOrder {
			if seen[cid] {
				return fmt.Errorf("停止顺序重复：%s", cid)
			}
			seen[cid] = true
			if !cmdSteps[cid] {
				return fmt.Errorf("停止顺序引用了不在管道中的启动指令：%s", cid)
			}
		}
		if len(seen) != cmdCount {
			return fmt.Errorf("停止顺序必须覆盖全部启动指令步骤")
		}
	}
	return nil
}

func validateProbe(p *Probe) error {
	if p.Type == "" {
		return fmt.Errorf("Probe 类型不能为空")
	}
	switch p.Type {
	case "nats":
		if p.NATS == nil {
			return fmt.Errorf("缺少 nats 检测配置")
		}
		if strings.TrimSpace(p.NATS.URL) == "" {
			return fmt.Errorf("NATS URL 不能为空")
		}
		if strings.TrimSpace(p.NATS.Subject) == "" {
			return fmt.Errorf("NATS subject 不能为空")
		}
		if p.NATS.Match != nil {
			switch strings.ToLower(strings.TrimSpace(p.NATS.Match.Mode)) {
			case "", "any", "contains", "jsonequals", "regex":
			default:
				return fmt.Errorf("不支持的报文匹配模式：%s", p.NATS.Match.Mode)
			}
		}
	case "http":
		if p.HTTP == nil || strings.TrimSpace(p.HTTP.URL) == "" {
			return fmt.Errorf("HTTP URL 不能为空")
		}
	case "tcp":
		if p.TCP == nil || strings.TrimSpace(p.TCP.Address) == "" {
			return fmt.Errorf("TCP Address 不能为空")
		}
	default:
		return fmt.Errorf("不支持的检测类型：%s", p.Type)
	}
	return nil
}

func effectiveOrchestration(ws *Workspace) *Orchestration {
	if ws.Orchestration != nil && (len(ws.Orchestration.Steps) > 0 || len(ws.Orchestration.Nodes) > 0) {
		return normalizeOrchestration(ws.Orchestration)
	}
	steps := make([]OrchestrationStep, 0, len(ws.Commands))
	for _, c := range ws.Commands {
		steps = append(steps, OrchestrationStep{ID: "cmd:" + c.ID, Kind: "command", CommandID: c.ID})
	}
	return &Orchestration{Steps: steps}
}

func buildOrchestrationPlan(ws *Workspace) (*OrchestrationPlan, error) {
	o := effectiveOrchestration(ws)
	if err := ValidateOrchestration(ws, o); err != nil {
		return nil, err
	}
	commandIDs := make([]string, 0)
	for _, s := range o.Steps {
		if s.Kind == "command" {
			commandIDs = append(commandIDs, s.CommandID)
		}
	}
	stop := append([]string(nil), o.StopOrder...)
	if len(stop) == 0 {
		stop = make([]string, 0, len(commandIDs))
		for i := len(commandIDs) - 1; i >= 0; i-- {
			stop = append(stop, commandIDs[i])
		}
	}
	return &OrchestrationPlan{Steps: o.Steps, StopOrder: stop}, nil
}

func commandName(ws *Workspace, commandID string) string {
	for _, c := range ws.Commands {
		if c.ID == commandID {
			return c.Name
		}
	}
	return commandID
}

func probeDisplayName(s OrchestrationStep) string {
	if s.Probe == nil {
		return s.ID
	}
	if strings.TrimSpace(s.Probe.Name) != "" {
		return s.Probe.Name
	}
	switch s.Probe.Type {
	case "nats":
		if s.Probe.NATS != nil {
			return "检测 nats " + s.Probe.NATS.Subject
		}
	case "http":
		if s.Probe.HTTP != nil {
			return "检测 http " + s.Probe.HTTP.URL
		}
	case "tcp":
		if s.Probe.TCP != nil {
			return "检测 tcp " + s.Probe.TCP.Address
		}
	}
	return "检测 " + s.Probe.Type
}

func removeOrchestrationCommand(ws *Workspace, commandID string) {
	if ws == nil || ws.Orchestration == nil {
		return
	}
	if len(ws.Orchestration.Nodes) > 0 && len(ws.Orchestration.Steps) == 0 {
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
		return
	}
	o := normalizeOrchestration(ws.Orchestration)
	out := make([]OrchestrationStep, 0, len(o.Steps))
	for _, s := range o.Steps {
		if s.Kind == "command" && s.CommandID == commandID {
			continue
		}
		out = append(out, s)
	}
	o.Steps = out
	filteredStop := make([]string, 0, len(o.StopOrder))
	for _, cid := range o.StopOrder {
		if cid != commandID {
			filteredStop = append(filteredStop, cid)
		}
	}
	o.StopOrder = filteredStop
	if len(o.Steps) == 0 {
		ws.Orchestration = nil
		return
	}
	ws.Orchestration = o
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

func makeSteps(ws *Workspace, steps []OrchestrationStep) []OrchestrationStepResult {
	out := make([]OrchestrationStepResult, len(steps))
	for i, s := range steps {
		r := OrchestrationStepResult{StepID: s.ID, Kind: s.Kind, Status: "pending"}
		switch s.Kind {
		case "command":
			r.CommandID = s.CommandID
			r.Name = commandName(ws, s.CommandID)
		case "probe":
			r.Name = probeDisplayName(s)
		}
		out[i] = r
	}
	return out
}

func stepExists(steps []OrchestrationStep, id string) bool {
	for _, s := range steps {
		if s.ID == id {
			return true
		}
	}
	return false
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func (a *App) startAllOrchestrated(ctx context.Context, ws *Workspace) (map[string]string, error) {
	plan, err := buildOrchestrationPlan(ws)
	if err != nil {
		return nil, err
	}
	steps := makeSteps(ws, plan.Steps)
	result := map[string]string{}
	runStart := time.Now()
	rt := newProbeRuntime(ctx, ws, plan.Steps)
	rt.Prepare()
	defer rt.Close()

	failures := make([]string, 0)
	a.emitOrchestration(OrchestrationEvent{WorkspaceID: ws.ID, Action: "start", Phase: "running", Steps: steps})

	aborted := false
	for i, st := range plan.Steps {
		stepRes := &steps[i]
		if aborted {
			stepRes.Status = "skipped"
			stepRes.Message = "前置步骤失败，未执行"
			if st.Kind == "command" {
				result[st.CommandID] = "skipped"
			}
			continue
		}
		if ctx.Err() != nil {
			stepRes.Status = "skipped"
			stepRes.Message = "已取消"
			if st.Kind == "command" {
				result[st.CommandID] = "skipped"
			}
			aborted = true
			continue
		}
		if st.Kind == "probe" && st.WhenStepID != "" && !stepExists(plan.Steps, st.WhenStepID) {
			stepRes.Status = "skipped"
			stepRes.Message = "绑定步骤不在管道中"
			continue
		}
		switch st.Kind {
		case "command":
			if a.runner.IsRunning(st.CommandID) {
				stepRes.Status = "skipped"
				stepRes.Message = "已在运行"
				stepRes.PID = a.runner.ManagedPID(st.CommandID)
				result[st.CommandID] = "skipped"
				a.emitOrchestration(OrchestrationEvent{WorkspaceID: ws.ID, Action: "start", Phase: "running", Current: st.CommandID, Steps: steps})
				continue
			}
			stepRes.Status = "starting"
			stepRes.Message = ""
			a.emitOrchestration(OrchestrationEvent{WorkspaceID: ws.ID, Action: "start", Phase: "running", Current: st.CommandID, Steps: steps})
			if err := a.start(st.CommandID, "run"); err != nil {
				stepRes.Status = "failed"
				stepRes.Message = err.Error()
				result[st.CommandID] = err.Error()
				failures = append(failures, fmt.Sprintf("%s: %v", stepRes.Name, err))
				a.emitOrchestration(OrchestrationEvent{WorkspaceID: ws.ID, Action: "start", Phase: "running", Current: st.CommandID, Steps: steps})
				if !st.ContinueOnError {
					aborted = true
				}
				continue
			}
			stepRes.PID = a.runner.ManagedPID(st.CommandID)
			if st.StartWaitMs > 0 {
				stepRes.Status = "waiting"
				stepRes.Message = fmt.Sprintf("等待 %dms", st.StartWaitMs)
				a.emitOrchestration(OrchestrationEvent{WorkspaceID: ws.ID, Action: "start", Phase: "running", Current: st.CommandID, Steps: steps})
				if err := sleepCtx(ctx, time.Duration(st.StartWaitMs)*time.Millisecond); err != nil {
					stepRes.Status = "skipped"
					stepRes.Message = "已取消"
					result[st.CommandID] = "started"
					aborted = true
					continue
				}
				if !a.runner.IsRunning(st.CommandID) {
					msg := "启动后进程已退出"
					stepRes.Status = "failed"
					stepRes.Message = msg
					stepRes.PID = 0
					result[st.CommandID] = msg
					failures = append(failures, fmt.Sprintf("%s: %s", stepRes.Name, msg))
					a.emitOrchestration(OrchestrationEvent{WorkspaceID: ws.ID, Action: "start", Phase: "running", Current: st.CommandID, Steps: steps})
					if !st.ContinueOnError {
						aborted = true
					}
					continue
				}
			}
			stepRes.Status = "running"
			stepRes.Message = ""
			result[st.CommandID] = "started"
			a.emitOrchestration(OrchestrationEvent{WorkspaceID: ws.ID, Action: "start", Phase: "running", Current: st.CommandID, Steps: steps})
		case "probe":
			stepRes.Status = "waiting"
			stepRes.Message = "等待检测通过"
			a.emitOrchestration(OrchestrationEvent{WorkspaceID: ws.ID, Action: "start", Phase: "running", Current: st.ID, Steps: steps})
			err := rt.Wait(st, runStart)
			if err != nil {
				if ctx.Err() != nil {
					stepRes.Status = "skipped"
					stepRes.Message = "已取消"
					aborted = true
					continue
				}
				stepRes.Status = "failed"
				stepRes.Message = err.Error()
				result["step:"+st.ID] = err.Error()
				failures = append(failures, fmt.Sprintf("%s: %v", stepRes.Name, err))
				a.emitOrchestration(OrchestrationEvent{WorkspaceID: ws.ID, Action: "start", Phase: "running", Current: st.ID, Steps: steps})
				if !st.ContinueOnError {
					aborted = true
				}
				continue
			}
			stepRes.Status = "passed"
			stepRes.Message = ""
			a.emitOrchestration(OrchestrationEvent{WorkspaceID: ws.ID, Action: "start", Phase: "running", Current: st.ID, Steps: steps})
		}
	}
	errMsg := strings.Join(failures, "；")
	a.emitOrchestration(OrchestrationEvent{WorkspaceID: ws.ID, Action: "start", Phase: "done", Error: errMsg, Steps: steps})
	return result, nil
}

func (a *App) stopAllOrchestrated(ws *Workspace) error {
	plan, err := buildOrchestrationPlan(ws)
	if err != nil {
		return err
	}
	steps := make([]OrchestrationStepResult, len(plan.StopOrder))
	for i, cid := range plan.StopOrder {
		steps[i] = OrchestrationStepResult{StepID: "cmd:" + cid, Kind: "command", CommandID: cid, Name: commandName(ws, cid), Status: "pending"}
	}
	a.emitOrchestration(OrchestrationEvent{WorkspaceID: ws.ID, Action: "stop", Phase: "running", Steps: steps})
	nodeMap := map[string]OrchestrationStep{}
	for _, s := range plan.Steps {
		if s.Kind == "command" {
			nodeMap[s.CommandID] = s
		}
	}
	var failures []string
	aborted := false
	for i, cid := range plan.StopOrder {
		node := nodeMap[cid]
		if aborted {
			steps[i].Status = "skipped"
			steps[i].Message = "前置步骤失败，未执行"
			continue
		}
		if !a.runner.IsRunning(cid) {
			steps[i].Status = "skipped"
			steps[i].Message = "未在运行"
			a.emitOrchestration(OrchestrationEvent{WorkspaceID: ws.ID, Action: "stop", Phase: "running", Current: cid, Steps: steps})
			continue
		}
		steps[i].Status = "stopping"
		steps[i].PID = a.runner.ManagedPID(cid)
		a.emitOrchestration(OrchestrationEvent{WorkspaceID: ws.ID, Action: "stop", Phase: "running", Current: cid, Steps: steps})
		timeout := time.Duration(node.StopTimeoutMs) * time.Millisecond
		err := a.runner.StopWithTimeout(cid, timeout, false)
		if err == nil && a.runner.IsRunning(cid) {
			err = fmt.Errorf("停止后进程仍存活")
		}
		if err != nil {
			steps[i].Status = "failed"
			steps[i].Message = err.Error()
			failures = append(failures, fmt.Sprintf("%s: %v", steps[i].Name, err))
			a.emitOrchestration(OrchestrationEvent{WorkspaceID: ws.ID, Action: "stop", Phase: "running", Current: cid, Steps: steps})
			if !node.ContinueOnError {
				aborted = true
			}
			continue
		}
		steps[i].Status = "stopped"
		steps[i].Message = ""
		steps[i].PID = 0
		a.emitOrchestration(OrchestrationEvent{WorkspaceID: ws.ID, Action: "stop", Phase: "running", Current: cid, Steps: steps})
	}
	errMsg := strings.Join(failures, "；")
	a.emitOrchestration(OrchestrationEvent{WorkspaceID: ws.ID, Action: "stop", Phase: "done", Error: errMsg, Steps: steps})
	if errMsg != "" {
		return fmt.Errorf("部分应用停止失败：%s", errMsg)
	}
	return nil
}

// ---------- 旧版 DAG 顺序计算（仅用于 legacy 迁移） ----------

func buildLegacyStartOrder(nodes []OrchestrationNode) ([]string, error) {
	ids := make([]string, 0, len(nodes))
	edges := map[string][]string{}
	for _, n := range nodes {
		ids = append(ids, n.CommandID)
	}
	for _, n := range nodes {
		for _, dep := range n.DependsOn {
			edges[dep] = append(edges[dep], n.CommandID)
		}
	}
	return topoSort(ids, edges, "启动")
}

func buildLegacyStopOrder(nodes []OrchestrationNode) ([]string, error) {
	ids := make([]string, 0, len(nodes))
	for _, n := range nodes {
		ids = append(ids, n.CommandID)
	}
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
			if hasPath(explicit, dep, n.CommandID) {
				continue
			}
			candidate := copyEdges(edges)
			candidate[n.CommandID] = append(candidate[n.CommandID], dep)
			if _, err := topoSort(ids, copyEdges(candidate), "停止"); err != nil {
				continue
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
