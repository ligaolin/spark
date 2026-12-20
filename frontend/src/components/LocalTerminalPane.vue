<template>
  <div class="local-term-pane" @contextmenu.prevent="onContextMenu" @keydown.capture="onTermKeydown">
    <div ref="termRef" class="term-container" />
    <div v-if="tab.status === 'starting'" class="term-overlay">
      <el-icon class="is-loading" :size="28"><Loading /></el-icon>
      <span>正在启动本地终端…</span>
    </div>
    <div v-else-if="tab.status === 'error'" class="term-overlay">
      <el-icon :size="28" color="#f56c6c"><CircleCloseFilled /></el-icon>
      <span>启动失败：{{ tab.error }}</span>
      <el-button size="small" type="primary" @click="create">重试</el-button>
      <el-button size="small" @click="closeTab">关闭</el-button>
    </div>
    <div v-else-if="tab.status === 'closed'" class="term-overlay">
      <el-icon :size="28" color="#e6a23c"><WarningFilled /></el-icon>
      <span>本地终端已退出（退出码 {{ tab.exitCode }}）</span>
      <span v-if="tab.error" class="term-err">{{ tab.error }}</span>
      <el-button size="small" type="primary" @click="create">重新打开</el-button>
      <el-button size="small" @click="closeTab">关闭</el-button>
    </div>

    <ContextMenu v-model="ctxVisible" :x="ctxX" :y="ctxY" :items="ctxItems" @pick="onCtxPick" />
  </div>
</template>

<script setup lang="ts">
import { computed, nextTick, onActivated, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { Terminal } from '@xterm/xterm'
import { FitAddon } from '@xterm/addon-fit'
import { WebLinksAddon } from '@xterm/addon-web-links'
import { Unicode11Addon } from '@xterm/addon-unicode11'
import '@xterm/xterm/css/xterm.css'
import { DEFAULT_TERMINAL_FONT_FAMILY, resolveTerminalTheme } from '../utils/terminalAppearance'
import { linkOpenMode, openInAppWindow, openInSystemBrowser } from '../utils/openLink'
import { Clipboard } from '@wailsio/runtime'
import { ElMessage } from 'element-plus'
import { LocalTerminalService, LocalService } from '../utils/wails'
import { localTerminalHub } from '../utils/terminalBus'
import { useLocalTerminalStore, type LocalTerminalTab } from '../stores/localTerminal'
import { useSettingsStore } from '../stores/settings'
import ContextMenu from './ContextMenu.vue'
import type { CtxItem } from './ContextMenu.vue'
import { eventToCombo } from '../stores/shortcuts'
import {
  Loading,
  CircleCloseFilled,
  WarningFilled,
  CopyDocument,
  Document,
  Select,
  Delete,
  Download,
} from '@element-plus/icons-vue'

const props = defineProps<{ tab: LocalTerminalTab }>()

const store = useLocalTerminalStore()
const settings = useSettingsStore()
const termRef = ref<HTMLElement>()
const isActiveTab = computed(() => store.activeKey === props.tab.key)

const ctxVisible = ref(false)
const ctxX = ref(0)
const ctxY = ref(0)
const ctxItems = ref<(CtxItem | 'divider')[]>([])

function hasSelection(): boolean {
  return !!term && term.getSelection().length > 0
}

function onContextMenu(e: MouseEvent) {
  ctxX.value = e.clientX
  ctxY.value = e.clientY
  ctxItems.value = [
    { key: 'copy', label: '复制', icon: CopyDocument, hint: 'Ctrl+C / Ctrl+Shift+C', disabled: !hasSelection() },
    { key: 'paste', label: '粘贴', icon: Document, hint: 'Ctrl+V / Ctrl+Shift+V' },
    { key: 'select-all', label: '全选', icon: Select },
    'divider',
    { key: 'export', label: '导出输出…', icon: Download },
    { key: 'clear', label: '清屏', icon: Delete },
  ]
  ctxVisible.value = false
  requestAnimationFrame(() => {
    ctxVisible.value = true
  })
}

// Ctrl+C 有选中文本时复制，无选中时照常发送中断信号（^C）；Ctrl+V 粘贴。
// capture 阶段拦截，避免 xterm 先处理 Ctrl+C 导致有选中时也发出中断。
function onTermKeydown(e: KeyboardEvent) {
  const combo = eventToCombo(e)
  if (combo === 'ctrl+c') {
    if (!hasSelection()) return
    e.preventDefault()
    e.stopPropagation()
    void doCopy()
  } else if (combo === 'ctrl+v') {
    e.preventDefault()
    e.stopPropagation()
    void doPaste()
  } else if (combo === 'ctrl+shift+c' || combo === 'ctrl+insert') {
    e.preventDefault()
    e.stopPropagation()
    void doCopy()
  } else if (combo === 'ctrl+shift+v' || combo === 'shift+insert') {
    e.preventDefault()
    e.stopPropagation()
    void doPaste()
  }
}

async function doCopy() {
  if (!term) return
  const sel = term.getSelection()
  if (!sel) return
  try {
    await Clipboard.SetText(sel)
  } catch (err: any) {
    ElMessage.error(`复制失败：${err?.message || err}`)
  }
}

async function doPaste() {
  if (!term) return
  try {
    const text = await Clipboard.Text()
    if (text) term.paste(text)
  } catch (err: any) {
    ElMessage.error(`读取剪贴板失败：${err?.message || err}`)
  }
}

async function onCtxPick(item: CtxItem) {
  if (!term) return
  switch (item.key) {
    case 'copy': {
      const sel = term.getSelection()
      if (!sel) return
      try {
        await Clipboard.SetText(sel)
      } catch (e: any) {
        ElMessage.error(`复制失败：${e?.message || e}`)
      }
      break
    }
    case 'paste': {
      try {
        const text = await Clipboard.Text()
        if (text) term.paste(text)
      } catch (e: any) {
        ElMessage.error(`读取剪贴板失败：${e?.message || e}`)
      }
      break
    }
    case 'select-all':
      term.selectAll()
      break
    case 'export':
      await exportOutput()
      break
    case 'clear':
      term.clear()
      break
  }
}

// 读取 xterm 缓冲区全部内容（含回滚），去掉尾部空行
function bufferText(): string {
  if (!term) return ''
  const buf = term.buffer.active
  const lines: string[] = []
  for (let i = 0; i < buf.length; i++) {
    const line = buf.getLine(i)
    lines.push(line ? line.translateToString(true) : '')
  }
  while (lines.length && lines[lines.length - 1] === '') lines.pop()
  return lines.join('\n') + '\n'
}

async function exportOutput() {
  if (!term) return
  const text = bufferText()
  if (!text.trim()) {
    ElMessage.warning('当前终端没有可导出的内容')
    return
  }
  const stamp = new Date()
    .toISOString()
    .replace(/[-:T]/g, '')
    .slice(0, 14)
  let path = ''
  try {
    path = await LocalService.PickSaveFile(`local-terminal-${stamp}.log`)
  } catch (e: any) {
    ElMessage.error(`打开保存对话框失败：${e?.message || e}`)
    return
  }
  if (!path) return
  try {
    await LocalService.WriteFile(path, text)
    ElMessage.success(`已导出到 ${path}`)
  } catch (e: any) {
    ElMessage.error(`导出失败：${e?.message || e}`)
  }
}

let term: Terminal | null = null
let fitAddon: FitAddon | null = null
let observer: ResizeObserver | null = null
let resizeTimer: ReturnType<typeof setTimeout> | null = null
let unbindSession: (() => void) | null = null
let offOrphan: (() => void) | null = null
let createSeq = 0
// Create 返回前（会话 id 尚未知）后端已产生的输出/退出事件：按 sessionId 暂存，
// 拿到 id 后立即回放，避免本地 shell 首屏提示符丢失或退出卡在 starting。
let creating = false
let earlyOutput = new Map<string, string[]>()
let earlyExit = new Map<string, { code: number; error?: string }>()

function clearEarly() {
  earlyOutput = new Map()
  earlyExit = new Map()
}

// 按 sessionId 订阅集中分发中心（只绑定一次全局事件，不再每个标签过滤全部输出）
function bindSession(id: string) {
  unbindSession?.()
  const offData = localTerminalHub.onData(id, (data) => {
    if (props.tab.sessionId === id) term?.write(data)
  })
  const offExit = localTerminalHub.onExit(id, (code, error) => {
    if (props.tab.sessionId !== id) return
    store.markClosed(props.tab.key, code, error)
  })
  unbindSession = () => {
    offData()
    offExit()
    unbindSession = null
  }
}

async function create() {
  if (!term || !fitAddon) return
  const seq = ++createSeq
  creating = true
  clearEarly()
  store.markStarting(props.tab.key)
  term.clear()
  if (termRef.value && termRef.value.clientWidth > 0 && termRef.value.clientHeight > 0) {
    fitAddon.fit()
  }
  try {
    const id = await LocalTerminalService.Create(props.tab.shell, props.tab.cwd || '', term.rows, term.cols)
    if (seq !== createSeq) {
      // 已被取消/重建：清掉后端刚建的会话避免泄漏
      LocalTerminalService.Disconnect(id).catch(() => undefined)
      return
    }
    creating = false
    store.markRunning(props.tab.key, id)
    const pendingOut = earlyOutput.get(id)
    const pendingExit = earlyExit.get(id)
    clearEarly()
    bindSession(id)
    if (pendingOut && term) {
      for (const data of pendingOut) term.write(data)
    }
    if (pendingExit) {
      store.markClosed(props.tab.key, pendingExit.code, pendingExit.error)
    }
  } catch (e: any) {
    if (seq !== createSeq) return
    creating = false
    clearEarly()
    store.markError(props.tab.key, e?.message || String(e))
  }
}

function closeTab() {
  store.removeTab(props.tab.key)
}

function xtermTheme() {
  return resolveTerminalTheme(settings.theme, settings.terminalColorTheme)
}

onMounted(async () => {
  term = new Terminal({
    cursorBlink: true,
    fontSize: settings.terminalFontSize,
    fontFamily: settings.terminalFontFamily || DEFAULT_TERMINAL_FONT_FAMILY,
    lineHeight: settings.terminalLineHeight,
    cursorStyle: settings.terminalCursorStyle,
    theme: xtermTheme(),
    scrollback: settings.terminalScrollback,
  })
  fitAddon = new FitAddon()
  term.loadAddon(fitAddon)
  term.loadAddon(new WebLinksAddon((_event, uri) => {
    if (linkOpenMode() === 'window') openInAppWindow(uri)
    else openInSystemBrowser(uri)
  }))
  try {
    const unicode11 = new Unicode11Addon()
    term.loadAddon(unicode11)
    term.unicode.activeVersion = '11'
  } catch {
    // 不支持时回退默认 Unicode 版本
  }
  term.open(termRef.value!)
  // 使用默认渲染器，避免 WebGL 在部分 WebView2 / 显卡环境下黑屏或销毁时卡死
  if (termRef.value!.clientWidth > 0 && termRef.value!.clientHeight > 0) fitAddon.fit()

  term.onData((data) => {
    const id = props.tab.sessionId
    if (id) {
      LocalTerminalService.Write(id, data).catch(() => undefined)
    }
  })

  // 创建中拿到 id 之前的事件按 sessionId 暂存，拿到 id 后回放（本地终端
  // 的 id 由后端生成，无法像 SSH 终端那样预分配）；正常会话直接按 id 订阅。
  offOrphan = localTerminalHub.onOrphan(
    (sid, data) => {
      if (!creating || !sid) return
      const list = earlyOutput.get(sid) || []
      list.push(data)
      earlyOutput.set(sid, list)
    },
    (sid, code, error) => {
      if (!creating || !sid) return
      earlyExit.set(sid, { code, error })
    },
  )

  observer = new ResizeObserver(() => {
    if (!term || !fitAddon) return
    // 隐藏标签（v-show）容器尺寸为 0，跳过后等可见时再 fit/resize
    const el = termRef.value
    if (!el || el.clientWidth === 0 || el.clientHeight === 0) return
    const oldRows = term.rows
    const oldCols = term.cols
    try {
      fitAddon.fit()
    } catch {
      return
    }
    if (term.rows !== oldRows || term.cols !== oldCols) {
      if (resizeTimer !== null) clearTimeout(resizeTimer)
      resizeTimer = setTimeout(() => {
        resizeTimer = null
        if (!term) return
        const id = props.tab.sessionId
        if (id) {
          LocalTerminalService.Resize(id, term.rows, term.cols).catch(() => undefined)
        }
      }, 120)
    }
  })
  observer.observe(termRef.value!)

  if (props.tab.status === 'starting') {
    await create()
  } else if (props.tab.sessionId) {
    bindSession(props.tab.sessionId)
  }
})

// 多标签常驻挂载后，切到本标签时补一次 fit 并把焦点还给终端
watch(isActiveTab, (active) => {
  if (!active || !term || !fitAddon) return
  nextTick(() => {
    if (!term || !fitAddon) return
    const el = termRef.value
    if (!el || el.clientWidth === 0 || el.clientHeight === 0) return
    try {
      fitAddon.fit()
    } catch {
      return
    }
    term.focus()
    const id = props.tab.sessionId
    if (id) {
      LocalTerminalService.Resize(id, term.rows, term.cols).catch(() => undefined)
    }
  })
})

// KeepAlive 缓存恢复时重新 fit
onActivated(() => {
  if (!term || !fitAddon || !termRef.value) return
  nextTick(() => {
    const el = termRef.value
    if (!el || el.clientWidth === 0 || el.clientHeight === 0) return
    fitAddon!.fit()
    const id = props.tab.sessionId
    if (id) {
      LocalTerminalService.Resize(id, term!.rows, term!.cols).catch(() => undefined)
    }
  })
})

watch(
  () => settings.terminalFontSize,
  (size) => {
    if (term) {
      term.options.fontSize = size
      fitAddon?.fit()
    }
  },
)

watch(
  () => [settings.theme, settings.terminalColorTheme],
  () => {
    if (term) {
      term.options.theme = xtermTheme()
      term.refresh(0, term.rows - 1)
    }
  },
)

const applyAppearanceOptions = () => {
  if (!term) return
  term.options.fontFamily = settings.terminalFontFamily || DEFAULT_TERMINAL_FONT_FAMILY
  term.options.lineHeight = settings.terminalLineHeight
  term.options.cursorStyle = settings.terminalCursorStyle
  try {
    fitAddon?.fit()
  } catch {
    // 容器不可见/尺寸为 0 时忽略
  }
}
watch(() => settings.terminalFontFamily, applyAppearanceOptions)
watch(() => settings.terminalLineHeight, applyAppearanceOptions)
watch(() => settings.terminalCursorStyle, applyAppearanceOptions)
watch(
  () => settings.terminalScrollback,
  (n) => {
    if (term) term.options.scrollback = n
  },
)

onBeforeUnmount(() => {
  createSeq++
  creating = false
  clearEarly()
  observer?.disconnect()
  if (resizeTimer !== null) {
    clearTimeout(resizeTimer)
    resizeTimer = null
  }
  unbindSession?.()
  offOrphan?.()
  try {
    term?.dispose()
  } catch {
    // 忽略销毁异常，保证关闭标签流程不中断
  }
  term = null
})
</script>

<style scoped>
.local-term-pane {
  position: relative;
  width: 100%;
  height: 100%;
  background: var(--term-bg);
}

.term-container {
  width: 100%;
  height: 100%;
  padding: 6px 0 6px 8px;
}

.term-container :deep(.xterm) {
  height: 100%;
}

.term-overlay {
  position: absolute;
  inset: 0;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 14px;
  background: var(--overlay-bg);
  color: var(--text-secondary);
  font-size: 13px;
  z-index: 10;
}

.term-err {
  max-width: 80%;
  font-size: 12px;
  color: #f56c6c;
  text-align: center;
  word-break: break-all;
}
</style>