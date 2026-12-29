<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { Terminal } from '@xterm/xterm'
import { FitAddon } from '@xterm/addon-fit'
import Icon from './Icon.vue'
import { eventsOff, eventsOn } from '../api'
import { confirmDialog } from '../dialog'
import { copyToClipboard } from '../clipboard'
import { b64ToBytes, bytesToB64 } from '../b64'
import {
  clearShellHistory,
  closeShellSession,
  fetchShellBuffer,
  openShellSession,
  resizeShellSession,
  restartShellSession,
  selectedCommand,
  selectedWorkspace,
  shellDirPath,
  store,
  switchShellDir,
  toggleShellFavorite,
  writeShellRaw,
} from '../store'
import type { ShellDirChoice } from '../store'
import type { ShellOutEvent } from '../types'

const container = ref<HTMLDivElement>()
const wrapEl = ref<HTMLDivElement>()
let term: Terminal | null = null
let fit: FitAddon | null = null
let resizeObs: ResizeObserver | null = null

const cmd = () => selectedCommand()
const ws = () => selectedWorkspace()

const busy = ref(false)
const drawerOpen = ref(false)

const session = computed(() => (store.selectedCommandId ? store.shellSessions[store.selectedCommandId] : undefined))
const dirChoice = computed<ShellDirChoice>(() => store.shellDirs[store.selectedCommandId] ?? 'module')
const dirPath = computed(() => {
  const c = cmd()
  return c ? shellDirPath(c, ws(), dirChoice.value) : ''
})
const historyDesc = computed(() => [...store.shellHistory].reverse())
const favDesc = computed(() => [...store.shellFavorites].reverse())
const favSet = computed(() => new Set(store.shellFavorites))

const shellLabels: Record<string, string> = { powershell: 'PowerShell', pwsh: 'pwsh', cmd: 'CMD' }
const shellLabel = computed(() => {
  const s = session.value
  if (!s) return '未连接'
  const k = s.shell.toLowerCase()
  return shellLabels[k] ?? s.shell.charAt(0).toUpperCase() + s.shell.slice(1)
})

// —— 挂载期实时输出缓冲（与回放快照去重） ——
let attachSeq = 0
/** 正在挂载的 attach 序号（0 = 无）。旧挂载被新挂载取代时也必须收尾，
 *  否则卡在「挂起」会让所有 shell:out 事件永久滞留 pendingOut，表现为输出不显示 */
let attachingSeq = 0
const pendingOut: { commandId: string; dataB64: string }[] = []

// —— 右键菜单 ——
const ctxMenu = ref<{ x: number; y: number } | null>(null)
const ctxHasSel = ref(false)
let ctxEl: HTMLElement | null = null

const encoder = new TextEncoder()

// —— 输入就绪门控 ——
// sidecar 拉起后 PSReadLine/readline 初始化需要数百毫秒，期间的按键回显会错位
// （首条指令跑到顶部）。先缓冲按键，等 shell 首轮输出静默（或超时兑底）后一并放行。
let ptyReady = false
let pendingInput = ''
let readyTimer: number | null = null
let forceReadyTimer: number | null = null
const READY_QUIET_MS = 400
const READY_MAX_MS = 3000

function markShellActivity(): void {
  if (ptyReady) return
  if (readyTimer !== null) window.clearTimeout(readyTimer)
  readyTimer = window.setTimeout(flushPendingInput, READY_QUIET_MS)
}

function flushPendingInput(): void {
  if (ptyReady) return
  ptyReady = true
  if (readyTimer !== null) {
    window.clearTimeout(readyTimer)
    readyTimer = null
  }
  if (forceReadyTimer !== null) {
    window.clearTimeout(forceReadyTimer)
    forceReadyTimer = null
  }
  const id = store.selectedCommandId
  if (!id || !session.value || !pendingInput) return
  const data = pendingInput
  pendingInput = ''
  void writeShellRaw(id, bytesToB64(encoder.encode(data)))
}

function resetInputGate(): void {
  ptyReady = false
  pendingInput = ''
  if (readyTimer !== null) {
    window.clearTimeout(readyTimer)
    readyTimer = null
  }
  if (forceReadyTimer !== null) {
    window.clearTimeout(forceReadyTimer)
    forceReadyTimer = null
  }
}

/** 向远端 shell 透传按键流（原始字节 base64）：
 *  行编辑/回显/补全/历史/Ctrl+C 中断全部由远端 shell 原生处理（PTY 驱动）；
 *  shell 未就绪时先缓冲（见输入就绪门控） */
function sendRaw(data: string): void {
  const id = store.selectedCommandId
  if (!id || !session.value) return
  if (!ptyReady) {
    pendingInput += data
    return
  }
  void writeShellRaw(id, bytesToB64(encoder.encode(data)))
}

function isFav(line: string): boolean {
  return favSet.value.has(line.replace(/\s+$/, ''))
}

// —— 复制 / 粘贴 / 右键菜单 ——
function onContextMenu(e: MouseEvent): void {
  e.preventDefault()
  ctxHasSel.value = !!term?.getSelection()
  const x = Math.max(4, Math.min(e.clientX, window.innerWidth - 170))
  const y = Math.max(4, Math.min(e.clientY, window.innerHeight - 130))
  ctxMenu.value = { x, y }
}

function closeCtxMenu(refocus = true): void {
  if (ctxMenu.value === null) return
  ctxMenu.value = null
  if (refocus) term?.focus()
}

function ctxSelectAll(): void {
  term?.selectAll()
  closeCtxMenu()
}

function ctxCopy(): void {
  const sel = term?.getSelection()
  if (sel) void copyToClipboard(sel)
  closeCtxMenu()
}

function ctxPaste(): void {
  void doPaste()
}

/** 粘贴：内容原样透传给远端 shell（多行粘贴行为由 shell 侧处理） */
async function doPaste(): Promise<void> {
  closeCtxMenu()
  let text = ''
  try {
    text = await navigator.clipboard.readText()
  } catch {
    return
  }
  if (!text) return
  term?.focus()
  sendRaw(text)
}

// —— 终端初始化 ——

function setup(): void {
  disposeTerm()
  if (!container.value) return
  term = new Terminal({
    theme: {
      background: '#0a0e1a',
      foreground: '#c9d1d9',
      cursor: '#38f2c8',
      cursorAccent: '#0a0e1a',
      selectionBackground: 'rgba(56,242,200,0.25)',
      black: '#0a0e1a',
      red: '#ff2d78',
      green: '#38f2c8',
      yellow: '#ffb02d',
      blue: '#5b8cff',
      magenta: '#ff2d78',
      cyan: '#38f2c8',
      white: '#c9d1d9',
      brightBlack: '#7d8ba3',
      brightWhite: '#eef3f7',
    },
    fontFamily: "'JetBrains Mono', 'Cascadia Code', Consolas, 'Courier New', monospace",
    fontSize: 12.5,
    lineHeight: 1.45,
    cursorBlink: true,
    cursorStyle: 'bar',
    scrollback: 5000,
  })
  fit = new FitAddon()
  term.loadAddon(fit)
  term.open(container.value)
  fit.fit()
  // 按键流透传：远端 shell 负责行编辑、回显、Tab 补全、↑/↓ 历史
  term.onData((d) => sendRaw(d))
  // 终端尺寸变化同步到伪终端（子进程经 SIGWINCH / ResizePseudoConsole 感知）
  term.onResize(({ cols, rows }) => {
    const id = store.selectedCommandId
    if (id && store.shellSessions[id]) void resizeShellSession(id, cols, rows)
  })
  term.attachCustomKeyEventHandler((e) => {
    if (e.type !== 'keydown') return true
    // Esc：关闭右键菜单
    if (e.key === 'Escape' && ctxMenu.value) {
      closeCtxMenu()
      return false
    }
    // Ctrl+C（含 Ctrl+Shift+C）：有选中文本 → 复制并清除选区，不作为 ^C 输入
    // （与 Windows Terminal 约定一致）；无选中 → 原样透传，由 PTY 行规程产生 SIGINT
    if (e.ctrlKey && !e.altKey && (e.key === 'c' || e.key === 'C')) {
      const sel = term?.getSelection()
      if (sel) {
        void copyToClipboard(sel)
        term?.clearSelection()
        return false
      }
    }
    // Ctrl+V / Ctrl+Shift+V / Shift+Insert：粘贴。
    // xterm 会把 Ctrl+V 拦截为插入控制符并取消浏览器默认粘贴，必须在此拦截并自行读剪贴板
    if (
      (e.ctrlKey && !e.altKey && (e.key === 'v' || e.key === 'V')) ||
      (e.shiftKey && e.key === 'Insert')
    ) {
      void doPaste()
      return false
    }
    return true
  })
  ctxEl = container.value.parentElement ?? container.value
  ctxEl.addEventListener('contextmenu', onContextMenu)
  resizeObs = new ResizeObserver(() => {
    try {
      fit?.fit()
    } catch {
      /* ignore */
    }
  })
  resizeObs.observe(container.value)
}

function disposeTerm(): void {
  resetInputGate()
  resizeObs?.disconnect()
  resizeObs = null
  ctxEl?.removeEventListener('contextmenu', onContextMenu)
  ctxEl = null
  ctxMenu.value = null
  term?.dispose()
  fit?.dispose()
  term = null
  fit = null
}

// —— 挂载 / 回放 ——

function bytesEndsWith(buf: Uint8Array, tail: Uint8Array): boolean {
  if (tail.length === 0 || tail.length > buf.length) return false
  for (let i = 0; i < tail.length; i += 1) {
    if (buf[buf.length - tail.length + i] !== tail[i]) return false
  }
  return true
}

async function attach(): Promise<void> {
  const seq = ++attachSeq
  const id = store.selectedCommandId
  const t = term
  if (!t) return
  t.reset()
  resetInputGate()
  if (!id || !store.shellSessions[id]) return
  attachingSeq = seq
  try {
    const b64 = await fetchShellBuffer(id)
    if (seq !== attachSeq || store.selectedCommandId !== id) return
    const buf = b64ToBytes(b64)
    t.write(buf)
    // 回放期间到达的实时输出：仅补写当前指令的块，且与快照尾部比对去重
    let seen = buf
    for (const p of pendingOut.splice(0)) {
      if (p.commandId !== id || !p.dataB64) continue
      const chunk = b64ToBytes(p.dataB64)
      if (bytesEndsWith(seen, chunk)) {
        seen = seen.subarray(0, seen.length - chunk.length)
        continue
      }
      t.write(chunk)
    }
    // 输入就绪门控：新会话等首轮输出静默后放行按键；旧会话（5 秒前已启动）直接放行
    if (Date.now() - (store.shellSessions[id]?.startedAt ?? 0) > 5000) {
      flushPendingInput()
    } else {
      markShellActivity()
      if (forceReadyTimer === null) {
        forceReadyTimer = window.setTimeout(flushPendingInput, READY_MAX_MS)
      }
    }
  } finally {
    // 只要「挂起」标记仍是自己的序号就清掉（含被新 attach 取代后返回的旧挂载），
    // 避免事件永久滞留 pendingOut
    if (attachingSeq === seq) attachingSeq = 0
  }
}

function onShellOut(ev: ShellOutEvent): void {
  if (ev.commandId !== store.selectedCommandId) return
  markShellActivity()
  if (attachingSeq !== 0) {
    pendingOut.push({ commandId: ev.commandId, dataB64: ev.dataB64 })
    return
  }
  term?.write(b64ToBytes(ev.dataB64))
}

// —— 抽屉操作 ——

/** 回填指令：原样写入 shell（不带回车），由用户确认后回车执行 */
function fillInput(text: string): void {
  if (!session.value) return
  term?.focus()
  sendRaw(text)
}

/** 立即执行一条指令（整行 + 回车） */
async function submitLine(text: string): Promise<void> {
  if (!session.value) return
  term?.focus()
  sendRaw(`${text}\r`)
}

async function onClearHistory(): Promise<void> {
  if (store.shellHistory.length === 0) return
  const ok = await confirmDialog({
    title: '清空历史指令',
    message: `将清除当前工作区全部 ${store.shellHistory.length} 条历史指令记录（收藏不受影响）。`,
    confirmText: '清空',
  })
  if (ok) await clearShellHistory()
}

// —— 会话操作 ——
async function onOpen(): Promise<void> {
  const c = cmd()
  if (!c || busy.value) return
  busy.value = true
  const cols = term?.cols ?? 80
  const rows = term?.rows ?? 24
  await openShellSession(c.id, dirPath.value, cols, rows)
  busy.value = false
  term?.focus()
}

async function onClose(): Promise<void> {
  const c = cmd()
  if (!c || busy.value) return
  busy.value = true
  await closeShellSession(c.id)
  busy.value = false
}

async function onRestart(): Promise<void> {
  const c = cmd()
  if (!c || busy.value) return
  busy.value = true
  await restartShellSession(c.id)
  busy.value = false
  term?.focus()
}

async function onDirChange(e: Event): Promise<void> {
  const c = cmd()
  if (!c) return
  const choice = (e.target as HTMLSelectElement).value as ShellDirChoice
  store.shellDirs[c.id] = choice
  if (session.value) await switchShellDir(c.id, shellDirPath(c, ws(), choice))
}

watch(
  () => store.selectedCommandId,
  () => {
    void attach()
  },
)

// 会话开启 / 重启（session.id 变化）后重新挂载回放
watch(
  () => session.value?.id,
  (id) => {
    if (id) void attach()
  },
)

// 面板外入口（Git 管理按钮等）请求回显并执行指令
watch(
  () => store.pendingEcho,
  (pe) => {
    if (!pe) return
    const target = pe.commandId
    store.pendingEcho = null
    if (target !== store.selectedCommandId || !session.value) return
    void submitLine(pe.line)
  },
)

// 侧边栏/详情页入口请求打开终端：等面板完成首次 fit 后以真实尺寸拉起会话
//（避免 80x24 先建后改尺寸导致的首轮渲染错位）
watch(
  () => store.pendingShellOpen,
  (id) => {
    if (!id || id !== store.selectedCommandId) return
    store.pendingShellOpen = null
    void nextTick().then(async () => {
      await new Promise((r) => requestAnimationFrame(r))
      try {
        fit?.fit()
      } catch {
        /* ignore */
      }
      if (!session.value) await onOpen()
    })
  },
)

onMounted(() => {
  setup()
  eventsOn('shell:out', onShellOut)
  if (store.selectedCommandId && store.shellSessions[store.selectedCommandId]) {
    void attach()
  }
})

onBeforeUnmount(() => {
  eventsOff('shell:out')
  disposeTerm()
})
</script>

<template>
  <div class="shell-panel panel panel-accent">
    <div class="shell-head">
      <div class="shell-head-row">
        <span class="section-title">
          <Icon name="terminal" :size="12" /> 交互终端
        </span>
        <span class="badge" :class="{ run: !!session }">{{ shellLabel }}</span>
        <span v-if="session" class="shell-cwd mono ellipsis" :title="session.dir">{{ session.dir }}</span>
        <div class="grow"></div>
        <select v-if="cmd()" class="dir-select mono" :value="dirChoice" title="会话工作目录" @change="onDirChange">
          <option value="module">模块目录</option>
          <option value="main">main 目录</option>
          <option value="root">工作区根目录</option>
        </select>
        <template v-if="session">
          <button
            class="btn btn-ghost btn-sm"
            title="中断并重开会话（会话内状态将丢失）"
            :disabled="busy"
            @click="onRestart"
          >
            <Icon name="restart" :size="12" />重启
          </button>
          <button class="btn btn-ghost btn-sm" title="关闭会话并终止 Shell 进程树" :disabled="busy" @click="onClose">
            <Icon name="stop" :size="12" />关闭
          </button>
        </template>
        <button
          v-else
          class="btn btn-primary btn-sm"
          :disabled="!cmd() || busy"
          title="在所选目录打开交互 Shell"
          @click="onOpen"
        >
          <Icon name="play" :size="12" />打开会话
        </button>
        <button class="btn btn-ghost btn-sm" :class="{ on: drawerOpen }" title="收藏与历史列表" @click="drawerOpen = !drawerOpen">
          <Icon name="history" :size="12" />历史
        </button>
      </div>
    </div>

    <div ref="wrapEl" class="shell-host-wrap">
      <div ref="container" class="shell-host"></div>

      <!-- 未选模块 -->
      <div v-if="!cmd()" class="shell-empty">
        <div class="glyph"><Icon name="terminal" :size="28" /></div>
        <p class="empty-desc">先在左侧选择一个启动模块</p>
      </div>
      <!-- 未开会话 -->
      <div v-else-if="!session" class="shell-empty">
        <div class="glyph"><Icon name="terminal" :size="28" /></div>
        <p class="empty-title">交互终端</p>
        <p class="empty-desc">在下方目录打开一个常驻 Shell 会话，可执行任意命令</p>
        <div class="empty-dir mono" :title="dirPath">{{ dirPath }}</div>
        <button class="btn btn-primary" :disabled="busy" @click="onOpen">
          <Icon name="play" :size="12" />打开会话
        </button>
      </div>

      <!-- 收藏 / 历史抽屉 -->
      <div v-if="drawerOpen" class="cmd-drawer">
        <div class="drawer-head">
          <span class="section-title">收藏 / 历史</span>
          <div class="grow"></div>
          <button class="sbtn" title="收起" @click="drawerOpen = false"><Icon name="kill" :size="10" /></button>
        </div>
        <div class="drawer-body">
          <section>
            <div class="drawer-cap">
              <Icon name="star" :size="11" /> 收藏
              <span class="mono cnt">{{ store.shellFavorites.length }}</span>
            </div>
            <div v-if="favDesc.length === 0" class="drawer-empty">
              暂无收藏：输入指令后在抽屉外用收藏按钮添加，或点历史条目的星标
            </div>
            <div v-for="f in favDesc" :key="'f:' + f" class="drawer-item">
              <span class="di-cmd mono ellipsis" :title="f" @click="fillInput(f)">{{ f }}</span>
              <button class="di-act" title="立即执行" @click="submitLine(f)"><Icon name="play" :size="11" /></button>
              <button class="di-act faved" title="取消收藏" @click="toggleShellFavorite(f, false)">
                <Icon name="star" :size="11" />
              </button>
            </div>
          </section>
          <section>
            <div class="drawer-cap">
              <Icon name="history" :size="11" /> 历史
              <span class="mono cnt">{{ store.shellHistory.length }}</span>
              <span class="grow"></span>
              <button class="sbtn" title="清空历史" @click="onClearHistory"><Icon name="trash" :size="11" /></button>
            </div>
            <div v-if="historyDesc.length === 0" class="drawer-empty">暂无历史指令（PTY 模式下终端内输入不再入历史）</div>
            <div v-for="h in historyDesc" :key="'h:' + h" class="drawer-item">
              <span class="di-cmd mono ellipsis" :title="h" @click="fillInput(h)">{{ h }}</span>
              <button class="di-act" title="立即执行" @click="submitLine(h)"><Icon name="play" :size="11" /></button>
              <button
                class="di-act"
                :class="{ faved: favSet.has(h) }"
                :title="favSet.has(h) ? '取消收藏' : '收藏'"
                @click="toggleShellFavorite(h, !favSet.has(h))"
              >
                <Icon name="star" :size="11" />
              </button>
            </div>
          </section>
        </div>
        <p class="drawer-hint">按键与补全由远端 shell 原生处理（↑/↓ 历史、Tab 补全、Ctrl+C 中断均可用）；条目点击回填输入行，▶ 立即执行；Ctrl+C 有选中复制、无选中中断；Ctrl+V 粘贴；右键菜单：全选 / 复制 / 粘贴。</p>
      </div>

      <!-- 右键菜单：全选 / 复制 / 粘贴 -->
      <template v-if="ctxMenu">
        <div class="ctx-mask" @pointerdown.stop.prevent="closeCtxMenu()" @contextmenu.prevent.stop="closeCtxMenu()"></div>
        <div class="ctx-menu" :style="{ left: ctxMenu.x + 'px', top: ctxMenu.y + 'px' }">
          <button class="ctx-item" :disabled="!session" @click="ctxSelectAll">
            <Icon name="list" :size="13" />全选
          </button>
          <button class="ctx-item" :disabled="!session || !ctxHasSel" @click="ctxCopy">
            <Icon name="copy" :size="13" />复制
          </button>
          <button class="ctx-item" :disabled="!session" @click="ctxPaste">
            <Icon name="clipboard" :size="13" />粘贴
          </button>
        </div>
      </template>
    </div>
  </div>
</template>

<style scoped>
.shell-panel {
  flex: 1;
  display: flex;
  flex-direction: column;
  overflow: hidden;
  background: var(--bg-deep);
}
.shell-head {
  display: flex;
  flex-direction: column;
  border-bottom: 1px solid var(--line-faint);
  flex-shrink: 0;
}
.shell-head-row {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 8px 12px;
}
.grow {
  flex: 1;
}
.shell-cwd {
  font-size: 10.5px;
  color: var(--text-faint);
  max-width: 280px;
}
.btn.on {
  color: var(--accent);
  border-color: var(--line);
  background: var(--accent-soft);
}
.dir-select {
  height: 24px;
  padding: 0 4px;
  background: var(--bg-deep);
  border: 1px solid var(--line-faint);
  border-radius: var(--radius-sm);
  color: var(--text-dim);
  font-size: 10.5px;
  outline: none;
  cursor: pointer;
}
.dir-select:focus {
  border-color: var(--accent);
}
.shell-host-wrap {
  flex: 1;
  position: relative;
  padding: 8px 4px 4px 12px;
  overflow: hidden;
}
.shell-host {
  height: 100%;
}
.shell-host :deep(.xterm) {
  height: 100%;
}
.shell-empty {
  position: absolute;
  inset: 0;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 10px;
  background: var(--bg-deep);
  z-index: 5;
  padding: 20px;
}
.glyph {
  color: var(--accent);
  opacity: 0.75;
}
.empty-title {
  font-size: 13px;
  font-weight: 600;
  color: var(--text);
  letter-spacing: 0.08em;
}
.empty-desc {
  font-size: 11px;
  color: var(--text-faint);
}
.empty-dir {
  max-width: 70%;
  font-size: 10.5px;
  color: var(--accent);
  background: var(--accent-soft);
  border: 1px solid var(--line-faint);
  border-radius: var(--radius-sm);
  padding: 5px 12px;
}

/* —— 收藏 / 历史抽屉 —— */
.cmd-drawer {
  position: absolute;
  top: 8px;
  right: 8px;
  bottom: 8px;
  width: 300px;
  display: flex;
  flex-direction: column;
  background: var(--bg-deep);
  border: 1px solid var(--line);
  border-radius: var(--radius-sm);
  box-shadow: 0 8px 32px rgba(0, 0, 0, 0.5);
  overflow: hidden;
  z-index: 10;
}
.drawer-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 8px 10px;
  border-bottom: 1px solid var(--line-faint);
  flex-shrink: 0;
}
.drawer-body {
  flex: 1;
  overflow-y: auto;
  padding: 6px 10px;
}
.drawer-cap {
  display: flex;
  align-items: center;
  gap: 6px;
  margin: 6px 0;
  font-family: var(--mono);
  font-size: 10px;
  letter-spacing: 0.12em;
  text-transform: uppercase;
  color: var(--text-faint);
}
.drawer-cap .cnt {
  font-size: 9px;
  letter-spacing: 0;
}
.drawer-empty {
  font-size: 10.5px;
  color: var(--text-faint);
  padding: 2px 2px 10px;
  line-height: 1.5;
}
.drawer-item {
  display: flex;
  align-items: center;
  gap: 4px;
  padding: 2px 4px;
  border-radius: 3px;
  margin-bottom: 2px;
}
.drawer-item:hover {
  background: var(--surface-2);
}
.di-cmd {
  flex: 1;
  min-width: 0;
  font-size: 11px;
  color: var(--text-dim);
  cursor: pointer;
  text-align: left;
}
.di-cmd:hover {
  color: var(--accent);
}
.di-act {
  width: 20px;
  height: 20px;
  display: flex;
  align-items: center;
  justify-content: center;
  background: transparent;
  border: none;
  border-radius: 3px;
  color: var(--text-faint);
  cursor: pointer;
  flex-shrink: 0;
  transition: all 0.12s;
}
.di-act:hover {
  color: var(--accent);
  background: var(--surface-3);
}
.di-act.faved {
  color: var(--warn);
}
.di-act.faved :deep(svg) {
  fill: currentColor;
}
.drawer-hint {
  font-size: 10px;
  color: var(--text-faint);
  line-height: 1.5;
  padding: 8px 10px;
  border-top: 1px solid var(--line-faint);
  flex-shrink: 0;
  margin: 0;
}
.sbtn {
  width: 20px;
  height: 20px;
  display: flex;
  align-items: center;
  justify-content: center;
  background: transparent;
  border: none;
  border-radius: 3px;
  color: var(--text-faint);
  cursor: pointer;
}
.sbtn:hover {
  color: var(--accent);
  background: var(--surface-3);
}

/* —— 右键菜单 —— */
.ctx-mask {
  position: fixed;
  inset: 0;
  z-index: 90;
}
.ctx-menu {
  position: fixed;
  z-index: 95;
  min-width: 150px;
  padding: 4px;
  display: flex;
  flex-direction: column;
  background: var(--surface);
  border: 1px solid var(--line);
  border-radius: var(--radius-sm);
  box-shadow: 0 8px 24px rgba(0, 0, 0, 0.55);
}
.ctx-item {
  display: flex;
  align-items: center;
  gap: 8px;
  height: 28px;
  padding: 0 10px;
  border: none;
  background: transparent;
  border-radius: 3px;
  color: var(--text-dim);
  font-size: 12px;
  cursor: pointer;
  text-align: left;
}
.ctx-item:hover:not(:disabled) {
  background: var(--surface-3);
  color: var(--accent);
}
.ctx-item:disabled {
  opacity: 0.4;
  cursor: not-allowed;
}
</style>
