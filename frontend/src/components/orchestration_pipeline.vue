<script setup lang="ts">
import { computed, ref } from 'vue'
import Icon from './Icon.vue'
import type { LaunchCommand, OrchestrationStep } from '../types'

const props = defineProps<{
  steps: OrchestrationStep[]
  commands: LaunchCommand[]
  selectedId: string
}>()
const emit = defineEmits<{
  (e: 'select', id: string): void
  (e: 'remove', id: string): void
  (e: 'reorder', from: number, to: number): void
  (e: 'drop-palette', payload: string, index: number): void
  (e: 'insert-probe', index: number): void
}>()

const commandMap = computed<Record<string, LaunchCommand>>(() => {
  const m: Record<string, LaunchCommand> = {}
  for (const c of props.commands) m[c.id] = c
  return m
})

function stepName(s: OrchestrationStep): string {
  if (s.kind === 'command') return commandMap.value[s.commandId || '']?.name || s.commandId || '未知指令'
  const p = s.probe
  if (!p) return '检测'
  if (p.name?.trim()) return p.name.trim()
  if (p.type === 'nats') return `NATS 心跳 · ${p.nats?.subject || ''}`
  if (p.type === 'http') return `HTTP 检测 · ${p.http?.url || ''}`
  if (p.type === 'tcp') return `TCP 检测 · ${p.tcp?.address || ''}`
  return '检测'
}

function stepDetail(s: OrchestrationStep): string {
  if (s.kind === 'command') {
    const c = commandMap.value[s.commandId || '']
    return c?.mainFile || s.commandId || ''
  }
  const p = s.probe
  if (!p) return ''
  const parts: string[] = []
  if (p.timeoutMs) parts.push(`超时 ${p.timeoutMs}ms`)
  if (p.intervalMs) parts.push(`间隔 ${p.intervalMs}ms`)
  if (p.type === 'http' && p.http?.expectedStatus?.length) parts.push(`状态 ${p.http.expectedStatus.join('/')}`)
  if (p.type === 'nats' && p.nats?.match?.mode && p.nats.match.mode !== 'any') parts.push(`匹配 ${p.nats.match.mode}`)
  if (s.whenStepId) parts.push('按步骤条件执行')
  return parts.join(' · ')
}

function commandStatus(s: OrchestrationStep): string {
  if (s.kind !== 'command') return ''
  return commandMap.value[s.commandId || '']?.status || 'stopped'
}

const dragFrom = ref<number | null>(null)
const dragOver = ref<number | null>(null)
const endOver = ref(false)

function onCardDragStart(e: DragEvent, i: number): void {
  dragFrom.value = i
  if (e.dataTransfer) {
    e.dataTransfer.effectAllowed = 'move'
    e.dataTransfer.setData('text/plain', `move:${i}`)
  }
}

function onCardDragOver(e: DragEvent, i: number): void {
  e.preventDefault()
  dragOver.value = i
}

function onCardDragLeave(i: number): void {
  if (dragOver.value === i) dragOver.value = null
}

function onCardDrop(e: DragEvent, i: number): void {
  e.preventDefault()
  const data = e.dataTransfer?.getData('text/plain') || ''
  if (dragFrom.value !== null) {
    if (dragFrom.value !== i) emit('reorder', dragFrom.value, i)
  } else if (data) {
    emit('drop-palette', data, i)
  }
  resetDrag()
}

function onEndDragOver(e: DragEvent): void {
  e.preventDefault()
  endOver.value = true
}

function onEndDrop(e: DragEvent): void {
  e.preventDefault()
  const data = e.dataTransfer?.getData('text/plain') || ''
  if (dragFrom.value !== null) {
    emit('reorder', dragFrom.value, props.steps.length)
  } else if (data) {
    emit('drop-palette', data, props.steps.length)
  }
  resetDrag()
}

function resetDrag(): void {
  dragFrom.value = null
  dragOver.value = null
  endOver.value = false
}
</script>

<template>
  <div class="pipeline-scroll">
    <div v-if="steps.length === 0" class="pipe-empty">
      <Icon name="workflow" :size="24" />
      <span>从左侧添加启动指令或检测，或拖拽到这里</span>
    </div>

    <div v-else class="pipeline">
      <template v-for="(s, i) in steps" :key="s.id">
        <button class="gap-add" title="在此位置插入检测" @click="emit('insert-probe', i)">
          <Icon name="plus" :size="10" /><span>插入检测</span>
        </button>
        <div
          class="pipe-card"
          :class="{
            selected: selectedId === s.id,
            probe: s.kind === 'probe',
            dragging: dragFrom === i,
            over: dragOver === i,
          }"
          draggable="true"
          @click="emit('select', s.id)"
          @dragstart="onCardDragStart($event, i)"
          @dragover="onCardDragOver($event, i)"
          @dragleave="onCardDragLeave(i)"
          @drop="onCardDrop($event, i)"
          @dragend="resetDrag"
        >
          <span class="handle" title="拖拽调整顺序"><Icon name="grip" :size="12" /></span>
          <span class="idx mono">{{ i + 1 }}</span>
          <span v-if="s.kind === 'probe'" class="kind-badge probe"><Icon name="activity" :size="11" /></span>
          <span v-else class="kind-badge cmd"><Icon name="cube" :size="11" /></span>
          <span v-if="s.kind === 'command'" class="dot" :class="commandStatus(s)"></span>
          <div class="card-text">
            <div class="card-name ellipsis">{{ stepName(s) }}</div>
            <div class="card-sub ellipsis mono">{{ stepDetail(s) || (s.kind === 'probe' ? '检测步骤' : '启动指令') }}</div>
          </div>
          <span class="card-kind mono">{{ s.kind === 'probe' ? '检测' : '启动' }}</span>
          <button class="card-del" title="移出管道" @click.stop="emit('remove', s.id)">
            <Icon name="trash" :size="11" />
          </button>
        </div>
      </template>

      <button class="gap-add" title="在末尾插入检测" @click="emit('insert-probe', steps.length)">
        <Icon name="plus" :size="10" /><span>插入检测</span>
      </button>
      <div class="end-zone" :class="{ over: endOver }" @dragover="onEndDragOver" @drop="onEndDrop">
        拖拽到此处追加步骤
      </div>
    </div>
  </div>
</template>

<style scoped>
.pipeline-scroll {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  padding: 8px;
  background: var(--bg-deep);
  border: 1px solid var(--line-faint);
  border-radius: var(--radius-sm);
}
.pipe-empty {
  height: 100%;
  min-height: 180px;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 8px;
  color: var(--text-faint);
  font-size: 11px;
}
.pipeline {
  display: flex;
  flex-direction: column;
  gap: 2px;
}
.gap-add {
  align-self: center;
  display: inline-flex;
  align-items: center;
  gap: 3px;
  padding: 2px 8px;
  font-size: 9px;
  color: var(--text-faint);
  background: transparent;
  border: 1px dashed transparent;
  border-radius: 10px;
  cursor: pointer;
}
.gap-add:hover {
  color: var(--accent);
  border-color: rgba(56, 242, 200, 0.35);
  background: var(--accent-soft);
}
.pipe-card {
  display: flex;
  align-items: center;
  gap: 7px;
  padding: 7px 8px;
  background: var(--surface-2);
  border: 1px solid var(--line-faint);
  border-radius: var(--radius-sm);
  cursor: pointer;
  min-width: 0;
  transition: border-color 0.12s, background 0.12s, opacity 0.12s;
}
.pipe-card:hover {
  border-color: var(--line);
  background: var(--surface-3);
}
.pipe-card.selected {
  border-color: rgba(56, 242, 200, 0.55);
  box-shadow: inset 2px 0 0 var(--accent);
}
.pipe-card.probe {
  border-left: 2px solid rgba(255, 196, 84, 0.55);
  background: linear-gradient(90deg, rgba(255, 196, 84, 0.05), var(--surface-2) 40%);
}
.pipe-card.dragging {
  opacity: 0.45;
}
.pipe-card.over {
  border-color: var(--accent);
  box-shadow: 0 0 0 1px var(--accent);
}
.handle {
  display: inline-flex;
  color: var(--text-faint);
  cursor: grab;
  flex-shrink: 0;
}
.idx {
  width: 17px;
  font-size: 9px;
  color: var(--text-faint);
  text-align: right;
  flex-shrink: 0;
}
.kind-badge {
  width: 22px;
  height: 22px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  border-radius: 4px;
  flex-shrink: 0;
}
.kind-badge.cmd {
  color: var(--accent);
  background: var(--accent-soft);
}
.kind-badge.probe {
  color: var(--warn);
  background: rgba(255, 196, 84, 0.12);
}
.card-text {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 2px;
}
.card-name {
  font-size: 11.5px;
  color: #e6edf3;
}
.card-sub {
  font-size: 9px;
  color: var(--text-faint);
}
.card-kind {
  font-size: 8.5px;
  color: var(--text-faint);
  border: 1px solid var(--line-faint);
  border-radius: 3px;
  padding: 1px 4px;
  flex-shrink: 0;
}
.card-del {
  width: 20px;
  height: 20px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  border: none;
  background: transparent;
  color: var(--text-faint);
  border-radius: 3px;
  cursor: pointer;
  flex-shrink: 0;
}
.card-del:hover {
  color: var(--danger);
  background: rgba(255, 45, 120, 0.12);
}
.end-zone {
  margin-top: 4px;
  padding: 10px;
  border: 1px dashed var(--line-faint);
  border-radius: var(--radius-sm);
  text-align: center;
  font-size: 9.5px;
  color: var(--text-faint);
  transition: all 0.12s;
}
.end-zone.over {
  border-color: var(--accent);
  color: var(--accent);
  background: var(--accent-soft);
}
</style>
