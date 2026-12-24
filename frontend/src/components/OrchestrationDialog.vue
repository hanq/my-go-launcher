<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import Icon from './Icon.vue'
import OrchestrationGraph from './OrchestrationGraph.vue'
import { saveOrchestration, store } from '../store'
import type { LaunchCommand, Orchestration, OrchestrationNode } from '../types'

const props = defineProps<{ workspaceId: string }>()
const emit = defineEmits<{ (e: 'close'): void }>()

const ws = computed(() => store.workspaces.find((w) => w.id === props.workspaceId))
const nodes = ref<OrchestrationNode[]>([])
const selectedId = ref('')
const busy = ref(false)

const commandMap = computed<Record<string, LaunchCommand>>(() => {
  const m: Record<string, LaunchCommand> = {}
  for (const c of ws.value?.commands || []) m[c.id] = c
  return m
})

function freshNode(commandId: string): OrchestrationNode {
  return {
    commandId,
    dependsOn: [],
    stopBefore: [],
    startWaitMs: 0,
    stopTimeoutMs: 0,
    continueOnError: false,
  }
}

function initFromWorkspace(): void {
  const w = ws.value
  if (!w) {
    nodes.value = []
    return
  }
  const saved = w.orchestration?.nodes
  if (saved && saved.length > 0) {
    nodes.value = saved
      .filter((n) => commandMap.value[n.commandId])
      .map((n) => ({
        commandId: n.commandId,
        dependsOn: [...(n.dependsOn || [])],
        stopBefore: [...(n.stopBefore || [])],
        startWaitMs: n.startWaitMs || 0,
        stopTimeoutMs: n.stopTimeoutMs || 0,
        continueOnError: !!n.continueOnError,
      }))
  } else {
    nodes.value = w.commands.map((c) => freshNode(c.id))
  }
  selectedId.value = nodes.value[0]?.commandId || ''
  store.error = ''
}

initFromWorkspace()
watch(() => props.workspaceId, initFromWorkspace)

const includedIds = computed(() => new Set(nodes.value.map((n) => n.commandId)))
const availableCommands = computed(() => (ws.value?.commands || []).filter((c) => !includedIds.value.has(c.id)))
const selectedNode = computed(() => nodes.value.find((n) => n.commandId === selectedId.value) || null)
const selectedCommand = computed(() => (selectedNode.value ? commandMap.value[selectedNode.value.commandId] : undefined))
const otherNodes = computed(() => nodes.value.filter((n) => n.commandId !== selectedId.value))

function nameOf(id: string): string {
  return commandMap.value[id]?.name || id
}

function isRunning(status: string | undefined): boolean {
  return status === 'running' || status === 'starting' || status === 'building'
}

function toggleInclude(cmd: LaunchCommand): void {
  store.error = ''
  if (includedIds.value.has(cmd.id)) {
    removeNode(cmd.id)
  } else {
    nodes.value.push(freshNode(cmd.id))
    selectedId.value = cmd.id
  }
}

function removeNode(id: string): void {
  nodes.value = nodes.value.filter((n) => n.commandId !== id)
  for (const n of nodes.value) {
    n.dependsOn = (n.dependsOn || []).filter((x) => x !== id)
    n.stopBefore = (n.stopBefore || []).filter((x) => x !== id)
  }
  if (selectedId.value === id) selectedId.value = nodes.value[0]?.commandId || ''
}

function hasRef(field: 'dependsOn' | 'stopBefore', targetId: string): boolean {
  return (selectedNode.value?.[field] || []).includes(targetId)
}

function toggleRef(field: 'dependsOn' | 'stopBefore', targetId: string): void {
  const n = selectedNode.value
  if (!n) return
  store.error = ''
  const arr = [...(n[field] || [])]
  const idx = arr.indexOf(targetId)
  if (idx >= 0) arr.splice(idx, 1)
  else arr.push(targetId)
  n[field] = arr
}

interface TopoResult {
  order: string[]
  error: string
}

function topo(edges: Record<string, string[]>, label: string): TopoResult {
  const ids = nodes.value.map((n) => n.commandId)
  const idx: Record<string, number> = {}
  ids.forEach((id, i) => (idx[id] = i))
  const indeg: Record<string, number> = {}
  ids.forEach((id) => (indeg[id] = 0))
  const clean: Record<string, string[]> = {}
  for (const id of ids) clean[id] = []
  for (const u of Object.keys(edges)) {
    if (!(u in indeg)) continue
    const seen = new Set<string>()
    for (const v of edges[u] || []) {
      if (v === u || !(v in indeg) || seen.has(v)) continue
      seen.add(v)
      clean[u].push(v)
      indeg[v]++
    }
  }
  const used = new Set<string>()
  const order: string[] = []
  while (order.length < ids.length) {
    let pick = ''
    let pickIdx = ids.length + 1
    for (const id of ids) {
      if (used.has(id) || indeg[id] !== 0) continue
      if (idx[id] < pickIdx) {
        pick = id
        pickIdx = idx[id]
      }
    }
    if (!pick) {
      const rest = ids.filter((id) => !used.has(id)).map(nameOf)
      return { order: [], error: `${label}存在循环依赖：${rest.join(' → ')}` }
    }
    used.add(pick)
    order.push(pick)
    for (const v of clean[pick]) indeg[v]--
  }
  return { order, error: '' }
}

const startResult = computed<TopoResult>(() => {
  const edges: Record<string, string[]> = {}
  for (const n of nodes.value) {
    for (const dep of n.dependsOn || []) {
      ;(edges[dep] ||= []).push(n.commandId)
    }
  }
  return topo(edges, '启动编排')
})

function cloneEdges(src: Record<string, string[]>): Record<string, string[]> {
  const out: Record<string, string[]> = {}
  for (const k of Object.keys(src)) out[k] = [...src[k]]
  return out
}

function hasPath(edges: Record<string, string[]>, from: string, to: string): boolean {
  if (from === to) return true
  const seen = new Set<string>([from])
  const queue = [from]
  while (queue.length) {
    const u = queue.shift()!
    for (const v of edges[u] || []) {
      if (v === to) return true
      if (!seen.has(v)) {
        seen.add(v)
        queue.push(v)
      }
    }
  }
  return false
}

const stopResult = computed<TopoResult>(() => {
  const explicit: Record<string, string[]> = {}
  for (const n of nodes.value) {
    for (const before of n.stopBefore || []) {
      ;(explicit[n.commandId] ||= []).push(before)
    }
  }
  const explicitCheck = topo(explicit, '停止编排')
  if (explicitCheck.error) return explicitCheck
  let edges = cloneEdges(explicit)
  for (const n of nodes.value) {
    for (const dep of n.dependsOn || []) {
      if (hasPath(explicit, dep, n.commandId)) continue
      const candidate = cloneEdges(edges)
      ;(candidate[n.commandId] ||= []).push(dep)
      if (topo(candidate, '停止编排').error) continue
      edges = candidate
    }
  }
  return topo(edges, '停止编排')
})

const validationError = computed(() => startResult.value.error || stopResult.value.error)
const errorText = computed(() => validationError.value || store.error)

function resetDefault(): void {
  const w = ws.value
  if (!w) return
  store.error = ''
  nodes.value = w.commands.map((c) => freshNode(c.id))
  selectedId.value = nodes.value[0]?.commandId || ''
}

async function save(): Promise<void> {
  if (busy.value || validationError.value) return
  busy.value = true
  const payload: Orchestration = {
    nodes: nodes.value.map((n) => ({
      commandId: n.commandId,
      dependsOn: [...(n.dependsOn || [])],
      stopBefore: [...(n.stopBefore || [])],
      startWaitMs: Number(n.startWaitMs) || 0,
      stopTimeoutMs: Number(n.stopTimeoutMs) || 0,
      continueOnError: !!n.continueOnError,
    })),
  }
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
        <!-- 指令池 -->
        <aside class="palette">
          <div class="pane-cap">工作区指令</div>
          <div class="palette-list">
            <button
              v-for="cmd in ws?.commands || []"
              :key="cmd.id"
              class="palette-item"
              :class="{ included: includedIds.has(cmd.id) }"
              @click="toggleInclude(cmd)"
            >
              <span class="check">{{
                includedIds.has(cmd.id) ? '✓' : ''
              }}</span>
              <span class="dot" :class="cmd.status"></span>
              <span class="pi-text">
                <span class="pi-name ellipsis">{{ cmd.name }}</span>
                <span class="pi-path ellipsis mono">{{ cmd.mainFile }}</span>
              </span>
            </button>
            <div v-if="(ws?.commands || []).length === 0" class="pane-empty">
              暂无启动指令
            </div>
          </div>
          <div v-if="nodes.length === 0" class="palette-hint">至少加入一个节点后保存</div>
        </aside>

        <!-- DAG 画布 -->
        <section class="center-pane">
          <div class="pane-cap">
            DAG 编排
            <span class="pane-sub mono">{{ nodes.length }} 节点 / 拖拽可调整位置</span>
          </div>
          <OrchestrationGraph
            :nodes="nodes"
            :commands="ws?.commands || []"
            :selected-id="selectedId"
            @select="(id) => (selectedId = id)"
          />
        </section>

        <!-- 节点属性 -->
        <aside class="inspector">
          <div class="pane-cap">节点属性</div>
          <template v-if="selectedNode">
            <div class="ins-title">
              <span class="dot" :class="selectedCommand?.status || 'stopped'"></span>
              <span class="ellipsis">{{ selectedCommand?.name || selectedNode.commandId }}</span>
            </div>

            <div class="ins-group">
              <div class="ins-label">启动依赖（先启动）</div>
              <div v-if="otherNodes.length === 0" class="ins-empty">无其他节点</div>
              <label v-for="n in otherNodes" :key="n.commandId" class="chk-row">
                <input
                  type="checkbox"
                  :checked="hasRef('dependsOn', n.commandId)"
                  @change="toggleRef('dependsOn', n.commandId)"
                />
                <span class="ellipsis">{{ nameOf(n.commandId) }}</span>
              </label>
            </div>

            <div class="ins-group">
              <div class="ins-label">停止优先（先停我）</div>
              <div v-if="otherNodes.length === 0" class="ins-empty">无其他节点</div>
              <label v-for="n in otherNodes" :key="n.commandId" class="chk-row">
                <input
                  type="checkbox"
                  :checked="hasRef('stopBefore', n.commandId)"
                  @change="toggleRef('stopBefore', n.commandId)"
                />
                <span class="ellipsis">{{ nameOf(n.commandId) }}</span>
              </label>
            </div>

            <div class="ins-group ins-grid">
              <label class="field">
                <span class="ins-label">启动后等待 (ms)</span>
                <input v-model.number="selectedNode.startWaitMs" class="input" type="number" min="0" step="100" />
              </label>
              <label class="field">
                <span class="ins-label">停止超时 (ms)</span>
                <input v-model.number="selectedNode.stopTimeoutMs" class="input" type="number" min="0" step="500" />
              </label>
            </div>

            <label class="chk-row ins-continue">
              <input v-model="selectedNode.continueOnError" type="checkbox" />
              <span>失败后继续后续步骤</span>
            </label>

            <button class="btn btn-danger btn-sm ins-remove" @click="removeNode(selectedNode.commandId)">
              <Icon name="trash" :size="12" />移出编排
            </button>
          </template>
          <div v-else class="pane-empty">点击图或左侧节点查看属性</div>
        </aside>
      </div>

      <!-- 顺序预览 -->
      <div class="order-preview">
        <div class="order-row">
          <span class="order-label">启动顺序</span>
          <div v-if="startResult.error" class="order-error">{{ startResult.error }}</div>
          <div v-else class="order-chips">
            <template v-if="startResult.order.length === 0">
              <span class="ins-empty">未配置（按指令列表顺序）</span>
            </template>
            <template v-for="(id, i) in startResult.order" :key="id">
              <span class="order-chip">{{ nameOf(id) }}</span>
              <span v-if="i < startResult.order.length - 1" class="order-arrow">→</span>
            </template>
          </div>
        </div>
        <div class="order-row">
          <span class="order-label">停止顺序</span>
          <div v-if="stopResult.error" class="order-error">{{ stopResult.error }}</div>
          <div v-else class="order-chips">
            <template v-if="stopResult.order.length === 0">
              <span class="ins-empty">未配置（按指令列表顺序）</span>
            </template>
            <template v-for="(id, i) in stopResult.order" :key="id">
              <span class="order-chip stop">{{ nameOf(id) }}</span>
              <span v-if="i < stopResult.order.length - 1" class="order-arrow">→</span>
            </template>
          </div>
        </div>
        <div v-if="errorText" class="err-line">
          <Icon name="warning" :size="12" />
          <span>{{ errorText }}</span>
        </div>
      </div>

      <div class="d-foot">
        <button class="btn" :disabled="busy" @click="resetDefault">恢复默认顺序</button>
        <span class="foot-hint">未加入的指令不参与全部启动/停止</span>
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
  width: 1040px;
  max-width: 94vw;
  height: 82vh;
  max-height: 820px;
  display: flex;
  flex-direction: column;
  padding: 16px 18px;
  background: var(--surface);
  box-shadow: 0 20px 60px rgba(0, 0, 0, 0.55), var(--glow);
}
.d-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  margin-bottom: 10px;
  flex-shrink: 0;
}
.d-body {
  flex: 1;
  min-height: 0;
  display: grid;
  grid-template-columns: 190px minmax(0, 1fr) 250px;
  gap: 10px;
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
.palette,
.center-pane,
.inspector {
  min-height: 0;
  display: flex;
  flex-direction: column;
}
.palette-list {
  flex: 1;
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
  border-color: rgba(56, 242, 200, 0.35);
  background: var(--accent-soft);
  color: var(--text);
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
.palette-hint {
  margin-top: 6px;
  font-size: 10px;
  color: var(--warn);
}
.center-pane :deep(.graph-scroll) {
  flex: 1;
}
.inspector {
  overflow-y: auto;
  padding: 0 2px 0 0;
}
.ins-title {
  display: flex;
  align-items: center;
  gap: 6px;
  margin-bottom: 10px;
  font-size: 12.5px;
  font-weight: 600;
  color: #eef3f7;
}
.ins-group {
  margin-bottom: 10px;
  padding: 8px;
  background: var(--bg-deep);
  border: 1px solid var(--line-faint);
  border-radius: var(--radius-sm);
}
.ins-label {
  display: block;
  margin-bottom: 5px;
  font-family: var(--mono);
  font-size: 9px;
  letter-spacing: 0.06em;
  color: var(--text-faint);
  text-transform: uppercase;
}
.ins-empty {
  font-size: 10px;
  color: var(--text-faint);
}
.chk-row {
  display: flex;
  align-items: center;
  gap: 6px;
  padding: 3px 0;
  font-size: 11px;
  color: var(--text);
  cursor: pointer;
  min-width: 0;
}
.chk-row input {
  accent-color: var(--accent);
  flex-shrink: 0;
}
.ins-grid {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: 8px;
}
.field {
  display: flex;
  flex-direction: column;
  min-width: 0;
}
.field .input {
  width: 100%;
  height: 24px;
  font-size: 10.5px;
  padding: 0 6px;
}
.ins-continue {
  margin-bottom: 10px;
}
.ins-remove {
  width: 100%;
  justify-content: center;
}
.pane-empty {
  padding: 20px 8px;
  text-align: center;
  font-size: 10.5px;
  color: var(--text-faint);
}
.order-preview {
  flex-shrink: 0;
  margin-top: 10px;
  padding: 8px 10px;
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
  width: 56px;
  flex-shrink: 0;
  font-family: var(--mono);
  font-size: 9.5px;
  color: var(--text-faint);
  letter-spacing: 0.06em;
}
.order-chips {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 4px;
  min-width: 0;
}
.order-chip {
  padding: 1px 7px;
  font-size: 10px;
  color: var(--accent);
  background: var(--accent-soft);
  border: 1px solid rgba(56, 242, 200, 0.3);
  border-radius: 8px;
}
.order-chip.stop {
  color: var(--danger);
  background: var(--danger-soft);
  border-color: rgba(255, 45, 120, 0.35);
}
.order-arrow {
  color: var(--text-faint);
  font-size: 10px;
}
.order-error {
  font-size: 10.5px;
  color: var(--danger);
}
.err-line {
  display: flex;
  align-items: center;
  gap: 5px;
  font-size: 10.5px;
  color: var(--danger);
  line-height: 1.5;
}
.d-foot {
  flex-shrink: 0;
  display: flex;
  align-items: center;
  gap: 8px;
  margin-top: 12px;
}
.foot-hint {
  flex: 1;
  text-align: right;
  font-size: 10px;
  color: var(--text-faint);
}
.dot {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: var(--text-faint);
  flex-shrink: 0;
}
.dot.running,
.dot.starting,
.dot.building {
  background: var(--accent);
  box-shadow: var(--glow);
}
.dot.error,
.dot.exited,
.dot.killed {
  background: var(--danger);
}
</style>
