<script setup lang="ts">
import { computed, reactive, watch } from 'vue'
import type { LaunchCommand, OrchestrationNode } from '../types'

const props = defineProps<{
  nodes: OrchestrationNode[]
  commands: LaunchCommand[]
  selectedId: string
}>()
const emit = defineEmits<{ (e: 'select', id: string): void }>()

const CARD_W = 156
const CARD_H = 50
const GAP_X = 200
const GAP_Y = 78

const positions = reactive<Record<string, { x: number; y: number }>>({})

const commandMap = computed<Record<string, LaunchCommand>>(() => {
  const m: Record<string, LaunchCommand> = {}
  for (const c of props.commands) m[c.id] = c
  return m
})

function nameOf(id: string): string {
  return commandMap.value[id]?.name || id
}

const layoutKey = computed(() =>
  props.nodes.map((n) => `${n.commandId}:${(n.dependsOn || []).join(',')}`).join('|'),
)

function autoLayout(): void {
  const layer: Record<string, number> = {}
  for (const n of props.nodes) layer[n.commandId] = 0
  for (let iter = 0; iter < props.nodes.length; iter++) {
    let changed = false
    for (const n of props.nodes) {
      let next = 0
      for (const dep of n.dependsOn || []) {
        if (dep in layer) next = Math.max(next, layer[dep] + 1)
      }
      if (next > layer[n.commandId]) {
        layer[n.commandId] = next
        changed = true
      }
    }
    if (!changed) break
  }
  const rows: Record<number, number> = {}
  for (const n of props.nodes) {
    const l = layer[n.commandId] || 0
    const r = rows[l] || 0
    rows[l] = r + 1
    positions[n.commandId] = { x: 24 + l * GAP_X, y: 24 + r * GAP_Y }
  }
  const alive = new Set(props.nodes.map((n) => n.commandId))
  for (const id of Object.keys(positions)) {
    if (!alive.has(id)) delete positions[id]
  }
}

watch(layoutKey, autoLayout, { immediate: true })

const canvasWidth = computed(() => {
  let max = 0
  for (const n of props.nodes) {
    const p = positions[n.commandId]
    if (p) max = Math.max(max, p.x + CARD_W)
  }
  return Math.max(560, max + 28)
})

const canvasHeight = computed(() => {
  let max = 0
  for (const n of props.nodes) {
    const p = positions[n.commandId]
    if (p) max = Math.max(max, p.y + CARD_H)
  }
  return Math.max(260, max + 36)
})

interface GraphEdge {
  key: string
  d: string
  kind: 'start' | 'stop'
}

const edges = computed<GraphEdge[]>(() => {
  const out: GraphEdge[] = []
  for (const n of props.nodes) {
    for (const dep of n.dependsOn || []) {
      const a = positions[dep]
      const b = positions[n.commandId]
      if (!a || !b) continue
      const x1 = a.x + CARD_W
      const y1 = a.y + CARD_H / 2
      const x2 = b.x
      const y2 = b.y + CARD_H / 2
      const mid = (x1 + x2) / 2
      out.push({
        key: `start:${dep}->${n.commandId}`,
        d: `M ${x1} ${y1} C ${mid} ${y1}, ${mid} ${y2}, ${x2} ${y2}`,
        kind: 'start',
      })
    }
    for (const before of n.stopBefore || []) {
      const a = positions[n.commandId]
      const b = positions[before]
      if (!a || !b) continue
      const x1 = a.x + CARD_W / 2
      const y1 = a.y + CARD_H
      const x2 = b.x + CARD_W / 2
      const y2 = b.y
      const midY = Math.max(y1, y2) + 26
      out.push({
        key: `stop:${n.commandId}->${before}`,
        d: `M ${x1} ${y1} C ${x1} ${midY}, ${x2} ${midY}, ${x2} ${y2}`,
        kind: 'stop',
      })
    }
  }
  return out
})

interface DragState {
  id: string
  startX: number
  startY: number
  origX: number
  origY: number
}

let drag: DragState | null = null

function onPointerDown(e: PointerEvent, id: string): void {
  emit('select', id)
  const p = positions[id]
  if (!p) return
  drag = { id, startX: e.clientX, startY: e.clientY, origX: p.x, origY: p.y }
  ;(e.currentTarget as HTMLElement).setPointerCapture(e.pointerId)
}

function onPointerMove(e: PointerEvent): void {
  if (!drag) return
  positions[drag.id] = {
    x: Math.max(0, drag.origX + e.clientX - drag.startX),
    y: Math.max(0, drag.origY + e.clientY - drag.startY),
  }
}

function onPointerUp(): void {
  drag = null
}
</script>

<template>
  <div class="graph-scroll">
    <div class="graph-canvas" :style="{ width: canvasWidth + 'px', height: canvasHeight + 'px' }">
      <svg class="edges" :width="canvasWidth" :height="canvasHeight">
        <defs>
          <marker id="arrow-start" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="7" markerHeight="7" orient="auto-start-reverse">
            <path d="M 0 0 L 10 5 L 0 10 z" fill="rgba(56,242,200,0.75)" />
          </marker>
          <marker id="arrow-stop" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="7" markerHeight="7" orient="auto-start-reverse">
            <path d="M 0 0 L 10 5 L 0 10 z" fill="rgba(255,45,120,0.8)" />
          </marker>
        </defs>
        <path
          v-for="e in edges"
          :key="e.key"
          :d="e.d"
          class="edge"
          :class="e.kind"
          :marker-end="e.kind === 'start' ? 'url(#arrow-start)' : 'url(#arrow-stop)'"
        />
      </svg>

      <div
        v-for="n in nodes"
        :key="n.commandId"
        class="node"
        :class="{
          selected: selectedId === n.commandId,
          running: ['running', 'starting', 'building'].includes(commandMap[n.commandId]?.status || ''),
        }"
        :style="{ left: (positions[n.commandId]?.x ?? 0) + 'px', top: (positions[n.commandId]?.y ?? 0) + 'px' }"
        @pointerdown="onPointerDown($event, n.commandId)"
        @pointermove="onPointerMove"
        @pointerup="onPointerUp"
        @pointercancel="onPointerUp"
      >
        <span class="dot" :class="commandMap[n.commandId]?.status || 'stopped'"></span>
        <div class="node-text">
          <div class="node-name ellipsis">{{ nameOf(n.commandId) }}</div>
          <div class="node-meta mono">
            <span v-if="(n.stopBefore || []).length" class="prio">先停</span>
            <span v-if="(n.dependsOn || []).length">{{ (n.dependsOn || []).length }} 依赖</span>
            <span v-if="!(n.dependsOn || []).length && !(n.stopBefore || []).length">独立</span>
          </div>
        </div>
      </div>

      <div v-if="nodes.length === 0" class="graph-empty">
        <span class="mono">左侧点击指令加入编排</span>
      </div>
      <div class="legend">
        <span class="lg start">启动依赖 →</span>
        <span class="lg stop">停止优先 ⇢</span>
      </div>
    </div>
  </div>
</template>

<style scoped>
.graph-scroll {
  flex: 1;
  min-height: 0;
  overflow: auto;
  background:
    linear-gradient(rgba(56, 242, 200, 0.04) 1px, transparent 1px),
    linear-gradient(90deg, rgba(56, 242, 200, 0.04) 1px, transparent 1px),
    var(--bg-deep);
  background-size: 28px 28px;
  border: 1px solid var(--line-faint);
  border-radius: var(--radius-sm);
}
.graph-canvas {
  position: relative;
  min-width: 100%;
  min-height: 100%;
}
.edges {
  position: absolute;
  inset: 0;
  pointer-events: none;
}
.edge {
  fill: none;
  stroke-width: 1.5;
}
.edge.start {
  stroke: rgba(56, 242, 200, 0.55);
}
.edge.stop {
  stroke: rgba(255, 45, 120, 0.6);
  stroke-dasharray: 5 4;
}
.node {
  position: absolute;
  width: 156px;
  height: 50px;
  display: flex;
  align-items: center;
  gap: 7px;
  padding: 0 9px;
  background: var(--surface-2);
  border: 1px solid var(--line-faint);
  border-radius: var(--radius-sm);
  cursor: grab;
  user-select: none;
  touch-action: none;
  transition: border-color 0.12s, box-shadow 0.12s, background 0.12s;
}
.node:active {
  cursor: grabbing;
}
.node:hover {
  border-color: var(--line);
  background: var(--surface-3);
}
.node.selected {
  border-color: var(--accent);
  box-shadow: 0 0 0 1px rgba(56, 242, 200, 0.35), var(--glow);
}
.node.running .node-name {
  color: var(--accent);
}
.node-text {
  min-width: 0;
  flex: 1;
}
.node-name {
  font-size: 11.5px;
  font-weight: 600;
  color: #e6edf3;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.node-meta {
  display: flex;
  align-items: center;
  gap: 6px;
  margin-top: 2px;
  font-size: 9px;
  color: var(--text-faint);
}
.prio {
  color: var(--danger);
}
.graph-empty {
  position: absolute;
  inset: 0;
  display: flex;
  align-items: center;
  justify-content: center;
  color: var(--text-faint);
  font-size: 11px;
  pointer-events: none;
}
.legend {
  position: absolute;
  right: 10px;
  bottom: 8px;
  display: flex;
  gap: 12px;
  font-family: var(--mono);
  font-size: 9px;
  pointer-events: none;
}
.lg.start {
  color: rgba(56, 242, 200, 0.8);
}
.lg.stop {
  color: rgba(255, 45, 120, 0.85);
}
.dot {
  width: 7px;
  height: 7px;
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
