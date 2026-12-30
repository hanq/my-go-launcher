<script setup lang="ts">
import { computed } from 'vue'
import Icon from './Icon.vue'
import { store } from '../store'

const ev = computed(() => store.orchestrationEvent)
const running = computed(() => ev.value?.phase !== 'done')
const title = computed(() => (ev.value?.action === 'stop' ? '全部停止' : '全部启动'))

const statusLabel: Record<string, string> = {
  pending: '等待',
  starting: '启动中',
  waiting: '等待中',
  passed: '已通过',
  running: '运行中',
  stopping: '停止中',
  stopped: '已停止',
  skipped: '跳过',
  failed: '失败',
}

function label(status: string): string {
  return statusLabel[status] || status
}

function close(): void {
  if (running.value) return
  store.orchestrationEvent = null
}
</script>

<template>
  <div v-if="ev" class="orch-progress panel panel-accent">
    <div class="op-head">
      <span class="op-title">
        <Icon name="workflow" :size="13" />
        {{ title }}
      </span>
      <span class="op-phase mono" :class="{ running }">{{ running ? '执行中' : '已完成' }}</span>
      <button v-if="!running" class="op-close" title="关闭" @click="close">
        <Icon name="kill" :size="12" />
      </button>
    </div>
    <div class="op-steps">
      <div v-for="s in ev.steps" :key="s.stepId" class="op-step" :class="s.status">
        <span class="op-dot"></span>
        <span v-if="s.kind === 'probe'" class="op-kind">检测</span>
        <span class="op-name ellipsis">{{ s.name }}</span>
        <span class="op-status mono">{{ label(s.status) }}</span>
        <span v-if="s.message" class="op-msg ellipsis" :title="s.message">{{ s.message }}</span>
      </div>
    </div>
    <div v-if="ev.error" class="op-error">
      <Icon name="warning" :size="12" /><span>{{ ev.error }}</span>
    </div>
  </div>
</template>

<style scoped>
.orch-progress {
  position: fixed;
  right: 18px;
  bottom: 18px;
  z-index: 150;
  width: 360px;
  max-height: 46vh;
  display: flex;
  flex-direction: column;
  background: var(--surface);
  border: 1px solid var(--line);
  box-shadow: 0 14px 40px rgba(0, 0, 0, 0.5), var(--glow);
  overflow: hidden;
}
.op-head {
  display: flex;
  align-items: center;
  gap: 7px;
  padding: 8px 10px;
  border-bottom: 1px solid var(--line-faint);
  background: linear-gradient(90deg, rgba(56, 242, 200, 0.08), transparent 70%);
  flex-shrink: 0;
}
.op-title {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  font-family: var(--mono);
  font-size: 11px;
  font-weight: 700;
  color: #eef3f7;
}
.op-phase {
  margin-left: auto;
  padding: 1px 7px;
  font-size: 9px;
  color: var(--text-faint);
  background: var(--surface-3);
  border-radius: 8px;
}
.op-phase.running {
  color: var(--accent);
  background: var(--accent-soft);
}
.op-close {
  width: 20px;
  height: 20px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  background: transparent;
  border: none;
  color: var(--text-faint);
  cursor: pointer;
}
.op-close:hover {
  color: var(--danger);
}
.op-steps {
  padding: 6px 8px;
  overflow-y: auto;
  display: flex;
  flex-direction: column;
  gap: 4px;
}
.op-step {
  display: flex;
  align-items: center;
  gap: 6px;
  padding: 4px 6px;
  background: var(--bg-deep);
  border: 1px solid var(--line-faint);
  border-radius: 3px;
  font-size: 10.5px;
  min-width: 0;
}
.op-dot {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: var(--text-faint);
  flex-shrink: 0;
}
.op-step.running .op-dot,
.op-step.starting .op-dot,
.op-step.waiting .op-dot {
  background: var(--accent);
  box-shadow: var(--glow);
}
.op-step.stopping .op-dot {
  background: var(--warn);
}
.op-step.failed .op-dot {
  background: var(--danger);
}
.op-step.passed .op-dot {
  background: var(--accent);
}
.op-kind {
  padding: 0 4px;
  font-size: 8.5px;
  color: var(--warn);
  border: 1px solid rgba(255, 196, 84, 0.35);
  border-radius: 3px;
  flex-shrink: 0;
}
.op-step.stopped .op-dot {
  background: var(--text-dim);
}
.op-name {
  flex: 1;
  min-width: 0;
  color: var(--text);
}
.op-status {
  font-size: 9px;
  color: var(--text-faint);
  flex-shrink: 0;
}
.op-step.running .op-status,
.op-step.starting .op-status,
.op-step.waiting .op-status {
  color: var(--accent);
}
.op-step.failed .op-status {
  color: var(--danger);
}
.op-msg {
  max-width: 130px;
  font-size: 9px;
  color: var(--text-faint);
  flex-shrink: 0;
}
.op-error {
  display: flex;
  align-items: flex-start;
  gap: 5px;
  padding: 7px 10px;
  border-top: 1px solid var(--line-faint);
  font-size: 10px;
  color: var(--danger);
  line-height: 1.5;
  word-break: break-all;
}
</style>
