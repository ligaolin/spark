<template>
    <div class="terminal-view">
        <div v-if="store.tabs.length === 0" class="empty-state">
            <el-icon :size="44" color="var(--border-strong)">
                <Monitor />
            </el-icon>
            <p>还没有 SSH 会话</p>
            <el-button type="primary" @click="openDialog">新建 SSH 会话</el-button>
        </div>

        <template v-else>
            <div class="tab-container-container">
                <div class="tab-bar">
                    <div v-for="tab in store.tabs" :key="tab.key" class="tab" draggable="true"
                        :class="{ active: tab.key === store.activeKey, dragging: dragKey === tab.key, 'drag-over': dragOverKey === tab.key && dragKey !== tab.key }"
                        @click="store.setActive(tab.key)" @auxclick="onMiddleClick(tab.key, $event)"
                        @contextmenu.prevent="onTabContext($event, tab)"
                        @dragstart="onTabDragStart($event, tab.key)" @dragover.prevent="onTabDragOver($event, tab.key)"
                        @drop.prevent="onTabDrop(tab.key)" @dragend="onTabDragEnd">
                        <span class="tab-dot" :class="tab.status"></span>
                        <span class="tab-title" :title="`${tab.title}（双击重命名）`" @dblclick.stop="renameTab(tab)">{{ tab.title }}</span>
                        <el-icon class="tab-close" @click.stop="store.removeTab(tab.key)">
                            <Close />
                        </el-icon>
                    </div>
                    <div class="tab-add" title="新建会话" @click="openDialog">
                        <el-icon>
                            <Plus />
                        </el-icon>
                    </div>
                    <div class="tab-broadcast" :class="{ active: store.broadcastInput }"
                        :title="store.broadcastInput ? '同步输入已开启：输入会发送到所有已连接标签' : '同步输入：把当前输入广播到所有已连接标签'"
                        @click="store.toggleBroadcast()">
                        {{ store.broadcastInput ? '同步输入中' : '同步输入' }}
                    </div>
                    <div class="tab-broadcast" :class="{ disabled: !activeSessionId }"
                        title="为当前 SSH 会话安装 / 卸载 Shell 集成片段（默认不安装，可随时移除）"
                        @click="openShellIntegration">
                        Shell 集成
                    </div>
                </div>
                <div class="tab-add" :class="{ active: panelVisible }"
                    :title="panelVisible ? '收起信息面板' : '展开信息面板（文件 / 运维 / 命令 / AI）'"
                    @click="panelVisible = !panelVisible">
                    <el-icon>
                        <component :is="panelVisible ? Fold : Expand" />
                    </el-icon>
                </div>
            </div>

            <div class="terminal-body">
                <el-splitter layout="horizontal" class="term-splitter" :class="{ 'side-collapsed': !panelVisible }">
                    <el-splitter-panel :min="260">
                        <div class="term-wrap">
                            <div v-if="splitTab && splitPair" class="split-bar">
                                <span class="split-label" :class="{ active: splitPair.first.key === store.activeKey }"
                                    :title="splitPair.first.title" @click="store.setActive(splitPair.first.key)">
                                    {{ store.splitDir === 'row' ? '左' : '上' }}：{{ splitPair.first.title }}
                                </span>
                                <span class="split-sep">|</span>
                                <span class="split-label" :class="{ active: splitPair.second.key === store.activeKey }"
                                    :title="splitPair.second.title" @click="store.setActive(splitPair.second.key)">
                                    {{ store.splitDir === 'row' ? '右' : '下' }}：{{ splitPair.second.title }}
                                </span>
                                <span class="split-actions">
                                    <el-button size="small" text @click="store.setActive(splitTab.key)">切换焦点</el-button>
                                    <el-button size="small" text @click="store.closeSplit()">取消分屏</el-button>
                                </span>
                            </div>
                            <div class="term-area" :class="{ 'is-split': !!splitTab, column: !!splitTab && store.splitDir === 'column' }">
                                <TerminalPane v-for="tab in store.tabs" v-show="paneVisible(tab.key)" :key="tab.key"
                                    :tab="tab" @mousedown.capture="store.setActive(tab.key)" />
                            </div>
                        </div>
                    </el-splitter-panel>

                    <el-splitter-panel
                        :size="panelVisible ? panelSize : 0"
                        :min="panelVisible ? 260 : 0"
                        :max="panelMaxWidth"
                        @resize="onPanelResize"
                    >
                        <aside class="side-panel">
                            <div class="side-head">
                                <el-radio-group v-model="panelGroupModel" size="small">
                                    <el-radio-button value="files">文件</el-radio-button>
                                    <el-radio-button value="ops">运维</el-radio-button>
                                    <el-radio-button value="commands">命令</el-radio-button>
                                    <el-radio-button value="ai">AI</el-radio-button>
                                </el-radio-group>
                            </div>
                            <div v-if="panelGroup === 'ops'" class="side-subhead">
                                <el-radio-group v-model="panelTab" size="small">
                                    <el-radio-button value="info">信息</el-radio-button>
                                    <el-radio-button value="processes">进程</el-radio-button>
                                    <el-radio-button value="services">服务</el-radio-button>
                                    <el-radio-button value="docker">Docker</el-radio-button>
                                    <el-radio-button value="cron">定时</el-radio-button>
                                    <el-radio-button value="network">网络</el-radio-button>
                                    <el-radio-button value="tunnel">转发 / 代理</el-radio-button>
                                </el-radio-group>
                            </div>
                            <div class="side-body">
                                <SftpPanel v-show="panelTab === 'sftp'" :opts="activeTabOpts" :tab-key="store.activeKey"
                                    :fav-key="activeTabConnId" :active="panelVisible && panelTab === 'sftp'" />
                                <ServerInfoView v-show="panelTab === 'info'" :session-id="activeSessionId"
                                    :active="infoActive" />
                                <ProcessManagerView v-show="panelTab === 'processes'" :session-id="activeSessionId"
                                    :active="processActive" />
                                <ServiceManagerView v-show="panelTab === 'services'" :session-id="activeSessionId"
                                    :active="servicesActive" />
                                <DockerView v-show="panelTab === 'docker'" :session-id="activeSessionId"
                                    :active="dockerActive" />
                                <CronView v-show="panelTab === 'cron'" :session-id="activeSessionId"
                                    :active="cronActive" />
                                <CustomCommandsView v-show="panelTab === 'commands'" :session-id="activeSessionId" />
                                <NetworkView v-show="panelTab === 'network'" :session-id="activeSessionId"
                                    :active="networkActive" />
                                <TunnelView v-show="panelTab === 'tunnel'" :session-id="activeSessionId"
                                    :active="tunnelActive" />
                                <AiTerminalPanel v-show="panelTab === 'ai'" :session-id="activeSessionId" />
                            </div>
                        </aside>
                    </el-splitter-panel>
                </el-splitter>
            </div>
        </template>

        <ContextMenu v-model="tabCtxVisible" :x="tabCtxX" :y="tabCtxY" :items="tabCtxItems" @pick="onTabCtxPick" />
        <ConnectDialog v-model="dialogVisible" mode="connect" conn-type="ssh" @connect="onConnect" />
        <ShellIntegrationDialog v-model="shellIntegVisible" :session-id="activeSessionId" />
    </div>
</template>

<script setup lang="ts">
import { computed, onActivated, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { ElMessage } from 'element-plus'
import { Monitor, Close, Plus, Fold, Expand, CloseBold, DArrowRight, CircleClose, Right, Bottom, EditPen } from '@element-plus/icons-vue'
import { on as busOn } from '../utils/bus'
import { showInputDialog } from '../utils/dialog'
import ContextMenu from '../components/ContextMenu.vue'
import type { CtxItem } from '../components/ContextMenu.vue'
import TerminalPane from '../components/TerminalPane.vue'
import SftpPanel from '../components/SftpPanel.vue'
import ServerInfoView from '../components/ServerInfoView.vue'
import ProcessManagerView from '../components/ProcessManagerView.vue'
import ServiceManagerView from '../components/ServiceManagerView.vue'
import DockerView from '../components/DockerView.vue'
import CronView from '../components/CronView.vue'
import CustomCommandsView from '../components/CustomCommandsView.vue'
import NetworkView from '../components/NetworkView.vue'
import TunnelView from '../components/TunnelView.vue'
import AiTerminalPanel from '../components/AiTerminalPanel.vue'
import ConnectDialog from '../components/ConnectDialog.vue'
import ShellIntegrationDialog from '../components/ShellIntegrationDialog.vue'
import { useTerminalStore, type TerminalTab } from '../stores/terminal'
import { useConnectionsStore } from '../stores/connections'
import { useSettingsStore } from '../stores/settings'
import { ConnService, makeConnectOptions, makeSavedConnection } from '../utils/wails'
import type { ConnectOptions, SavedConnection } from '../utils/wails'

const store = useTerminalStore()
const connStore = useConnectionsStore()
const settings = useSettingsStore()
const dialogVisible = ref(false)
const shellIntegVisible = ref(false)

function openShellIntegration() {
    if (!activeSessionId.value) {
        ElMessage.warning('请先连接一个 SSH 会话')
        return
    }
    shellIntegVisible.value = true
}

// 标签页右键菜单
const tabCtxVisible = ref(false)
const tabCtxX = ref(0)
const tabCtxY = ref(0)
const tabCtxItems = ref<(CtxItem | 'divider')[]>([])
const tabCtxTab = ref<TerminalTab | null>(null)
const tabCtxIndex = ref(-1)

// 右侧信息面板：SFTP 文件为默认页（打开 SSH 终端即同时打开 SFTP）
const panelVisible = ref(true)
// 分屏第二窗格与当前可见标签
const splitTab = computed(() => store.tabs.find((t) => t.key === store.splitKey))
// 两个窗格按标签在 tabs 中的顺序排列（DOM 顺序决定左右/上下），与谁处于焦点无关
const splitPair = computed(() => {
    const a = store.activeTab
    const b = splitTab.value
    if (!a || !b) return null
    const ia = store.tabs.findIndex((t) => t.key === a.key)
    const ib = store.tabs.findIndex((t) => t.key === b.key)
    return ia <= ib ? { first: a, second: b } : { first: b, second: a }
})
function paneVisible(key: string): boolean {
    return key === store.activeKey || (!!splitTab.value && key === store.splitKey)
}
type PanelTab = 'sftp' | 'info' | 'processes' | 'services' | 'docker' | 'cron' | 'commands' | 'network' | 'tunnel' | 'ai'
const PANEL_TABS: PanelTab[] = ['sftp', 'info', 'processes', 'services', 'docker', 'cron', 'commands', 'network', 'tunnel', 'ai']
// 一级分类：文件（SFTP）/ 运维（信息、进程、服务、Docker、定时、网络、转发代理）/ 命令 / AI
type PanelGroup = 'files' | 'ops' | 'commands' | 'ai'
const OPS_TABS: PanelTab[] = ['info', 'processes', 'services', 'docker', 'cron', 'network', 'tunnel']
const OPS_TAB_KEY = 'spark:panelOpsTab'
const panelTab = ref<PanelTab>('sftp')

function readLastOpsTab(): PanelTab {
    const saved = localStorage.getItem(OPS_TAB_KEY) as PanelTab | null
    return saved && OPS_TABS.includes(saved) ? saved : 'info'
}
// 运维组内记住上次查看的子页，切回「运维」时恢复
const lastOpsTab = ref<PanelTab>(readLastOpsTab())
watch(panelTab, (tab) => {
    if (OPS_TABS.includes(tab)) {
        lastOpsTab.value = tab
        localStorage.setItem(OPS_TAB_KEY, tab)
    }
})

const panelGroup = computed<PanelGroup>(() => {
    if (panelTab.value === 'sftp') return 'files'
    if (panelTab.value === 'ai') return 'ai'
    if (panelTab.value === 'commands') return 'commands'
    return 'ops'
})
const panelGroupModel = computed<PanelGroup>({
    get: () => panelGroup.value,
    set: (group) => {
        if (group === 'files') panelTab.value = 'sftp'
        else if (group === 'commands') panelTab.value = 'commands'
        else if (group === 'ai') panelTab.value = 'ai'
        else panelTab.value = lastOpsTab.value
    },
})
const activeSessionId = computed(() => store.activeTab?.sessionId || '')
// SFTP 面板跟随当前活动标签的连接参数
const activeTabOpts = computed(() => store.activeTab?.opts ?? null)
// SFTP 面板的目录收藏按来源连接 id 区分（快速连接无 id → 不展示收藏入口）
const activeTabConnId = computed(() => store.activeTab?.connId ?? undefined)
// 服务器信息页激活时才会加载 / 刷新
const infoActive = computed(() => panelVisible.value && panelTab.value === 'info')
// 进程管理页激活时才会自动刷新
const processActive = computed(() => panelVisible.value && panelTab.value === 'processes')
// systemd 服务 / Docker 面板激活时才会自动刷新
const servicesActive = computed(() => panelVisible.value && panelTab.value === 'services')
const dockerActive = computed(() => panelVisible.value && panelTab.value === 'docker')
// 定时任务页激活时刷新
const cronActive = computed(() => panelVisible.value && panelTab.value === 'cron')
// 网络页激活时才会自动刷新 / 实时采样
const networkActive = computed(() => panelVisible.value && panelTab.value === 'network')
// 转发 / 代理页激活时才会轮询隧道列表
const tunnelActive = computed(() => panelVisible.value && panelTab.value === 'tunnel')

// 从连接管理页「打开」SSH 进入时，确保右侧面板展开并显示 SFTP 页
onActivated(() => {
    const raw = sessionStorage.getItem('spark:open-terminal-panel')
    if (!raw) return
    sessionStorage.removeItem('spark:open-terminal-panel')
    panelVisible.value = true
    panelTab.value = 'sftp'
})

// 全局快捷键触发的动作（由 App.vue 通过事件总线转发）
let offNew: (() => void) | null = null
let offClose: (() => void) | null = null
let offPanel: (() => void) | null = null
let offShowSftp: (() => void) | null = null
let offDockerExec: (() => void) | null = null

// Docker 面板「进入终端」：复用当前连接的参数新开一个标签，启动后自动执行 docker exec
function openDockerExecTab(payload?: { sessionId?: string; command?: string; title?: string }) {
    const sid = payload?.sessionId || ''
    const cmd = (payload?.command || '').trim()
    if (!cmd) return
    const src = store.tabs.find((t) => t.sessionId === sid) || store.activeTab
    if (!src) return
    // 复制原连接参数；清空会话 ID，让后端新建独立会话
    const opts: ConnectOptions = { ...src.opts, sessionId: '', initCommand: cmd, restoreCwd: false }
    store.addTab(opts, src.connId, payload?.title || src.title)
}

onMounted(() => {
    offNew = busOn('terminal:new', () => {
        if (store.tabs.length === 0) return // 无标签时页面引导已可见
        openDialog()
    })
    offClose = busOn('terminal:close-tab', () => {
        if (store.activeKey) store.removeTab(store.activeKey)
    })
    offPanel = busOn('terminal:toggle-panel', () => {
        panelVisible.value = !panelVisible.value
    })
    // 快捷键 / 其他页面请求打开 SFTP 面板
    offShowSftp = busOn('terminal:show-sftp', () => {
        panelVisible.value = true
        panelTab.value = 'sftp'
    })
    offDockerExec = busOn('terminal:docker-exec', openDockerExecTab)
    void restoreLayout()
})

onBeforeUnmount(() => {
    offNew?.()
    offClose?.()
    offPanel?.()
    offShowSftp?.()
    offDockerExec?.()
})

const panelSize = ref(Number(localStorage.getItem('spark:panelWidth')) || 420)
const panelMaxWidth = computed(() => (panelTab.value === 'ai' ? 1100 : 640))

watch(panelTab, () => {
    if (panelSize.value > panelMaxWidth.value) {
        panelSize.value = panelMaxWidth.value
    }
})

function onPanelResize(newSize: number) {
    localStorage.setItem('spark:panelWidth', String(Math.round(newSize)))
}

// ---------- 会话与布局持久化 ----------
// 只持久化来自「连接管理」的已保存连接的标签（按 connId 恢复），
// 不在 localStorage 里保存任何密码 / 私钥 / 代理密码等凭据。
const LAYOUT_KEY = 'spark:terminal-layout'

interface PersistedLayout {
    version: 1
    tabs: { connId: number; title: string }[]
    activeIndex: number
    splitIndex: number
    splitDir: 'row' | 'column'
    panelVisible: boolean
    panelTab: PanelTab
}

function connToOpts(conn: SavedConnection): ConnectOptions {
    return makeConnectOptions({
        host: conn.host,
        port: conn.port,
        username: conn.username,
        password: conn.password,
        useKey: conn.useKey,
        privateKey: conn.privateKey,
        passphrase: conn.passphrase,
        keyId: conn.keyId ?? 0,
        useAgent: !!conn.useAgent,
        agentSocket: conn.agentSocket || '',
        certificate: conn.certificate || '',
        forwardAgent: conn.forwardAgent,
        jumpId: conn.jumpId ?? 0,
        proxyType: conn.proxyType || '',
        proxyHost: conn.proxyHost || '',
        proxyPort: conn.proxyPort || 0,
        proxyUser: conn.proxyUser || '',
        proxyPass: conn.proxyPass || '',
        defaultDir: conn.defaultDir || '',
        tls: !!conn.tls,
    })
}

function hasUndecryptedCredential(conn: SavedConnection): boolean {
    return (
        conn.password.startsWith('enc:') ||
        conn.passphrase.startsWith('enc:') ||
        conn.privateKey.startsWith('enc:') ||
        (conn.proxyPass || '').startsWith('enc:')
    )
}

function saveLayout() {
    const tabs: { connId: number; title: string }[] = []
    const indexByKey = new Map<string, number>()
    for (const t of store.tabs) {
        if (!t.connId) continue
        indexByKey.set(t.key, tabs.length)
        tabs.push({ connId: t.connId, title: t.title })
    }
    if (tabs.length === 0) {
        localStorage.removeItem(LAYOUT_KEY)
        return
    }
    const snap: PersistedLayout = {
        version: 1,
        tabs,
        activeIndex: indexByKey.get(store.activeKey) ?? 0,
        splitIndex: store.splitKey && indexByKey.has(store.splitKey) ? indexByKey.get(store.splitKey)! : -1,
        splitDir: store.splitDir === 'column' ? 'column' : 'row',
        panelVisible: panelVisible.value,
        panelTab: panelTab.value,
    }
    localStorage.setItem(LAYOUT_KEY, JSON.stringify(snap))
}

let layoutRestored = false
async function restoreLayout() {
    if (layoutRestored) return
    layoutRestored = true
    if (store.tabs.length > 0) return
    // 设置可能尚未加载完成（App 与页面并行挂载），确保读到最新的开关值
    if (!settings.loaded) await settings.load()
    // 用户关闭了「启动时自动恢复布局」：不自动创建/连接上次的标签
    if (!settings.terminalRestoreLayout) return
    let snap: PersistedLayout | null = null
    try {
        const raw = localStorage.getItem(LAYOUT_KEY)
        if (raw) snap = JSON.parse(raw) as PersistedLayout
    } catch {
        snap = null
    }
    if (!snap || !Array.isArray(snap.tabs) || snap.tabs.length === 0) return

    const saved = await Promise.all(
        snap.tabs.map((t) => ConnService.Get(t.connId).catch(() => null)),
    )
    if (store.tabs.length > 0) return // 恢复期间用户已手动打开标签
    const keyByIndex = new Map<number, string>()
    let skipped = 0
    for (let i = 0; i < snap.tabs.length; i++) {
        const conn = saved[i]
        if (!conn || conn.type === 'ftp' || hasUndecryptedCredential(conn)) {
            skipped++
            continue
        }
        const tab = store.addTab(connToOpts(conn), conn.id ?? snap.tabs[i].connId, snap.tabs[i].title || conn.name)
        keyByIndex.set(i, tab.key)
    }
    if (keyByIndex.size === 0) {
        if (skipped > 0) ElMessage.warning('上次的会话未能自动恢复（连接已删除或凭据无法解密）')
        return
    }
    const activeKey = keyByIndex.get(snap.activeIndex) ?? keyByIndex.values().next().value
    if (activeKey) store.setActive(activeKey)
    if (snap.splitIndex >= 0) {
        const splitKey = keyByIndex.get(snap.splitIndex)
        if (splitKey && splitKey !== activeKey) {
            store.setSplitTab(splitKey, snap.splitDir === 'column' ? 'column' : 'row')
        }
    }
    panelVisible.value = snap.panelVisible !== false
    if (snap.panelTab && PANEL_TABS.includes(snap.panelTab)) {
        panelTab.value = snap.panelTab
    }
    if (skipped > 0) {
        ElMessage.warning(`有 ${skipped} 个会话未能自动恢复（连接已删除或凭据无法解密）`)
    }
}

watch(
    () => [
        store.tabs.map((t) => `${t.key}:${t.connId ?? ''}:${t.title}`).join('|'),
        store.activeKey,
        store.splitKey,
        store.splitDir,
        panelVisible.value,
        panelTab.value,
    ],
    saveLayout,
)

function openDialog() {
    dialogVisible.value = true
}

function onMiddleClick(key: string, e: MouseEvent) {
    if (e.button === 1) store.removeTab(key)
}

// ---------- 标签重命名 / 拖拽排序 ----------

async function renameTab(tab: TerminalTab) {
    const v = await showInputDialog('重命名标签', [
        { key: 'title', label: '标签名称', initial: tab.title },
    ])
    const title = (v?.title ?? '').trim()
    if (title) store.renameTab(tab.key, title)
}

const dragKey = ref('')
const dragOverKey = ref('')

function onTabDragStart(e: DragEvent, key: string) {
    dragKey.value = key
    if (e.dataTransfer) {
        e.dataTransfer.effectAllowed = 'move'
        e.dataTransfer.setData('text/plain', key)
    }
}

function onTabDragOver(e: DragEvent, key: string) {
    if (dragKey.value && dragKey.value !== key) dragOverKey.value = key
    if (e.dataTransfer) e.dataTransfer.dropEffect = 'move'
}

function onTabDrop(key: string) {
    if (dragKey.value) store.moveTab(dragKey.value, key)
    dragKey.value = ''
    dragOverKey.value = ''
}

function onTabDragEnd() {
    dragKey.value = ''
    dragOverKey.value = ''
}

// ---------- 标签页右键 ----------

function onTabContext(event: MouseEvent, tab: TerminalTab) {
    event.preventDefault()
    tabCtxTab.value = tab
    tabCtxIndex.value = store.tabs.findIndex((t) => t.key === tab.key)
    tabCtxItems.value = buildTabCtx()
    tabCtxX.value = event.clientX
    tabCtxY.value = event.clientY
    tabCtxVisible.value = false
    requestAnimationFrame(() => {
        tabCtxVisible.value = true
    })
}

function buildTabCtx(): (CtxItem | 'divider')[] {
    const total = store.tabs.length
    const idx = tabCtxIndex.value
    return [
        { key: 'rename', label: '重命名', icon: EditPen },
        'divider',
        { key: 'split-right', label: '向右分屏', icon: Right },
        { key: 'split-down', label: '向下分屏', icon: Bottom },
        'divider',
        { key: 'close-current', label: '关闭当前', icon: Close, disabled: total === 0 },
        { key: 'close-others', label: '关闭其他', icon: CloseBold, disabled: total <= 1 },
        { key: 'close-right', label: '关闭右边', icon: DArrowRight, disabled: idx < 0 || idx >= total - 1 },
        { key: 'close-all', label: '关闭全部', icon: CircleClose, disabled: total === 0 },
    ]
}

function onTabCtxPick(item: CtxItem) {
    const tab = tabCtxTab.value
    if (!tab) return
    const idx = store.tabs.findIndex((t) => t.key === tab.key)
    switch (item.key) {
        case 'rename':
            void renameTab(tab)
            break
        case 'split-right':
            splitPane(tab, 'row')
            break
        case 'split-down':
            splitPane(tab, 'column')
            break
        case 'close-current':
            store.removeTab(tab.key)
            break
        case 'close-others':
            closeTabs(store.tabs.filter((t) => t.key !== tab.key))
            break
        case 'close-right':
            closeTabs(idx >= 0 ? store.tabs.slice(idx + 1) : [])
            break
        case 'close-all':
            closeTabs([...store.tabs])
            break
    }
}

function closeTabs(list: TerminalTab[]) {
    for (const t of list) store.removeTab(t.key)
}

// 待创建新会话的分屏方向（只有一个标签时分屏会先弹出新建连接对话框）
const pendingSplitDir = ref<'' | 'row' | 'column'>('')

function splitPane(tab: TerminalTab, dir: 'row' | 'column') {
    store.setActive(tab.key)
    const other = store.tabs.find((t) => t.key !== tab.key)
    if (other) {
        store.setSplitTab(other.key, dir)
        return
    }
    // 只有一个标签：新建一个会话放到分屏窗格
    pendingSplitDir.value = dir
    openDialog()
}

async function onConnect(opts: ConnectOptions, save: boolean) {
    dialogVisible.value = false
    const prevActive = store.activeKey
    const newTab = store.addTab(opts)
    if (pendingSplitDir.value) {
        if (prevActive && prevActive !== newTab.key) {
            store.setSplitTab(prevActive, pendingSplitDir.value)
        }
        pendingSplitDir.value = ''
    }
    // 打开 SSH 即默认同时打开 SFTP（右侧面板切到 SFTP 页并保持展开）
    panelVisible.value = true
    panelTab.value = 'sftp'
    if (save) {
        try {
            await connStore.create(
                makeSavedConnection({
                    name: `${opts.username}@${opts.host}:${opts.port || 22}`,
                    type: 'ssh',
                    host: opts.host,
                    port: opts.port,
                    username: opts.username,
                    password: opts.password,
                    useKey: opts.useKey,
                    privateKey: opts.privateKey,
                    passphrase: opts.passphrase,
                    keyId: opts.keyId || 0,
                    useAgent: !!opts.useAgent,
                    agentSocket: opts.agentSocket || '',
                    certificate: opts.certificate || '',
                    forwardAgent: opts.forwardAgent,
                    defaultDir: opts.defaultDir || '',
                    tls: false,
                }),
            )
            ElMessage.success('已保存到连接列表')
        } catch (e: any) {
            ElMessage.error(`保存连接失败：${e?.message || e}`)
        }
    }
}
</script>

<style scoped>
.terminal-view {
    flex: 1;
    min-height: 0;
    display: flex;
    flex-direction: column;
}

.empty-state {
    flex: 1;
    display: flex;
    flex-direction: column;
    align-items: center;
    justify-content: center;
    gap: 16px;
    color: var(--text-secondary);
}

.tab-bar {
    display: flex;
    align-items: stretch;
    background: var(--tabbar-bg);
    border-bottom: 1px solid var(--border-color);
    overflow-x: auto;
    flex-shrink: 0;
}

.tab-container-container {
    display: flex;
    align-items: center;
    justify-content: space-between;
}

.tab {
    display: flex;
    align-items: center;
    gap: 8px;
    padding: 0 12px;
    height: 38px;
    border-right: 1px solid var(--border-color);
    cursor: pointer;
    color: var(--text-secondary);
    font-size: 12.5px;
    white-space: nowrap;
    user-select: none;
    background: transparent;
}

.tab:hover {
    background: var(--tab-hover);
}

.tab.active {
    background: var(--panel-bg);
    color: var(--text-primary);
    box-shadow: inset 0 2px 0 var(--accent);
}

.tab.dragging {
    opacity: 0.45;
}

.tab.drag-over {
    box-shadow: inset 2px 0 0 var(--accent);
}

.tab-dot {
    width: 8px;
    height: 8px;
    border-radius: 50%;
    flex-shrink: 0;
}

.tab-dot.connected {
    background: #34c759;
}

.tab-dot.connecting {
    background: #e6a23c;
    animation: pulse 1s infinite;
}

.tab-dot.closed,
.tab-dot.error {
    background: #f56c6c;
}

@keyframes pulse {
    50% {
        opacity: 0.35;
    }
}

.tab-close {
    border-radius: 4px;
    padding: 2px;
}

.tab-close:hover {
    background: var(--tab-hover-2);
    color: #fff;
}

.tab-add {
    display: flex;
    align-items: center;
    justify-content: center;
    width: 40px;
    cursor: pointer;
    color: var(--text-secondary);
}

.tab-add:hover {
    color: var(--text-primary);
    background: var(--tab-hover);
}

.tab-add.active {
    color: var(--accent);
}

.tab-broadcast {
    display: flex;
    align-items: center;
    padding: 0 10px;
    font-size: 11.5px;
    white-space: nowrap;
    cursor: pointer;
    color: var(--text-secondary);
    border-left: 1px solid var(--border-color);
}

.tab-broadcast:hover {
    color: var(--text-primary);
    background: var(--tab-hover);
}

.tab-broadcast.active {
    color: #fff;
    background: #e6a23c;
}

.terminal-body {
    flex: 1;
    min-height: 0;
    display: flex;
}

.term-splitter {
    height: 100%;
    width: 100%;
}

/* 面板收起时把分隔条一并隐藏（面板尺寸由 :size/:min 控制，内容保持挂载） */
.term-splitter.side-collapsed :deep(.el-splitter-bar) {
    display: none;
}

.term-splitter :deep(.el-splitter-panel) {
    min-width: 0;
    min-height: 0;
    overflow: hidden;
}

.term-splitter :deep(.el-splitter-panel > div) {
    height: 100%;
}

.term-splitter :deep(.el-splitter-bar__dragger:before) {
    background-color: var(--border-color);
}

.term-splitter :deep(.el-splitter-bar:hover .el-splitter-bar__dragger:before) {
    background-color: var(--el-color-primary);
}

.term-splitter :deep(.el-splitter-bar__dragger:hover) {
    background: transparent;
}

.term-wrap {
    height: 100%;
    min-height: 0;
    display: flex;
    flex-direction: column;
}

.split-bar {
    flex-shrink: 0;
    display: flex;
    align-items: center;
    gap: 8px;
    padding: 4px 10px;
    font-size: 12px;
    color: var(--text-secondary);
    background: var(--panel-bg);
    border-bottom: 1px solid var(--border-color);
    overflow: hidden;
    white-space: nowrap;
}

.split-label {
    overflow: hidden;
    text-overflow: ellipsis;
    max-width: 42%;
}

.split-label.active {
    color: var(--text-primary);
    font-weight: 600;
}

.split-label {
    cursor: pointer;
}

.split-label:hover {
    color: var(--text-primary);
}

.split-actions {
    margin-left: auto;
    display: inline-flex;
    align-items: center;
    flex-shrink: 0;
}

.term-area {
    min-width: 0;
    position: relative;
    flex: 1;
    min-height: 0;
}

.term-area>* {
    position: absolute;
    inset: 0;
}

/* 分屏：两个可见窗格平分终端区域（未选中的标签仍以 display:none 保持挂载） */
.term-area.is-split {
    display: flex;
    flex-direction: row;
    gap: 1px;
    background: var(--border-color);
}

.term-area.is-split.column {
    flex-direction: column;
}

.term-area.is-split>* {
    position: relative;
    inset: auto;
    flex: 1 1 0;
    width: auto;
    height: auto;
    min-width: 0;
    min-height: 0;
    background: var(--term-bg);
}

.side-panel {
    background: var(--panel-bg);
    display: flex;
    flex-direction: column;
    min-height: 0;
    height: 100%;
}

.side-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 6px;
    padding: 6px 8px;
    border-bottom: 1px solid var(--border-color);
    flex-shrink: 0;
}

.side-head :deep(.el-radio-group) {
    flex: 1;
    min-width: 0;
    overflow-x: auto;
    white-space: nowrap;
}

.side-subhead {
    display: flex;
    align-items: center;
    gap: 6px;
    padding: 4px 8px;
    border-bottom: 1px solid var(--border-color);
    flex-shrink: 0;
    background: var(--tabbar-bg);
}

.side-subhead :deep(.el-radio-group) {
    flex: 1;
    min-width: 0;
    overflow-x: auto;
    white-space: nowrap;
}

.side-subhead :deep(.el-radio-button__inner) {
    padding: 4px 9px;
}

.side-body {
    flex: 1;
    min-height: 0;
}

.side-body>* {
    height: 100%;
}
</style>