package main

// EnvMap 环境变量键值对（会话注入用）
type EnvMap map[string]string

// Workspace 一个工作区：根路径 + 工作区级环境变量 + main 入口池 + 启动指令
type Workspace struct {
	ID              string           `json:"id"`
	Name            string           `json:"name"`
	RootPath        string           `json:"rootPath"`
	EnvVars         EnvMap           `json:"envVars"`
	LogLevelPattern string           `json:"logLevelPattern,omitempty"` // 工作区级日志级别识别正则（指令未设置时生效）
	CreatedAt       int64            `json:"createdAt"`
	MainEntries     []*MainEntry     `json:"mainEntries"`             // 扫描入库的 main 入口池
	Commands        []*LaunchCommand `json:"commands"`                // 用户手动添加的启动指令
	Orchestration   *Orchestration   `json:"orchestration,omitempty"` // 启动/停止编排配置；空 = 按指令列表顺序

	ShellHistory   []string `json:"shellHistory,omitempty"`   // 终端历史指令（时间序，最近执行的在末尾，按工作区共享）
	ShellFavorites []string `json:"shellFavorites,omitempty"` // 终端收藏指令（按工作区共享）

	// 旧版状态迁移用（加载后转成 MainEntries + Commands，保存时不写出）
	LegacyApps []*legacyApp `json:"apps,omitempty"`
}

// MainEntry 扫描识别到的 main 入口（尚未成为启动指令，仅入库存留）
type MainEntry struct {
	ID          string `json:"id"`
	WorkspaceID string `json:"workspaceId"`
	Name        string `json:"name"` // 默认模块名
	ModuleDir   string `json:"moduleDir"`
	ModulePath  string `json:"modulePath"`
	MainDir     string `json:"mainDir"`
	MainFile    string `json:"mainFile"`
}

// LaunchCommand 一条启动指令：绑定一个 main 入口，可独立配置环境变量/参数/外显名
type LaunchCommand struct {
	ID              string   `json:"id"`
	WorkspaceID     string   `json:"workspaceId"`
	MainEntryID     string   `json:"mainEntryId"` // 关联的 main 入口
	Name            string   `json:"name"`        // 外显名（默认模块名，可改）
	ModuleDir       string   `json:"moduleDir"`   // 入口路径快照（自包含，入口被移除后仍可运行）
	ModulePath      string   `json:"modulePath"`
	MainDir         string   `json:"mainDir"`
	MainFile        string   `json:"mainFile"`
	WorkDir         string   `json:"workDir,omitempty"` // 运行工作目录；空 = MainDir，相对路径按 MainDir 解析
	EnvVars         EnvMap   `json:"envVars"`
	RunArgs         []string `json:"runArgs"`
	LogLevelPattern string   `json:"logLevelPattern,omitempty"` // 自定义日志级别识别正则（捕获组1/命名组level 为级别词；空=内置识别）
	LastPID         int      `json:"lastPid"`                   // 历史最后 PID（仅兼容旧数据兜底；清理进程以系统进程扫描为准）

	// —— 运行时状态（不持久化，由 Runner 覆盖）——
	Status   string `json:"status"`
	PID      int    `json:"pid"`
	Mode     string `json:"mode"`
	ExitCode int    `json:"exitCode"`
}

// Orchestration 工作区级启动/停止编排（线性管道）。
// Steps 按数组顺序执行；检测步骤内联 Probe 配置，通用且不绑定具体项目。
type Orchestration struct {
	Steps     []OrchestrationStep `json:"steps,omitempty"`
	StopOrder []string            `json:"stopOrder,omitempty"` // 可选：显式停止顺序（commandID）；空 = command 步骤倒序
	// 旧版字段：仅用于读取旧 state.json 并迁移到 Steps，保存时清空。
	Nodes []OrchestrationNode `json:"nodes,omitempty"`
}

// OrchestrationStep 管道中的一个步骤：启动命令或执行检测。
type OrchestrationStep struct {
	ID              string `json:"id"`
	Kind            string `json:"kind"` // command | probe
	CommandID       string `json:"commandId,omitempty"`
	Probe           *Probe `json:"probe,omitempty"`
	WhenStepID      string `json:"whenStepId,omitempty"` // 可选：目标步骤不在本次管道时跳过
	StartWaitMs     int    `json:"startWaitMs,omitempty"`
	StopTimeoutMs   int    `json:"stopTimeoutMs,omitempty"`
	ContinueOnError bool   `json:"continueOnError,omitempty"`
}

// Probe 通用检测配置。
type Probe struct {
	Name       string     `json:"name,omitempty"`
	Type       string     `json:"type"` // nats | http | tcp
	TimeoutMs  int        `json:"timeoutMs,omitempty"`
	IntervalMs int        `json:"intervalMs,omitempty"`
	NATS       *NATSProbe `json:"nats,omitempty"`
	HTTP       *HTTPProbe `json:"http,omitempty"`
	TCP        *TCPProbe  `json:"tcp,omitempty"`
}

type NATSProbe struct {
	URL         string        `json:"url"`
	Auth        *NATSAuth     `json:"auth,omitempty"`
	Subject     string        `json:"subject"`
	Match       *PayloadMatch `json:"match,omitempty"`
	FreshnessMs int           `json:"freshnessMs,omitempty"`
}

type NATSAuth struct {
	User     string `json:"user,omitempty"`
	Password string `json:"password,omitempty"`
	Token    string `json:"token,omitempty"`
}

type PayloadMatch struct {
	Mode  string `json:"mode"` // any | contains | jsonEquals | regex
	Path  string `json:"path,omitempty"`
	Value string `json:"value,omitempty"`
}

type HTTPProbe struct {
	URL            string            `json:"url"`
	Method         string            `json:"method,omitempty"`
	Headers        map[string]string `json:"headers,omitempty"`
	ExpectedStatus []int             `json:"expectedStatus,omitempty"`
}

type TCPProbe struct {
	Address string `json:"address"`
}

// OrchestrationNode 旧版 DAG 节点，仅用于旧 state.json 反序列化与迁移。
type OrchestrationNode struct {
	CommandID       string   `json:"commandId"`
	DependsOn       []string `json:"dependsOn,omitempty"`
	StopBefore      []string `json:"stopBefore,omitempty"`
	StartWaitMs     int      `json:"startWaitMs,omitempty"`
	StopTimeoutMs   int      `json:"stopTimeoutMs,omitempty"`
	ContinueOnError bool     `json:"continueOnError,omitempty"`
}

// OrchestrationStepResult 编排单步执行状态（command 或 probe）。
type OrchestrationStepResult struct {
	StepID    string `json:"stepId"`
	Kind      string `json:"kind"`
	CommandID string `json:"commandId,omitempty"`
	ProbeID   string `json:"probeId,omitempty"`
	Name      string `json:"name"`
	Status    string `json:"status"`
	Message   string `json:"message,omitempty"`
	PID       int    `json:"pid,omitempty"`
}

// OrchestrationEvent 编排执行进度事件。
type OrchestrationEvent struct {
	WorkspaceID string                    `json:"workspaceId"`
	Action      string                    `json:"action"` // start | stop
	Phase       string                    `json:"phase"`  // running | done
	Current     string                    `json:"current,omitempty"`
	Error       string                    `json:"error,omitempty"`
	Steps       []OrchestrationStepResult `json:"steps"`
}

// legacyApp 旧版 GoApp 结构，仅用于 state.json 迁移
type legacyApp struct {
	ID          string   `json:"id"`
	WorkspaceID string   `json:"workspaceId"`
	Name        string   `json:"name"`
	ModuleDir   string   `json:"moduleDir"`
	ModulePath  string   `json:"modulePath"`
	MainDir     string   `json:"mainDir"`
	MainFile    string   `json:"mainFile"`
	EnvVars     EnvMap   `json:"envVars"`
	RunArgs     []string `json:"runArgs"`
	Status      string   `json:"status"`
	PID         int      `json:"pid"`
	Mode        string   `json:"mode"`
	ExitCode    int      `json:"exitCode"`
}

func cloneEnv(m EnvMap) EnvMap {
	if m == nil {
		return EnvMap{}
	}
	c := make(EnvMap, len(m))
	for k, v := range m {
		c[k] = v
	}
	return c
}

func cloneArgs(a []string) []string {
	if a == nil {
		return []string{}
	}
	c := make([]string, len(a))
	copy(c, a)
	return c
}

func cloneStrings(a []string) []string {
	if a == nil {
		return nil
	}
	c := make([]string, len(a))
	copy(c, a)
	return c
}

// Clone 深拷贝工作区
func (w *Workspace) Clone() *Workspace {
	c := &Workspace{
		ID:              w.ID,
		Name:            w.Name,
		RootPath:        w.RootPath,
		EnvVars:         cloneEnv(w.EnvVars),
		LogLevelPattern: w.LogLevelPattern,
		CreatedAt:       w.CreatedAt,
	}
	if w.ShellHistory != nil {
		c.ShellHistory = append([]string{}, w.ShellHistory...)
	}
	if w.ShellFavorites != nil {
		c.ShellFavorites = append([]string{}, w.ShellFavorites...)
	}
	if w.MainEntries != nil {
		c.MainEntries = make([]*MainEntry, 0, len(w.MainEntries))
		for _, e := range w.MainEntries {
			c.MainEntries = append(c.MainEntries, e.Clone())
		}
	}
	if w.Commands != nil {
		c.Commands = make([]*LaunchCommand, 0, len(w.Commands))
		for _, cmd := range w.Commands {
			c.Commands = append(c.Commands, cmd.Clone())
		}
	}
	if w.Orchestration != nil {
		c.Orchestration = w.Orchestration.Clone()
	}
	return c
}

func cloneProbe(p *Probe) *Probe {
	if p == nil {
		return nil
	}
	c := *p
	if p.NATS != nil {
		n := *p.NATS
		if p.NATS.Auth != nil {
			a := *p.NATS.Auth
			n.Auth = &a
		}
		if p.NATS.Match != nil {
			m := *p.NATS.Match
			n.Match = &m
		}
		c.NATS = &n
	}
	if p.HTTP != nil {
		h := *p.HTTP
		if p.HTTP.Headers != nil {
			h.Headers = make(map[string]string, len(p.HTTP.Headers))
			for k, v := range p.HTTP.Headers {
				h.Headers[k] = v
			}
		}
		if p.HTTP.ExpectedStatus != nil {
			h.ExpectedStatus = append([]int(nil), p.HTTP.ExpectedStatus...)
		}
		c.HTTP = &h
	}
	if p.TCP != nil {
		t := *p.TCP
		c.TCP = &t
	}
	return &c
}

func cloneStep(s OrchestrationStep) OrchestrationStep {
	c := s
	c.Probe = cloneProbe(s.Probe)
	return c
}

// Clone 深拷贝编排配置
func (o *Orchestration) Clone() *Orchestration {
	if o == nil {
		return nil
	}
	c := &Orchestration{
		Steps:     make([]OrchestrationStep, 0, len(o.Steps)),
		StopOrder: cloneStrings(o.StopOrder),
		Nodes:     make([]OrchestrationNode, 0, len(o.Nodes)),
	}
	for _, s := range o.Steps {
		c.Steps = append(c.Steps, cloneStep(s))
	}
	for _, n := range o.Nodes {
		c.Nodes = append(c.Nodes, OrchestrationNode{
			CommandID:       n.CommandID,
			DependsOn:       cloneStrings(n.DependsOn),
			StopBefore:      cloneStrings(n.StopBefore),
			StartWaitMs:     n.StartWaitMs,
			StopTimeoutMs:   n.StopTimeoutMs,
			ContinueOnError: n.ContinueOnError,
		})
	}
	return c
}

// Clone 深拷贝入口
func (m *MainEntry) Clone() *MainEntry {
	return &MainEntry{
		ID:          m.ID,
		WorkspaceID: m.WorkspaceID,
		Name:        m.Name,
		ModuleDir:   m.ModuleDir,
		ModulePath:  m.ModulePath,
		MainDir:     m.MainDir,
		MainFile:    m.MainFile,
	}
}

// Clone 深拷贝启动指令
func (c *LaunchCommand) Clone() *LaunchCommand {
	return &LaunchCommand{
		ID:              c.ID,
		WorkspaceID:     c.WorkspaceID,
		MainEntryID:     c.MainEntryID,
		Name:            c.Name,
		ModuleDir:       c.ModuleDir,
		ModulePath:      c.ModulePath,
		MainDir:         c.MainDir,
		MainFile:        c.MainFile,
		WorkDir:         c.WorkDir,
		EnvVars:         cloneEnv(c.EnvVars),
		RunArgs:         cloneArgs(c.RunArgs),
		LogLevelPattern: c.LogLevelPattern,
		LastPID:         c.LastPID,
		Status:          c.Status,
		PID:             c.PID,
		Mode:            c.Mode,
		ExitCode:        c.ExitCode,
	}
}
