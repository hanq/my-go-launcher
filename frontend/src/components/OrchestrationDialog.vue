<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import Icon from './Icon.vue'
import OrchestrationPipeline from './orchestration_pipeline.vue'
import { saveOrchestration, store } from '../store'
import type {
  HTTPProbe,
  LaunchCommand,
  NATSProbe,
  Orchestration,
  OrchestrationStep,
  PayloadMatch,
  Probe,
  TCPProbe,
} from '../types'

const props = defineProps<{ workspaceId: string }>()
const emit = defineEmits<{ (e: 'close'): void }>()

const ws = computed(() => store.workspaces.find((w) => w.id === props.workspaceId))
const steps = ref<OrchestrationStep[]>([])
const selectedId = ref('')
const busy = ref(false)
const initialStopOrder = ref<string[] | undefined>(undefined)

const commandMap = computed<Record<string, LaunchCommand>>(() => {
  const m: Record<string, LaunchCommand> = {}
  for (const c of ws.value?.commands || []) m[c.id] = c
  return m
})

function cloneStep<T>(s: T): T {
  return JSON.parse(JSON.stringify(s)) as T
}

function newStepId(prefix: string): string {
  const c = globalThis.crypto as Crypto | undefined
  if (c && typeof c.randomUUID === 'function') return `${prefix}-${c.randomUUID()}`
  return `${prefix}-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 8)}`
}

function freshCommandStep(commandId: string): OrchestrationStep {
  return {
    id: `cmd:${commandId}`,
    kind: 'command',
    commandId,
    startWaitMs: 0,
    stopTimeoutMs: 0,
    continueOnError: false,
  }
}

function defaultNatsProbe(): NATSProbe {
  return {
    url: '${NATS_URL}',
    subject: '',
    auth: { user: '', password: '', token: '' },
    match: { mode: 'any', path: '', value: '' },
  }
}

function defaultProbe(type: string): Probe {
  if (type === 'nats') {
    return { type: 'nats', timeoutMs: 30000, intervalMs: 200, nats: defaultNatsProbe() }
  }
  if (type === 'tcp') {
    return { type: 'tcp', timeoutMs: 30000, intervalMs: 200, tcp: { address: '' } }
  }
  return { type: 'http', timeoutMs: 30000, intervalMs: 200, http: { url: '', method: 'GET' } }
}

function freshProbeStep(type = 'http'): OrchestrationStep {
  return {
    id: newStepId('probe'),
    kind: 'probe',
    probe: defaultProbe(type),
    continueOnError: false,
  }
}

function normalizeLoadedStep(raw: OrchestrationStep): OrchestrationStep {
  const s = cloneStep(raw)
  if (!s.id) s.id = s.kind === 'command' ? `cmd:${s.commandId || ''}` : newStepId('probe')
  if (s.kind === 'probe' && s.probe) {
    if (s.probe.type === 'nats') {
      if (!s.probe.nats) s.probe.nats = defaultNatsProbe()
      if (!s.probe.nats.auth) s.probe.nats.auth = { user: '', password: '', token: '' }
      if (!s.probe.nats.match) s.probe.nats.match = { mode: 'any', path: '', value: '' }
    }
  }
  return s
}

function initFromWorkspace(): void {
  const w = ws.value
  store.error = ''
  if (!w) {
    steps.value = []
    selectedId.value = ''
    return
  }
  const saved = w.orchestration?.steps
  if (saved && saved.length > 0) {
    steps.value = saved.map((s) => normalizeLoadedStep(s))
    initialStopOrder.value = w.orchestration?.stopOrder ? [...w.orchestration.stopOrder] : undefined
  } else {
    steps.value = w.commands.map((c) => freshCommandStep(c.id))
    initialStopOrder.value = undefined
  }
  selectedId.value = steps.value[0]?.id || ''
}

initFromWorkspace()
watch(() => props.workspaceId, initFromWorkspace)

const includedCommandIds = computed(
  () => new Set(steps.value.filter((s) => s.kind === 'command').map((s) => s.commandId || '')),
)
const selectedStep = computed<OrchestrationStep | null>(
  () => steps.value.find((s) => s.id === selectedId.value) || null,
)
const selectedCommand = computed<LaunchCommand | undefined>(() =>
  selectedStep.value?.kind === 'command' ? commandMap.value[selectedStep.value.commandId || ''] : undefined,
)
const selectedProbe = computed<Probe | null>(() => selectedStep.value?.probe || null)
const selectedNATS = computed<NATSProbe | null>(() =>
  selectedProbe.value?.type === 'nats' ? selectedProbe.value.nats || null : null,
)
const selectedHTTP = computed<HTTPProbe | null>(() =>
  selectedProbe.value?.type === 'http' ? selectedProbe.value.http || null : null,
)
const selectedTCP = computed<TCPProbe | null>(() =>
  selectedProbe.value?.type === 'tcp' ? selectedProbe.value.tcp || null : null,
)
const selectedNATSAuth = computed(() => selectedNATS.value?.auth || null)
const selectedNATSMatch = computed<PayloadMatch | null>(() => selectedNATS.value?.match || null)
const otherSteps = computed(() => steps.value.filter((s) => s.id !== selectedId.value))

function nameOfStep(s: OrchestrationStep): string {
  if (s.kind === 'command') return commandMap.value[s.commandId || '']?.name || s.commandId || '未知指令'
  const p = s.probe
  if (!p) return '检测'
  if (p.name?.trim()) return p.name.trim()
  if (p.type === 'nats') return `NATS 检测 · ${p.nats?.subject || ''}`
  if (p.type === 'http') return `HTTP 检测 · ${p.http?.url || ''}`
  if (p.type === 'tcp') return `TCP 检测 · ${p.tcp?.address || ''}`
  return '检测'
}

function addCommand(cmd: LaunchCommand, index?: number): void {
  if (includedCommandIds.value.has(cmd.id)) return
  store.error = ''
  const step = freshCommandStep(cmd.id)
  const at = index === undefined ? steps.value.length : Math.max(0, Math.min(steps.value.length, index))
  steps.value.splice(at, 0, step)
  selectedId.value = step.id
}

function addProbe(type: string, index?: number): void {
  store.error = ''
  const step = freshProbeStep(type)
  const at = index === undefined ? steps.value.length : Math.max(0, Math.min(steps.value.length, index))
  steps.value.splice(at, 0, step)
  selectedId.value = step.id
}

function removeStep(id: string): void {
  store.error = ''
  steps.value = steps.value.filter((s) => s.id !== id)
  if (selectedId.value === id) selectedId.value = steps.value[0]?.id || ''
}

function onReorder(from: number, to: number): void {
  if (from < 0 || from >= steps.value.length) return
  const [moved] = steps.value.splice(from, 1)
  let idx = to
  if (from < to) idx = to - 1
  idx = Math.max(0, Math.min(steps.value.length, idx))
  steps.value.splice(idx, 0, moved)
  selectedId.value = moved.id
}

function onDropPalette(payload: string, index: number): void {
  if (payload.startsWith('cmd:')) {
    const cmd = commandMap.value[payload.slice(4)]
    if (cmd) addCommand(cmd, index)
  } else if (payload.startsWith('probe:')) {
    addProbe(payload.slice(6), index)
  }
}

function onPaletteCommandDragStart(e: DragEvent, cmd: LaunchCommand): void {
  if (includedCommandIds.value.has(cmd.id)) return
  if (e.dataTransfer) {
    e.dataTransfer.effectAllowed = 'copy'
    e.dataTransfer.setData('text/plain', `cmd:${cmd.id}`)
  }
}

function onPaletteProbeDragStart(e: DragEvent, type: string): void {
  if (e.dataTransfer) {
    e.dataTransfer.effectAllowed = 'copy'
    e.dataTransfer.setData('text/plain', `probe:${type}`)
  }
}

function onProbeTypeChange(e: Event): void {
  const p = selectedProbe.value
  if (!p) return
  const type = (e.target as HTMLSelectElement).value
  if (type === p.type) return
  const next = defaultProbe(type)
  next.name = p.name
  next.timeoutMs = p.timeoutMs
  next.intervalMs = p.intervalMs
  if (selectedStep.value) selectedStep.value.probe = next
}

const httpStatusText = computed({
  get: () => (selectedHTTP.value?.expectedStatus || []).join(','),
  set: (v: string) => {
    const h = selectedHTTP.value
    if (!h) return
    h.expectedStatus = v
      .split(',')
      .map((x) => parseInt(x.trim(), 10))
      .filter((n) => Number.isFinite(n) && n > 0)
  },
})

const validationError = computed(() => {
  if (steps.value.length === 0) return '编排至少需要一个启动指令步骤'
  const ids = new Set<string>()
  const cmdIds = new Set<string>()
  let cmdCount = 0
  for (const s of steps.value) {
    if (!s.id) return '存在缺少 ID 的步骤'
    if (ids.has(s.id)) return `步骤 ID 重复：${s.id}`
    ids.add(s.id)
    if (s.kind === 'command') {
      const cid = s.commandId || ''
      if (!commandMap.value[cid]) return `启动指令不存在：${cid}`
      if (cmdIds.has(cid)) return `启动指令在管道中重复：${commandMap.value[cid]?.name || cid}`
      cmdIds.add(cid)
      cmdCount++
    } else if (s.kind === 'probe') {
      const p = s.probe
      if (!p) return '检测步骤缺少配置'
      if (p.type === 'nats') {
        if (!p.nats?.url?.trim()) return 'NATS 检测缺少 URL'
        if (!p.nats?.subject?.trim()) return 'NATS 检测缺少监听主题'
      } else if (p.type === 'http') {
        if (!p.http?.url?.trim()) return 'HTTP 检测缺少 URL'
      } else if (p.type === 'tcp') {
        if (!p.tcp?.address?.trim()) return 'TCP 检测缺少 Address'
      } else {
        return '不支持的检测类型'
      }
      if (s.whenStepId === s.id) return '检测步骤不能绑定自身作为执行条件'
    } else {
      return '未知步骤类型'
    }
  }
  if (cmdCount === 0) return '编排至少需要一个启动指令步骤'
  return ''
})

const errorText = computed(() => validationError.value || store.error)

function resolvedStopOrder(): string[] | undefined {
  const currentCmdIds = steps.value.filter((s) => s.kind === 'command').map((s) => s.commandId || '')
  const saved = initialStopOrder.value
  if (!saved || saved.length !== currentCmdIds.length) return undefined
  const set = new Set(currentCmdIds)
  for (const id of saved) {
    if (!set.has(id)) return undefined
  }
  return [...saved]
}

const stopPreviewNames = computed(() => {
  const order = resolvedStopOrder()
  if (order) return order.map((cid) => commandMap.value[cid]?.name || cid)
  return steps.value
    .filter((s) => s.kind === 'command')
    .map((s) => commandMap.value[s.commandId || '']?.name || s.commandId || '')
    .reverse()
})

const startPreviewNames = computed(() => steps.value.map(nameOfStep))

function resetDefault(): void {
  const w = ws.value
  if (!w) return
  store.error = ''
  steps.value = w.commands.map((c) => freshCommandStep(c.id))
  initialStopOrder.value = undefined
  selectedId.value = steps.value[0]?.id || ''
}

async function save(): Promise<void> {
  if (busy.value || validationError.value) return
  busy.value = true
  const payload: Orchestration = {
    steps: steps.value.map((s) => cloneStep(s)),
  }
  const stopOrder = resolvedStopOrder()
  if (stopOrder) payload.stopOrder = stopOrder
  const ok = await saveOrchestration(props.workspaceId, payload)
  busy.value = false
  if (ok) emit('close')
}
</script>

<template>
  <div class="overlay" @click.self="emit('close')">
    <div class="dialog panel panel-accent">
      <div class="d-head">
        <span class="section-title">编排 · {{ ws?.name || '' }}</span>
        <button class="btn btn-ghost btn-icon" title="关闭" @click="emit('close')">
          <Icon name="kill" :size="13" />
        </button>
      </div>

      <div class="d-body">
        <!-- 左侧：指令池 + 检测模板 -->
        <aside class="palette">
          <div class="pane-cap">启动指令 <span class="pane-sub">点击/拖拽加入</span></div>
          <div class="palette-list">
            <button
              v-for="cmd in ws?.commands || []"
              :key="cmd.id"
              class="palette-item"
              :class="{ included: includedCommandIds.has(cmd.id) }"
              :draggable="!includedCommandIds.has(cmd.id)"
              @click="addCommand(cmd)"
              @dragstart="onPaletteCommandDragStart($event, cmd)"
            >
              <span class="check">{{ includedCommandIds.has(cmd.id) ? '✓' : '' }}</span>
              <span class="dot" :class="cmd.status"></span>
              <span class="pi-text">
                <span class="pi-name ellipsis">{{ cmd.name }}</span>
                <span class="pi-path ellipsis mono">{{ cmd.mainFile }}</span>
              </span>
            </button>
            <div v-if="(ws?.commands || []).length === 0" class="pane-empty">暂无启动指令</div>
          </div>

          <div class="pane-cap probe-cap">检测模板 <span class="pane-sub">可拖入管道</span></div>
          <div class="probe-templates">
            <button class="probe-tpl" draggable="true" @click="addProbe('nats')" @dragstart="onPaletteProbeDragStart($event, 'nats')">
              <Icon name="activity" :size="11" />NATS 心跳
            </button>
            <button class="probe-tpl" draggable="true" @click="addProbe('http')" @dragstart="onPaletteProbeDragStart($event, 'http')">
              <Icon name="activity" :size="11" />HTTP 检测
            </button>
            <button class="probe-tpl" draggable="true" @click="addProbe('tcp')" @dragstart="onPaletteProbeDragStart($event, 'tcp')">
              <Icon name="activity" :size="11" />TCP 检测
            </button>
          </div>
          <div class="palette-hint">拖拽右侧卡片可调整执行顺序</div>
        </aside>

        <!-- 中间：管道流程 -->
        <section class="center-pane">
          <div class="pane-cap">
            管道流程
            <span class="pane-sub mono">{{ steps.length }} 步骤 / 拖拽排序</span>
          </div>
          <OrchestrationPipeline
            :steps="steps"
            :commands="ws?.commands || []"
            :selected-id="selectedId"
            @select="(id) => (selectedId = id)"
            @remove="removeStep"
            @reorder="onReorder"
            @drop-palette="onDropPalette"
            @insert-probe="(index) => addProbe('http', index)"
          />
        </section>

        <!-- 右侧：步骤属性 -->
        <aside class="inspector">
          <div class="pane-cap">步骤属性</div>
          <template v-if="selectedStep">
            <template v-if="selectedStep.kind === 'command'">
              <div class="ins-title">
                <span class="dot" :class="selectedCommand?.status || 'stopped'"></span>
                <span class="ellipsis">{{ selectedCommand?.name || selectedStep.commandId }}</span>
              </div>
              <div class="ins-path mono ellipsis" :title="selectedCommand?.mainFile">
                {{ selectedCommand?.mainFile || '' }}
              </div>
              <div class="ins-group ins-grid">
                <label class="field">
                  <span class="ins-label">启动后固定等待 (ms)</span>
                  <input v-model.number="selectedStep.startWaitMs" class="input" type="number" min="0" step="100" />
                </label>
                <label class="field">
                  <span class="ins-label">停止超时 (ms)</span>
                  <input v-model.number="selectedStep.stopTimeoutMs" class="input" type="number" min="0" step="500" />
                </label>
              </div>
              <label class="chk-row ins-continue">
                <input v-model="selectedStep.continueOnError" type="checkbox" />
                <span>失败后继续后续步骤</span>
              </label>
              <div class="ins-help">固定等待结束后，按管道顺序继续执行下一个步骤。</div>
              <button class="btn btn-danger btn-sm ins-remove" @click="removeStep(selectedStep.id)">
                <Icon name="trash" :size="12" />移出管道
              </button>
            </template>

            <template v-else-if="selectedStep.kind === 'probe' && selectedProbe">
              <div class="ins-title">
                <span class="probe-ico"><Icon name="activity" :size="13" /></span>
                <span class="ellipsis">检测步骤</span>
              </div>

              <label class="field">
                <span class="ins-label">名称（可选）</span>
                <input v-model="selectedProbe.name" class="input" type="text" placeholder="例如：等待面板就绪" />
              </label>

              <div class="ins-group ins-grid">
                <label class="field">
                  <span class="ins-label">类型</span>
                  <select class="input" :value="selectedProbe.type" @change="onProbeTypeChange">
                    <option value="nats">NATS</option>
                    <option value="http">HTTP</option>
                    <option value="tcp">TCP</option>
                  </select>
                </label>
                <label class="field">
                  <span class="ins-label">超时 (ms)</span>
                  <input v-model.number="selectedProbe.timeoutMs" class="input" type="number" min="0" step="500" />
                </label>
                <label class="field">
                  <span class="ins-label">轮询间隔 (ms)</span>
                  <input v-model.number="selectedProbe.intervalMs" class="input" type="number" min="0" step="50" />
                </label>
              </div>

              <template v-if="selectedNATS">
                <label class="field">
                  <span class="ins-label">NATS URL</span>
                  <input v-model="selectedNATS.url" class="input mono" type="text" placeholder="nats://127.0.0.1:4222 或 ${NATS_URL}" />
                </label>
                <label class="field">
                  <span class="ins-label">监听主题</span>
                  <input v-model="selectedNATS.subject" class="input mono" type="text" placeholder="例如 app.heartbeat.panel" />
                </label>
                <template v-if="selectedNATSAuth">
                  <div class="ins-group ins-grid">
                    <label class="field">
                      <span class="ins-label">User</span>
                      <input v-model="selectedNATSAuth.user" class="input" type="text" autocomplete="off" />
                    </label>
                    <label class="field">
                      <span class="ins-label">Token</span>
                      <input v-model="selectedNATSAuth.token" class="input" type="password" autocomplete="off" />
                    </label>
                  </div>
                  <label class="field">
                    <span class="ins-label">Password</span>
                    <input v-model="selectedNATSAuth.password" class="input" type="password" autocomplete="off" />
                  </label>
                </template>
                <template v-if="selectedNATSMatch">
                  <div class="ins-group ins-grid">
                    <label class="field">
                      <span class="ins-label">报文匹配</span>
                      <select v-model="selectedNATSMatch.mode" class="input">
                        <option value="any">任意消息</option>
                        <option value="contains">包含文本</option>
                        <option value="jsonEquals">JSON 字段等于</option>
                        <option value="regex">正则匹配</option>
                      </select>
                    </label>
                    <label class="field">
                      <span class="ins-label">刷新窗口 (ms)</span>
                      <input v-model.number="selectedNATS.freshnessMs" class="input" type="number" min="0" step="500" />
                    </label>
                  </div>
                  <label v-if="selectedNATSMatch.mode === 'jsonEquals'" class="field">
                    <span class="ins-label">JSON 路径（点分隔）</span>
                    <input v-model="selectedNATSMatch.path" class="input mono" type="text" placeholder="data.status" />
                  </label>
                  <label v-if="selectedNATSMatch.mode !== 'any' && selectedNATSMatch.mode !== ''" class="field">
                    <span class="ins-label">{{ selectedNATSMatch.mode === 'regex' ? '正则表达式' : '期望值' }}</span>
                    <input v-model="selectedNATSMatch.value" class="input mono" type="text" placeholder="ready" />
                  </label>
                </template>
              </template>

              <template v-else-if="selectedHTTP">
                <label class="field">
                  <span class="ins-label">URL</span>
                  <input v-model="selectedHTTP.url" class="input mono" type="text" placeholder="http://127.0.0.1:12333/health 或 ${URL}" />
                </label>
                <div class="ins-group ins-grid">
                  <label class="field">
                    <span class="ins-label">方法</span>
                    <select v-model="selectedHTTP.method" class="input">
                      <option value="GET">GET</option>
                      <option value="HEAD">HEAD</option>
                      <option value="POST">POST</option>
                    </select>
                  </label>
                  <label class="field">
                    <span class="ins-label">期望状态码</span>
                    <input v-model="httpStatusText" class="input mono" type="text" placeholder="200,204（空=2xx/3xx）" />
                  </label>
                </div>
              </template>

              <template v-else-if="selectedTCP">
                <label class="field">
                  <span class="ins-label">Address (host:port)</span>
                  <input v-model="selectedTCP.address" class="input mono" type="text" placeholder="127.0.0.1:4222" />
                </label>
              </template>

              <label class="field">
                <span class="ins-label">条件执行</span>
                <select v-model="selectedStep.whenStepId" class="input">
                  <option value="">始终执行</option>
                  <option v-for="s in otherSteps" :key="s.id" :value="s.id">{{ nameOfStep(s) }}</option>
                </select>
              </label>
              <div class="ins-help">选择某步骤后，仅当该步骤在本次管道中时才执行此检测；否则自动跳过。变量支持 ${VAR}。</div>

              <label class="chk-row ins-continue">
                <input v-model="selectedStep.continueOnError" type="checkbox" />
                <span>检测失败后继续后续步骤</span>
              </label>

              <button class="btn btn-danger btn-sm ins-remove" @click="removeStep(selectedStep.id)">
                <Icon name="trash" :size="12" />移出管道
              </button>
            </template>
          </template>
          <div v-else class="pane-empty">点击管道步骤查看属性</div>
        </aside>
      </div>

      <!-- 顺序预览 -->
      <div class="order-preview">
        <div class="order-row">
          <span class="order-label">启动顺序</span>
          <div class="order-chips">
            <template v-if="startPreviewNames.length === 0">
              <span class="ins-empty">未配置</span>
            </template>
            <template v-for="(name, i) in startPreviewNames" :key="i">
              <span class="order-chip" :class="{ probe: steps[i]?.kind === 'probe' }">{{ name }}</span>
              <span v-if="i < startPreviewNames.length - 1" class="order-arrow">→</span>
            </template>
          </div>
        </div>
        <div class="order-row">
          <span class="order-label">停止顺序</span>
          <div class="order-chips">
            <template v-if="stopPreviewNames.length === 0">
              <span class="ins-empty">无启动指令</span>
            </template>
            <template v-for="(name, i) in stopPreviewNames" :key="i">
              <span class="order-chip stop">{{ name }}</span>
              <span v-if="i < stopPreviewNames.length - 1" class="order-arrow">→</span>
            </template>
          </div>
        </div>
        <div v-if="errorText" class="err-line"><Icon name="warning" :size="12" /><span>{{ errorText }}</span></div>
      </div>

      <div class="d-foot">
        <button class="btn" :disabled="busy" @click="resetDefault">恢复默认顺序</button>
        <span class="foot-hint">检测步骤不参与停止顺序；未加入的指令不参与全部启动/停止</span>
        <button class="btn" :disabled="busy" @click="emit('close')">取消</button>
        <button class="btn btn-primary" :disabled="busy || !!validationError" @click="save">
          <Icon name="zap" :size="13" />保存编排
        </button>
      </div>
    </div>
  </div>
</template>

<style scoped>
.overlay {
  position: fixed;
  inset: 0;
  background: rgba(4, 6, 12, 0.66);
  backdrop-filter: blur(4px);
  z-index: 120;
  display: flex;
  align-items: center;
  justify-content: center;
}
.dialog {
  width: 1060px;
  max-width: 95vw;
  height: 84vh;
  max-height: 840px;
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 16px 18px;
  background: var(--surface);
  box-shadow: 0 20px 60px rgba(0, 0, 0, 0.55), var(--glow);
}
.d-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-shrink: 0;
}
.d-body {
  flex: 1;
  min-height: 0;
  display: grid;
  grid-template-columns: 205px minmax(0, 1fr) 280px;
  gap: 10px;
}
.palette,
.center-pane,
.inspector {
  min-height: 0;
  display: flex;
  flex-direction: column;
}
.pane-cap {
  display: flex;
  align-items: center;
  gap: 6px;
  margin-bottom: 6px;
  font-family: var(--mono);
  font-size: 9.5px;
  letter-spacing: 0.1em;
  text-transform: uppercase;
  color: var(--text-faint);
  flex-shrink: 0;
}
.pane-sub {
  margin-left: auto;
  font-size: 9px;
  letter-spacing: 0;
  text-transform: none;
}
.probe-cap {
  margin-top: 10px;
}
.palette-list {
  flex: 1;
  min-height: 80px;
  overflow-y: auto;
  display: flex;
  flex-direction: column;
  gap: 4px;
  padding-right: 2px;
}
.palette-item {
  display: flex;
  align-items: center;
  gap: 6px;
  padding: 6px 7px;
  text-align: left;
  background: var(--surface-2);
  border: 1px solid var(--line-faint);
  border-radius: var(--radius-sm);
  color: var(--text-dim);
  cursor: pointer;
  transition: all 0.12s;
}
.palette-item:hover {
  border-color: var(--line);
  background: var(--surface-3);
}
.palette-item.included {
  border-color: rgba(56, 242, 200, 0.28);
  background: var(--accent-soft);
  color: var(--text-dim);
  cursor: default;
}
.check {
  width: 14px;
  height: 14px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  border: 1px solid var(--line-faint);
  border-radius: 3px;
  font-size: 9px;
  color: var(--accent);
  flex-shrink: 0;
}
.included .check {
  border-color: var(--accent);
}
.pi-text {
  display: flex;
  flex-direction: column;
  min-width: 0;
  flex: 1;
}
.pi-name {
  font-size: 11.5px;
  color: #e6edf3;
}
.pi-path {
  font-size: 9px;
  color: var(--text-faint);
}
.probe-templates {
  display: flex;
  flex-direction: column;
  gap: 4px;
}
.probe-tpl {
  display: flex;
  align-items: center;
  gap: 5px;
  padding: 6px 8px;
  font-size: 10.5px;
  color: var(--warn);
  background: rgba(255, 196, 84, 0.07);
  border: 1px solid rgba(255, 196, 84, 0.25);
  border-radius: var(--radius-sm);
  cursor: grab;
}
.probe-tpl:hover {
  background: rgba(255, 196, 84, 0.14);
}
.palette-hint {
  margin-top: 8px;
  font-size: 9.5px;
  color: var(--text-faint);
  line-height: 1.5;
}
.inspector {
  overflow-y: auto;
  gap: 7px;
  padding-right: 2px;
}
.ins-title {
  display: flex;
  align-items: center;
  gap: 6px;
  font-size: 12px;
  color: #eef3f7;
  font-weight: 600;
}
.probe-ico {
  display: inline-flex;
  color: var(--warn);
}
.ins-path {
  font-size: 9px;
  color: var(--text-faint);
}
.ins-group {
  display: flex;
  flex-direction: column;
  gap: 5px;
}
.ins-grid {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: 6px;
}
.field {
  display: flex;
  flex-direction: column;
  gap: 3px;
  min-width: 0;
}
.ins-label {
  font-size: 9.5px;
  color: var(--text-faint);
}
.input {
  width: 100%;
  min-width: 0;
  padding: 5px 7px;
  font-size: 11px;
  color: var(--text);
  background: var(--bg-deep);
  border: 1px solid var(--line-faint);
  border-radius: 4px;
  outline: none;
}
.input:focus {
  border-color: var(--accent);
}
.chk-row {
  display: flex;
  align-items: center;
  gap: 6px;
  font-size: 10.5px;
  color: var(--text-dim);
  cursor: pointer;
}
.ins-help {
  font-size: 9.5px;
  line-height: 1.5;
  color: var(--text-faint);
}
.ins-remove {
  align-self: flex-start;
  margin-top: 4px;
}
.order-preview {
  flex-shrink: 0;
  padding: 7px 9px;
  background: var(--bg-deep);
  border: 1px solid var(--line-faint);
  border-radius: var(--radius-sm);
  display: flex;
  flex-direction: column;
  gap: 5px;
}
.order-row {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
}
.order-label {
  width: 54px;
  flex-shrink: 0;
  font-size: 9.5px;
  color: var(--text-faint);
}
.order-chips {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 4px;
  min-width: 0;
}
.order-chip {
  padding: 2px 6px;
  font-size: 9.5px;
  color: var(--text-dim);
  background: var(--surface-2);
  border: 1px solid var(--line-faint);
  border-radius: 10px;
}
.order-chip.probe {
  color: var(--warn);
  border-color: rgba(255, 196, 84, 0.3);
  background: rgba(255, 196, 84, 0.07);
}
.order-chip.stop {
  color: var(--text-faint);
  border-style: dashed;
}
.order-arrow {
  font-size: 10px;
  color: var(--text-faint);
}
.err-line {
  display: flex;
  align-items: center;
  gap: 5px;
  font-size: 10px;
  color: var(--danger);
}
.d-foot {
  flex-shrink: 0;
  display: flex;
  align-items: center;
  gap: 8px;
}
.foot-hint {
  flex: 1;
  font-size: 9.5px;
  color: var(--text-faint);
}
</style>
