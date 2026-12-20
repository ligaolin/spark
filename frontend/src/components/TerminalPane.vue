<template>
    <div class="terminal-pane" @contextmenu.prevent="onContextMenu" @keydown.capture="onTermKeydown">
        <div class="term-main">
            <div ref="termRef" class="term-container" />
            <div v-if="searchVisible" class="term-search" @mousedown.stop>
                <input ref="searchInputRef" v-model="searchText" class="term-search-input" placeholder="查找（Enter 下一个，Shift+Enter 上一个，Esc 关闭）"
                    @input="onSearchInput" @keydown.enter.exact.prevent="findNext" @keydown.shift.enter.prevent="findPrev"
                    @keydown.esc.prevent="closeSearch" />
                <span class="term-search-count">{{ searchCountText }}</span>
                <button class="term-search-btn" title="上一个" @click="findPrev">↑</button>
                <button class="term-search-btn" title="下一个" @click="findNext">↓</button>
                <button class="term-search-btn" title="关闭" @click="closeSearch">✕</button>
            </div>
            <div v-if="tab.status === 'connecting'" class="term-overlay">
                <el-icon class="is-loading" :size="28">
                    <Loading />
                </el-icon>
                <span v-if="tab.reconnectAttempt">连接已断开，正在自动重连（第 {{ tab.reconnectAttempt }} 次）…</span>
                <span v-else>正在连接 {{ tab.opts.username }}@{{ tab.opts.host }}:{{ tab.opts.port || 22 }} ...</span>
            </div>
            <div v-else-if="tab.status === 'error'" class="term-overlay">
                <el-icon :size="28" color="#f56c6c">
                    <CircleCloseFilled />
                </el-icon>
                <span>连接失败：{{ tab.error }}</span>
                <el-button size="small" type="primary" @click="reconnect">重试</el-button>
                <el-button size="small" @click="closeTab">关闭</el-button>
            </div>
            <div v-else-if="tab.status === 'closed'" class="term-overlay">
                <el-icon :size="28" color="#e6a23c">
                    <WarningFilled />
                </el-icon>
                <span>会话已结束（退出码 {{ tab.exitCode }}）</span>
                <span v-if="tab.error" class="term-err">{{ tab.error }}</span>
                <el-button size="small" type="primary" @click="reconnect">重新连接</el-button>
                <el-button size="small" @click="closeTab">关闭</el-button>
            </div>
        </div>

        <div class="term-statusbar">
            <template v-if="allIps.length">
                <div v-for="ip in allIps" :key="ip">
                    <span class="sb-ip mono" :title="ip">{{ ip }}</span>
                    <el-icon class="sb-copy" title="复制" @click="copyIp(ip)" size="14">
                        <CopyDocument />
                    </el-icon>
                </div>
            </template>
            <span v-else class="sb-ip dim">—</span>
        </div>

        <ContextMenu v-model="ctxVisible" :x="ctxX" :y="ctxY" :items="ctxItems" @pick="onCtxPick" />
    </div>
</template>

<script setup lang="ts">
import { computed, onActivated, onBeforeUnmount, onMounted, ref, watch, nextTick } from 'vue'
import { Terminal } from '@xterm/xterm'
import { FitAddon } from '@xterm/addon-fit'
import { SearchAddon } from '@xterm/addon-search'
import { WebLinksAddon } from '@xterm/addon-web-links'
import { Unicode11Addon } from '@xterm/addon-unicode11'
import '@xterm/xterm/css/xterm.css'
import { DEFAULT_TERMINAL_FONT_FAMILY, resolveTerminalTheme } from '../utils/terminalAppearance'
import { linkOpenMode, openInAppWindow, openInSystemBrowser } from '../utils/openLink'
import { Clipboard } from '@wailsio/runtime'
import { ElMessage, ElMessageBox } from 'element-plus'
import { TerminalService, LocalService } from '../utils/wails'
import { terminalHub } from '../utils/terminalBus'
import { useTerminalStore, type TerminalTab } from '../stores/terminal'
import { useSettingsStore } from '../stores/settings'
import { resolveHostKeyIssue } from '../utils/hostkey'
import ContextMenu from './ContextMenu.vue'
import type { CtxItem } from './ContextMenu.vue'
import { eventToCombo, comboKey, useShortcutsStore } from '../stores/shortcuts'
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

const props = defineProps<{ tab: TerminalTab }>()

const store = useTerminalStore()
const settings = useSettingsStore()
const shortcuts = useShortcutsStore()

// 读取可配置的终端快捷键（与 eventToCombo 同格式的小写组合）
function keyOf(id: string): string {
    const item = shortcuts.items.find((i) => i.id === id)
    return comboKey(item?.key || item?.defaultKey || '')
}

function keyLabel(id: string): string {
    const item = shortcuts.items.find((i) => i.id === id)
    return item?.key || item?.defaultKey || ''
}
const termRef = ref<HTMLElement>()
const sessionIdRef = ref('')
// 可见 = 主窗格活动标签，或分屏窗格标签；任一窗格变为可见时都需 fit / 聚焦
const isActiveTab = computed(() => store.activeKey === props.tab.key || store.splitKey === props.tab.key)

// 底部状态栏 IP：连接地址 + 服务器网卡上的全部 IPv4（去重合并）
const backendIps = ref<string[]>([])
const allIps = computed(() => {
    const host = props.tab.opts?.host?.trim() ?? ''
    const ips = backendIps.value.filter((ip) => ip !== host)
    return host ? [host, ...ips] : ips
})

// 终端右键菜单状态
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
        { key: 'copy', label: '复制', icon: CopyDocument, hint: `${keyLabel('terminal.copy-or-interrupt')} / ${keyLabel('terminal.copy')}`, disabled: !hasSelection() },
        { key: 'paste', label: '粘贴', icon: Document, hint: `${keyLabel('terminal.paste')} / ${keyLabel('terminal.paste-quick')}` },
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

// 终端键盘快捷键全部由「设置 → 快捷键」配置（shortcut.terminal.*）：
// 默认 Ctrl+C 有选中文本时复制、无选中时照常发送中断信号（^C）；Ctrl+V 粘贴；
// Ctrl+F 搜索；Ctrl+Shift+C/V 复制/粘贴；Ctrl+Shift+F 全屏程序内也可搜索。
// 用 capture 阶段拦截，避免 xterm 先处理 Ctrl+C 导致有选中时也发出中断。
function onTermKeydown(e: KeyboardEvent) {
    // 只跳过终端内搜索框：xterm 的键盘输入落在自带的隐藏 textarea 上，
    // 不能按 TEXTAREA 一刀切排除，否则终端里的 Ctrl+C/Ctrl+V/Ctrl+F 全部失效
    const target = e.target as HTMLElement | null
    if (target?.closest?.('.term-search')) return
    const combo = eventToCombo(e)
    if (!combo) return
    // 全屏 TUI 程序（vim / less / tmux 等）运行时，其绑定的「快速」组合键
    // （默认 Ctrl+F、Ctrl+V）透传给程序自己；此时用带 Shift 的备用绑定。
    const altScreen = term?.buffer.active.type === 'alternate'
    const searchKey = keyOf('terminal.search')
    const searchAnyKey = keyOf('terminal.search-any')
    if (combo === searchKey || combo === searchAnyKey) {
        if (combo === searchKey && combo !== searchAnyKey && altScreen) return
        e.preventDefault()
        e.stopPropagation()
        openSearch()
        return
    }
    const copyInterruptKey = keyOf('terminal.copy-or-interrupt')
    if (combo === copyInterruptKey) {
        if (!hasSelection()) return
        e.preventDefault()
        e.stopPropagation()
        void doCopy()
        return
    }
    const pasteQuickKey = keyOf('terminal.paste-quick')
    if (combo === pasteQuickKey) {
        if (altScreen) return
        e.preventDefault()
        e.stopPropagation()
        void doPaste()
        return
    }
    if (combo === keyOf('terminal.copy') || combo === 'ctrl+insert') {
        e.preventDefault()
        e.stopPropagation()
        void doCopy()
    } else if (combo === keyOf('terminal.paste') || combo === 'shift+insert') {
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

// 粘贴文本：多行内容按设置先弹确认，避免误粘贴直接执行多条命令
async function pasteText(text: string) {
    if (!term || !text) return
    if (settings.terminalPasteConfirm) {
        const lines = text.replace(/\r?\n$/, '').split(/\r?\n/).length
        if (lines > 1) {
            try {
                await ElMessageBox.confirm(
                    `剪贴板包含 ${lines} 行内容，粘贴到终端后可能会被直接执行。确定要粘贴吗？`,
                    '多行粘贴确认',
                    { type: 'warning', confirmButtonText: '粘贴', cancelButtonText: '取消' },
                )
            } catch {
                return
            }
        }
    }
    term.paste(text)
}

async function doPaste() {
    if (!term) return
    try {
        const text = await Clipboard.Text()
        if (text) {
            await pasteText(text)
        }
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
                if (text) {
                    await pasteText(text)
                }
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

// 读取 xterm 缓冲区全部可见内容（含回滚），去掉尾部空行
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
    const host = props.tab.opts?.host || 'local'
    const stamp = new Date()
        .toISOString()
        .replace(/[-:T]/g, '')
        .slice(0, 14)
    let path = ''
    try {
        path = await LocalService.PickSaveFile(`terminal-${host}-${stamp}.log`)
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
let searchAddon: SearchAddon | null = null
let observer: ResizeObserver | null = null

// 终端内搜索（Ctrl+F）：高亮全部匹配并逐个跳转
const searchVisible = ref(false)
const searchText = ref('')
const searchInputRef = ref<HTMLInputElement>()
const searchResultCount = ref(-1)
const searchResultIndex = ref(-1)
const searchCountText = computed(() => {
    if (!searchText.value) return ''
    if (searchResultCount.value < 0) return '…'
    if (searchResultCount.value === 0) return '无匹配'
    return `${searchResultIndex.value + 1}/${searchResultCount.value}`
})

const SEARCH_DECORATIONS = {
    matchBackground: '#FFD54F',
    matchBorder: '#FFD54F',
    matchOverviewRuler: '#FFD54F',
    activeMatchBackground: '#FF8F00',
    activeMatchBorder: '#FF8F00',
    activeMatchColorOverviewRuler: '#FF8F00',
}

function openSearch() {
    searchVisible.value = true
    nextTick(() => {
        searchInputRef.value?.focus()
        searchInputRef.value?.select()
        if (searchText.value) findNext()
    })
}

function closeSearch() {
    searchVisible.value = false
    searchAddon?.clearDecorations()
    searchResultCount.value = -1
    searchResultIndex.value = -1
    term?.focus()
}

function findNext() {
    if (!searchAddon || !searchText.value) return
    searchAddon.findNext(searchText.value, {
        incremental: true,
        decorations: SEARCH_DECORATIONS,
    })
}

function findPrev() {
    if (!searchAddon || !searchText.value) return
    searchAddon.findPrevious(searchText.value, { decorations: SEARCH_DECORATIONS })
}

function onSearchInput() {
    if (!searchAddon) return
    if (!searchText.value) {
        searchAddon.clearDecorations()
        searchResultCount.value = -1
        searchResultIndex.value = -1
        return
    }
    findNext()
}
let resizeTimer: ReturnType<typeof setTimeout> | null = null
let unbindSession: (() => void) | null = null

let connectSeq = 0
let alive = true
const MAX_AUTO_RECONNECT = 5
let autoAttempts = 0
let reconnectTimer: ReturnType<typeof setTimeout> | null = null

function clearReconnectTimer() {
    if (reconnectTimer !== null) {
        clearTimeout(reconnectTimer)
        reconnectTimer = null
    }
}

// 后台标签（不可见）的输出先缓存，切回可见时一次性写入 xterm，
// 避免隐藏的 xterm 持续解析/渲染消耗 CPU。超过上限时丢弃最早的数据。
let pendingOutput: string[] = []
let pendingBytes = 0
const MAX_PENDING_OUTPUT = 2 * 1024 * 1024

function flushPendingOutput() {
    if (!term || pendingOutput.length === 0) return
    const data = pendingOutput.join('')
    pendingOutput = []
    pendingBytes = 0
    term.write(data)
}

function writeOutput(data: string) {
    if (!term) return
    if (isActiveTab.value) {
        if (pendingOutput.length) flushPendingOutput()
        term.write(data)
        return
    }
    pendingOutput.push(data)
    pendingBytes += data.length
    while (pendingBytes > MAX_PENDING_OUTPUT && pendingOutput.length > 1) {
        pendingBytes -= pendingOutput[0].length
        pendingOutput.shift()
    }
}

watch(isActiveTab, (v) => {
    if (v) flushPendingOutput()
})

// 按 sessionId 直接订阅事件（集中分发中心只绑定一次全局事件，不再每个
// 标签各自过滤全部输出；重连 / 切换会话时靠 unbind 清理旧监听）。
function bindSessionEvents(sid: string) {
    unbindSession?.()
    pendingOutput = []
    pendingBytes = 0
    const offData = terminalHub.onData(sid, (data) => {
        if (sessionIdRef.value === sid) writeOutput(data)
    })
    const offExit = terminalHub.onExit(sid, (code, error, unexpected) => {
        if (sessionIdRef.value !== sid) return
        sessionIdRef.value = ''
        // 网络中断 / 保活超时等异常断开：按设置自动重连（主动关闭 / exit 不重连）
        if (
            unexpected &&
            !props.tab.closing &&
            settings.terminalAutoReconnect &&
            autoAttempts < MAX_AUTO_RECONNECT
        ) {
            scheduleReconnect()
            return
        }
        autoAttempts = 0
        store.markClosed(props.tab.key, code, error)
    })
    unbindSession = () => {
        offData()
        offExit()
        unbindSession = null
    }
}

// 安排下一次自动重连（退避 1s/2s/4s/8s/8s），期间遮罩显示第几次尝试
function scheduleReconnect() {
    if (!alive || props.tab.closing || !settings.terminalAutoReconnect) return
    if (autoAttempts >= MAX_AUTO_RECONNECT) {
        store.markError(props.tab.key, '连接已断开，自动重连失败（已达最大重试次数）')
        return
    }
    autoAttempts++
    store.markReconnecting(props.tab.key, autoAttempts)
    clearReconnectTimer()
    const delay = Math.min(8000, 1000 * 2 ** (autoAttempts - 1))
    reconnectTimer = setTimeout(() => {
        reconnectTimer = null
        if (!alive || props.tab.closing) return
        void connect(0, true, true)
    }, delay)
}

async function connect(hostKeyRetry = 0, restoreCwd = false, auto = false) {
    if (!term || !fitAddon) return
    clearReconnectTimer()
    // 先分配 sessionId 再发起连接：后端建连后立刻产生的 MOTD / 提示符输出
    // 和“立即退出”的 exit 事件都按它过滤，否则会在 Connect 返回前被丢弃。
    const sid = `sess-${Date.now().toString(36)}-${++connectSeq}`
    sessionIdRef.value = sid
    bindSessionEvents(sid)
    backendIps.value = []
    store.markConnecting(props.tab.key)
    term.clear()
    fitAddon.fit()
    const opts: any = {
        ...props.tab.opts,
        rows: term.rows,
        cols: term.cols,
        sessionId: sid,
        // 重连时让后端把 shell cd 回上次已知的工作目录
        ...(restoreCwd ? { restoreCwd: true } : {}),
    }
    try {
        const id = await TerminalService.Connect(opts)
        // 连接完成前标签已被关闭 / 组件已卸载：立即断开后端会话，避免连接泄漏
        if (!alive || props.tab.closing) {
            if (sessionIdRef.value === sid) sessionIdRef.value = ''
            TerminalService.Disconnect(id).catch(() => undefined)
            return
        }
        // 会话可能在 RPC 返回前就已退出（exit 事件已处理并清空 sessionIdRef）
        if (sessionIdRef.value !== sid) {
            TerminalService.Disconnect(id).catch(() => undefined)
            return
        }
        autoAttempts = 0
        store.markConnected(props.tab.key, id)
        void loadIpStatus()
    } catch (e: any) {
        if (sessionIdRef.value === sid) sessionIdRef.value = ''
        // 主机密钥未信任 / 不匹配：询问用户后保存密钥并重试一次
        if (hostKeyRetry === 0) {
            const accepted = await resolveHostKeyIssue(e, opts)
            if (accepted) {
                if (!alive || props.tab.closing) return
                await connect(1, restoreCwd, auto)
                return
            }
        }
        if (props.tab.closing || !alive) return
        if (auto && settings.terminalAutoReconnect && autoAttempts < MAX_AUTO_RECONNECT) {
            scheduleReconnect()
            return
        }
        autoAttempts = 0
        if (props.tab.status !== 'closed') {
            store.markError(props.tab.key, e?.message || String(e))
        }
    }
}

async function reconnect() {
    autoAttempts = 0
    clearReconnectTimer()
    await connect(0, true, false)
}

function closeTab() {
    store.removeTab(props.tab.key)
}

// 拉取公网 / 内网 IP（用于底部状态栏）
async function loadIpStatus() {
    const id = sessionIdRef.value
    if (!id) return
    try {
        const st = await TerminalService.IpStatus(id)
        backendIps.value = st?.ips || []
    } catch {
        // 静默：状态栏仍展示连接地址
    }
}

async function copyIp(ip: string) {
    if (!ip) return
    try {
        await Clipboard.SetText(ip)
        ElMessage.success(`已复制 ${ip}`)
    } catch (e: any) {
        ElMessage.error(`复制失败：${e?.message || e}`)
    }
}

// xterm 主题色：支持跟随应用明暗主题，或选择内置配色预设
function xtermTheme() {
    return resolveTerminalTheme(settings.theme, settings.terminalColorTheme)
}

function applyAppearanceOptions() {
    if (!term) return
    term.options.fontFamily = settings.terminalFontFamily || DEFAULT_TERMINAL_FONT_FAMILY
    term.options.lineHeight = settings.terminalLineHeight
    term.options.cursorStyle = settings.terminalCursorStyle
    try {
        fitAddon?.fit()
    } catch {
        // 容器暂时不可见/尺寸为 0 时忽略
    }
    const id = sessionIdRef.value
    if (id) {
        TerminalService.Resize(id, term.rows, term.cols).catch(() => undefined)
    }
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
    searchAddon = new SearchAddon()
    term.loadAddon(searchAddon)
    searchAddon.onDidChangeResults((e) => {
        searchResultCount.value = e.resultCount
        searchResultIndex.value = e.resultIndex
    })
    // 链接识别：http(s) 链接可直接点击（按「链接打开方式」交给系统浏览器或应用窗口）
    term.loadAddon(new WebLinksAddon((_event, uri) => {
        if (linkOpenMode() === 'window') openInAppWindow(uri)
        else openInSystemBrowser(uri)
    }))
    // Unicode 11 宽度计算：中文/emoji 等宽字符对齐更准确
    try {
        const unicode11 = new Unicode11Addon()
        term.loadAddon(unicode11)
        term.unicode.activeVersion = '11'
    } catch {
        // 不支持时回退默认 Unicode 版本
    }
    term.open(termRef.value!)
    // 使用默认渲染器：WebGL 渲染在部分 WebView2 / 显卡环境下会出现黑屏、
    // 关闭标签时释放上下文卡死等问题，稳定性优先。
    // 隐藏（分屏/后台标签 v-show=false）时容器尺寸为 0，先不 fit，等可见时再自动调整
    if (termRef.value!.clientWidth > 0 && termRef.value!.clientHeight > 0) fitAddon.fit()

    // 用户输入 -> 后端
    term.onData((data) => {
        // 同步输入：把当前窗格的按键广播给所有已连接标签（含自己）
        if (store.broadcastInput) {
            for (const t of store.tabs) {
                if (t.status === 'connected' && t.sessionId) {
                    TerminalService.Write(t.sessionId, data).catch(() => undefined)
                }
            }
            return
        }
        const id = sessionIdRef.value
        if (id) {
            TerminalService.Write(id, data).catch(() => undefined)
        }
    })

    // 记录当前选中文本，供 AI 面板「引用选中文本」使用
    term.onSelectionChange(() => {
        store.setSelection(props.tab.key, term?.getSelection() ?? '')
    })

    // 容器尺寸变化 -> fit + 通知后端 resize（防抖 120ms，避免拖拽时高频 RPC）
    observer = new ResizeObserver(() => {
        if (!term || !fitAddon) return
        // 标签被 v-show 隐藏时容器尺寸为 0：此时 fit 会把 PTY 压成极小尺寸，
        // 使后台运行的全屏程序（vim/top）重绘错乱，等重新可见后再同步尺寸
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
                const id = sessionIdRef.value
                if (id) {
                    TerminalService.Resize(id, term.rows, term.cols).catch(() => undefined)
                }
            }, 120)
        }
    })
    observer.observe(termRef.value!)

    if (props.tab.status === 'connecting') {
        await connect(0, false, false)
    } else if (props.tab.sessionId) {
        sessionIdRef.value = props.tab.sessionId
        bindSessionEvents(props.tab.sessionId)
        await loadIpStatus()
    }
})

// 多个标签页用 v-show 常驻挂载（保留各自回滚缓冲），切到本标签时补一次 fit 并把焦点还给终端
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
        if (store.activeKey === props.tab.key) term.focus()
        const id = sessionIdRef.value
        if (id) {
            TerminalService.Resize(id, term.rows, term.cols).catch(() => undefined)
        }
    })
})

// KeepAlive 缓存恢复时：DOM 重新插入文档，xterm 的关联元素已回到文档中，
// 触发 fit 确保终端尺寸匹配当前容器
onActivated(() => {
    if (!term || !fitAddon || !termRef.value) return
    nextTick(() => {
        const el = termRef.value
        if (!el || el.clientWidth === 0 || el.clientHeight === 0) return
        fitAddon!.fit()
        const id = sessionIdRef.value
        if (id) {
            TerminalService.Resize(id, term!.rows, term!.cols).catch(() => undefined)
        }
    })
})

// 设置里调整终端字号后即时生效
watch(
    () => settings.terminalFontSize,
    (size) => {
        if (term) {
            term.options.fontSize = size
            fitAddon?.fit()
            const id = sessionIdRef.value
            if (id) {
                TerminalService.Resize(id, term.rows, term.cols).catch(() => undefined)
            }
        }
    },
)

// 明暗主题 / 终端配色预设切换后即时刷新 xterm 配色
watch(
    () => [settings.theme, settings.terminalColorTheme],
    () => {
        if (term) {
            term.options.theme = xtermTheme()
            term.refresh(0, term.rows - 1)
        }
    },
)

// 字体 / 行高 / 光标样式 / 回滚行数设置变更后即时生效
watch(
    () => settings.terminalFontFamily,
    () => applyAppearanceOptions(),
)
watch(
    () => settings.terminalLineHeight,
    () => applyAppearanceOptions(),
)
watch(
    () => settings.terminalCursorStyle,
    () => applyAppearanceOptions(),
)
watch(
    () => settings.terminalScrollback,
    (n) => {
        if (term) term.options.scrollback = n
    },
)

onBeforeUnmount(() => {
    alive = false
    clearReconnectTimer()
    observer?.disconnect()
    if (resizeTimer !== null) {
        clearTimeout(resizeTimer)
        resizeTimer = null
    }
    // 兜底：组件卸载时若仍持有会话（如连接中/重连中关闭标签），确保后端会话被释放
    if (sessionIdRef.value) {
        TerminalService.Disconnect(sessionIdRef.value).catch(() => undefined)
        sessionIdRef.value = ''
    }
    unbindSession?.()
    searchAddon = null
    try {
        term?.dispose()
    } catch {
        // 忽略销毁异常，保证关闭标签流程不中断
    }
    term = null
})
</script>

<style scoped>
.terminal-pane {
    position: relative;
    width: 100%;
    height: 100%;
    background: var(--term-bg);
    display: flex;
    flex-direction: column;
}

.term-main {
    flex: 1;
    min-height: 0;
    position: relative;
}

.term-container {
    width: 100%;
    height: 100%;
    padding: 6px 0 6px 8px;
}

.term-container :deep(.xterm) {
    height: 100%;
}

.term-statusbar {
    flex-shrink: 0;
    display: flex;
    align-items: center;
    gap: 12px;
    padding: 6px 10px 8px;
    border-top: 1px solid var(--border-color);
    background: var(--panel-bg);
    font-size: 12px;
    color: var(--text-secondary);
    overflow-x: auto;
    white-space: nowrap;
}

.term-statusbar>div {
    display: flex;
    align-items: center;
    gap: 4px;
}

.sb-ip {
    color: var(--text-primary);
}

.sb-ip.dim {
    color: var(--text-muted);
}

.sb-copy {
    cursor: pointer;
    color: var(--text-secondary);
    border-radius: 3px;
    padding: 1px;
    flex-shrink: 0;
}

.sb-copy:hover {
    color: var(--active-text);
    background: var(--tab-hover-2);
}

.term-search {
    position: absolute;
    top: 8px;
    right: 18px;
    z-index: 20;
    display: flex;
    align-items: center;
    gap: 4px;
    padding: 4px 6px;
    border: 1px solid var(--border-color);
    border-radius: 6px;
    background: var(--panel-bg);
    box-shadow: 0 4px 12px rgba(0, 0, 0, 0.18);
}

.term-search-input {
    width: 200px;
    height: 24px;
    padding: 0 6px;
    border: 1px solid var(--border-color);
    border-radius: 4px;
    outline: none;
    background: var(--input-bg, transparent);
    color: var(--text-primary);
    font-size: 12px;
}

.term-search-input:focus {
    border-color: var(--accent, #4f8cff);
}

.term-search-count {
    min-width: 42px;
    text-align: center;
    font-size: 11.5px;
    color: var(--text-secondary);
    white-space: nowrap;
}

.term-search-btn {
    width: 22px;
    height: 22px;
    padding: 0;
    border: none;
    border-radius: 4px;
    background: transparent;
    color: var(--text-secondary);
    cursor: pointer;
    font-size: 12px;
    line-height: 1;
}

.term-search-btn:hover {
    background: var(--tab-hover);
    color: var(--text-primary);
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