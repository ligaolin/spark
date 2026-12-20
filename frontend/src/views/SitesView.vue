<template>
    <div class="sites-view" :class="{ 'is-fullscreen': browserFullscreen }">
        <!-- 顶部工具栏 -->
        <div v-if="!browserFullscreen" class="sites-toolbar">
            <el-button size="small" type="primary" plain @click="toolbarCreate('folder')">
                <el-icon>
                    <FolderAdd />
                </el-icon><span>新建文件夹</span>
            </el-button>
            <el-button size="small" plain @click="toolbarCreate('site')">
                <el-icon>
                    <Plus />
                </el-icon><span>新建站点</span>
            </el-button>
            <el-button size="small" plain @click="openUrlDialog" title="输入链接并选择打开方式（内嵌 / 浏览器 / 窗口 / SSH）">
                <el-icon>
                    <Position />
                </el-icon><span>打开链接</span>
            </el-button>
            <el-button size="small" plain @click="openTunnelManager" title="查看 / 关闭通过 SSH 建立的端口转发隧道">
                <el-icon>
                    <Connection />
                </el-icon><span>SSH 隧道</span>
            </el-button>
            <span class="hint">站点可在文件夹间拖拽；点击链接右侧 ↗ 在右侧内嵌打开，多站点标签切换</span>
            <div class="toolbar-spacer" />
        </div>

        <div class="sites-body">
            <el-splitter>
                <!-- 左侧树 -->
                <el-splitter-panel v-if="!browserFullscreen" size="24%" :min="200">
                    <div class="tree-pane" @contextmenu="onBlankContext">
                        <el-tree ref="treeRef" :data="treeData" node-key="key"
                            :props="{ label: 'name', children: 'children' }" highlight-current default-expand-all
                            :expand-on-click-node="true" draggable :allow-drop="allowDrop" @node-click="onNodeClick"
                            @node-contextmenu="onNodeContext" @node-drop="onNodeDrop" empty-text="暂无站点，点击上方「新建站点」">
                            <template #default="{ data }">
                                <span class="tree-node">
                                    <el-icon :color="data.type === 'folder' ? '#e6c06c' : 'var(--active-text)'">
                                        <Folder v-if="data.type === 'folder'" />
                                        <Collection v-else />
                                    </el-icon>
                                    <span class="tree-node-name" :title="data.name">{{ data.name }}</span>
                                </span>
                            </template>
                        </el-tree>
                    </div>
                </el-splitter-panel>

                <!-- 右侧：站点详情 / 内嵌浏览器 -->
                <el-splitter-panel :min="200">
                    <div class="right-pane">
                        <div v-if="browserTabs.length" class="tab-bar">
                            <div v-for="tab in browserTabs" :key="tab.key" class="tab"
                                :class="{ active: tab.key === activeTabKey }" @click="activeTabKey = tab.key"
                                @contextmenu.prevent="onTabContext($event, tab)">
                                <el-icon class="tab-action" @click.stop="copyText(tab.url, '链接')" title="复制链接">
                                    <Link />
                                </el-icon>
                                <span class="tab-title" :title="tab.title">{{ tab.title }}</span>
                                <el-icon class="tab-action" @click.stop="openInSystemBrowser(tab.url)" title="在浏览器打开">
                                    <TopRight />
                                </el-icon>
                                <el-icon class="tab-action" @click.stop="refreshTab(tab.key)" title="刷新">
                                    <Refresh />
                                </el-icon>
                                <el-icon class="tab-close" @click.stop="closeTab(tab.key)" title="关闭">
                                    <Close />
                                </el-icon>
                            </div>
                            <el-button size="small" text class="fullscreen-btn"
                                :class="{ active: browserFullscreen }"
                                :title="browserFullscreen ? '退出全屏（Esc）' : '全屏（隐藏左侧菜单）'" @click="toggleFullscreen">
                                <el-icon>
                                    <FullScreen />
                                </el-icon>
                            </el-button>
                        </div>

                        <!-- 站点详情 -->
                        <div v-show="activeTabKey === null" class="site-detail">
                            <template v-if="selectedSite">
                                <div class="detail-head">
                                    <div class="detail-title">
                                        <el-icon color="var(--active-text)">
                                            <Collection />
                                        </el-icon>
                                        <span>{{ selectedSite.name }}</span>
                                    </div>
                                    <div v-if="selectedSite.note" class="detail-note">{{ selectedSite.note }}</div>
                                </div>
                                <div class="detail-body">
                                    <!-- 链接列 -->
                                    <div class="detail-col">
                                        <div class="col-head">
                                            <span>链接</span>
                                            <el-button size="small" text type="primary" @click="createLink">
                                                <el-icon>
                                                    <Plus />
                                                </el-icon><span>添加链接</span>
                                            </el-button>
                                        </div>
                                        <div class="col-list">
                                            <div v-for="l in links" :key="l.id" class="link-card"
                                                :class="{ active: selectedLinkId === l.id }" @click="selectLink(l.id)">
                                                <div class="lc-title" :title="l.name">{{ l.name }}</div>
                                                <div class="lc-url mono" :title="l.url">{{ l.url }}</div>
                                                <div v-if="l.note" class="lc-note" :title="l.note">{{ l.note }}</div>
                                                <div class="lc-actions">
                                                    <el-button size="small" type="primary"
                                                        @click.stop="openLink(l)">打开</el-button>
                                                    <el-button size="small" text @click.stop="openLinkInBrowser(l)"
                                                        title="在系统默认浏览器中打开">浏览器打开</el-button>
                                                    <el-button size="small" text @click.stop="openLinkInApp(l)"
                                                        title="在独立应用窗口打开（顶层窗口，不受 iframe 反嵌入限制，推荐用于宝塔面板等后台）">窗口打开</el-button>
                                                    <el-button size="small" text @click.stop="openLinkViaSsh(l)"
                                                        title="通过已保存的 SSH 连接做本地端口转发，在内嵌浏览器打开仅服务器可达的服务">SSH 打开</el-button>
                                                    <el-button size="small" text @click.stop="openLinkViaSshWindow(l)"
                                                        title="通过 SSH 隧道转发，并在独立应用窗口打开（不受 iframe 反嵌入限制）">SSH 窗口打开</el-button>
                                                    <el-button size="small" text @click.stop="copyText(l.url, '链接')"
                                                        title="复制链接"><el-icon>
                                                            <CopyDocument />
                                                        </el-icon></el-button>
                                                    <el-button size="small" text @click.stop="editLink(l)"
                                                        title="编辑"><el-icon>
                                                            <Edit />
                                                        </el-icon></el-button>
                                                    <el-button size="small" text type="danger"
                                                        @click.stop="deleteLink(l)" title="删除"><el-icon>
                                                            <Delete />
                                                        </el-icon></el-button>
                                                </div>
                                            </div>
                                            <div v-if="links.length === 0" class="empty">暂无链接</div>
                                        </div>
                                    </div>
                                    <!-- 账号列（右侧直接展开） -->
                                    <div class="detail-col">
                                        <div class="col-head">
                                            <span>账号</span>
                                            <el-button size="small" text type="primary" :disabled="!selectedLinkId"
                                                @click="createAccount">
                                                <el-icon>
                                                    <Plus />
                                                </el-icon><span>添加账号</span>
                                            </el-button>
                                        </div>
                                        <div class="col-list">
                                            <div v-for="a in linkAccounts" :key="a.id" class="account-card">
                                                <div class="acc-row">
                                                    <span class="acc-label">账号</span>
                                                    <span class="acc-value" :title="a.username">{{ a.username }}</span>
                                                    <el-button size="small" text @click="copyText(a.username, '账号')"
                                                        title="复制账号"><el-icon>
                                                            <CopyDocument />
                                                        </el-icon></el-button>
                                                </div>
                                                <div class="acc-row">
                                                    <span class="acc-label">密码</span>
                                                    <span class="acc-value mono">{{ showPass[a.id] ? a.password :
                                                        '••••••••' }}</span>
                                                    <el-button size="small" text @click="togglePass(a.id)"
                                                        :title="showPass[a.id] ? '隐藏' : '显示'">
                                                        <el-icon>
                                                            <Hide v-if="showPass[a.id]" />
                                                            <View v-else />
                                                        </el-icon>
                                                    </el-button>
                                                    <el-button size="small" text @click="copyText(a.password, '密码')"
                                                        title="复制密码"><el-icon>
                                                            <CopyDocument />
                                                        </el-icon></el-button>
                                                </div>
                                                <div v-if="a.note" class="acc-note" :title="a.note">{{ a.note }}</div>
                                                <div class="acc-actions">
                                                    <el-button size="small" text @click="editAccount(a)">编辑</el-button>
                                                    <el-button size="small" text type="danger"
                                                        @click="deleteAccount(a)">删除</el-button>
                                                </div>
                                            </div>
                                            <div v-if="!selectedLinkId" class="empty">请先在左侧选择链接</div>
                                            <div v-else-if="linkAccounts.length === 0" class="empty">暂无账号</div>
                                        </div>
                                    </div>
                                </div>
                            </template>
                            <div v-else class="detail-empty">
                                <el-icon :size="36">
                                    <Collection />
                                </el-icon>
                                <p>在左侧选择或新建一个站点</p>
                            </div>
                        </div>

                        <!-- 内嵌浏览器 -->
                        <div v-show="activeTabKey !== null" class="browser-area">
                            <div class="browser-frames">
                                <div v-for="tab in browserTabs" :key="tab.key" v-show="tab.key === activeTabKey"
                                    class="frame-wrap">
                                    <!-- 通过本地代理加载（/spark-proxy/...）：代理忽略证书校验、
                                         改写 HTML/CSS 资源地址并支持 WebSocket 升级，
                                         因此自签证书 / 反 iframe 头站点在内嵌页也能用 -->
                                    <iframe :src="tab.url" :key="frameKey(tab)" :data-tab-key="tab.key" class="browser-frame" />
                                </div>
                            </div>
                        </div>
                    </div>
                </el-splitter-panel>
            </el-splitter>
        </div>

        <ContextMenu v-model="ctxVisible" :x="ctxX" :y="ctxY" :items="ctxItems" @pick="onCtxPick" />
        <ContextMenu v-model="tabCtxVisible" :x="tabCtxX" :y="tabCtxY" :items="tabCtxItems" @pick="onTabCtxPick" />

        <!-- 打开链接弹窗：URL + 打开方式 -->
        <el-dialog v-model="openUrlDialogVisible" title="打开链接" width="560px" :close-on-click-modal="false">
            <div class="open-url-body">
                <el-input v-model="openUrlValue" placeholder="https://example.com" clearable
                    @keyup.enter="confirmOpenUrl" />
                <div class="open-url-modes">
                    <el-radio-group v-model="openUrlMode" size="small">
                        <el-radio-button value="open">打开</el-radio-button>
                        <el-radio-button value="browser">浏览器打开</el-radio-button>
                        <el-radio-button value="window">窗口打开</el-radio-button>
                        <el-radio-button value="ssh">SSH 打开</el-radio-button>
                        <el-radio-button value="ssh-window">SSH 窗口打开</el-radio-button>
                    </el-radio-group>
                </div>
            </div>
            <template #footer>
                <el-button @click="openUrlDialogVisible = false">取消</el-button>
                <el-button type="primary" @click="confirmOpenUrl">确定</el-button>
            </template>
        </el-dialog>

        <!-- SSH 隧道管理弹窗 -->
        <el-dialog v-model="tunnelDialogVisible" title="SSH 隧道" width="640px" :close-on-click-modal="false">
            <div class="tunnel-list">
                <div v-if="tunnels.length === 0" class="empty">暂无活动隧道</div>
                <div v-for="t in tunnels" :key="t.id" class="tunnel-item">
                    <div class="tunnel-main">
                        <div class="tunnel-title">
                            <span class="tunnel-conn">{{ t.connectionName }}</span>
                            <span class="tunnel-target mono" :title="t.target">{{ t.target }}</span>
                        </div>
                        <div class="tunnel-url mono" :title="t.localUrl">{{ t.localUrl }}</div>
                        <div v-if="t.lastError" class="tunnel-err" :title="t.lastError">{{ t.lastError }}</div>
                    </div>
                    <div class="tunnel-actions">
                        <el-button size="small" text type="primary" @click="openTunnelTab(t)">打开</el-button>
                        <el-button size="small" text type="danger" @click="closeTunnel(t.id)">关闭</el-button>
                    </div>
                </div>
            </div>
        </el-dialog>
    </div>
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, reactive, ref } from 'vue'
import { ElMessage } from 'element-plus'
import { Clipboard } from '@wailsio/runtime'
import {
    Collection,
    Connection,
    Link,
    Edit,
    Delete,
    CopyDocument,
    View,
    Hide,
    Plus,
    Folder,
    FolderAdd,
    Close,
    TopRight,
    FullScreen,
    Position,
    Refresh,
    CloseBold,
    DArrowRight,
    CircleClose,
} from '@element-plus/icons-vue'
import ContextMenu from '../components/ContextMenu.vue'
import type { CtxItem } from '../components/ContextMenu.vue'
import { SiteService, ConnService } from '../utils/wails'
import type { Site, SiteLink, SiteAccount, SiteFolder, SavedConnection, TunnelInfo } from '../utils/wails'
import { showInputDialog, showConfirmDialog } from '../utils/dialog'

interface SiteTreeNode {
    key: string
    id: number
    parentId: number // 所在文件夹 id（0 = 根）
    name: string
    type: 'folder' | 'site'
    sort: number
    children?: SiteTreeNode[]
}

interface BrowserTab {
    key: string
    title: string
    // 实际加载的代理地址（SiteService.ProxyUrl 生成，重载时同步为当前页）
    url: string
    // 原始目标地址：用于去重与刷新
    rawUrl: string
    // 最近一次实际停留的页面地址（由代理注入的导航桥接脚本上报）
    lastUrl?: string
}

const folders = ref<SiteFolder[]>([])
const sites = ref<Site[]>([])
const links = ref<SiteLink[]>([])

const treeRef = ref()
const selectedSiteId = ref<number | null>(null)
const selectedLinkId = ref<number | null>(null)
const linkAccounts = ref<SiteAccount[]>([])

const browserTabs = ref<BrowserTab[]>([])
const activeTabKey = ref<string | null>(null)
const browserFullscreen = ref(false)
let tabSeq = 0
// 每个标签的 iframe 刷新序号：刷新时 +1，通过 iframe :key 变化重新挂载实现刷新
const iframeSeq = reactive<Record<string, number>>({})
// 记住每个原始链接最近停留的页面：关闭标签后重新打开或全屏重挂载时
// 直接回到该页面，避免重新加载最初入口地址（如已登录的登录页）导致白屏
const lastVisitedByRaw = new Map<string, string>()

// 内嵌浏览器：统一通过本地代理打开（SiteService.ProxyUrl）。代理在服务端
// 忽略证书校验、改写资源地址并支持 WebSocket；不再依赖 WebView 的全局
// 证书忽略开关，也不会被 X-Frame-Options 拦（代理不转发它）。

const showPass = reactive<Record<number, boolean>>({})

// SSH 端口转发隧道
const tunnels = ref<TunnelInfo[]>([])
const tunnelDialogVisible = ref(false)

// 「打开链接」弹窗：URL + 打开方式
const openUrlDialogVisible = ref(false)
const openUrlValue = ref('')
const openUrlMode = ref('open')

// 右键菜单
const ctxVisible = ref(false)
const ctxX = ref(0)
const ctxY = ref(0)
const ctxItems = ref<(CtxItem | 'divider')[]>([])
const ctxNode = ref<SiteTreeNode | null>(null)

// 标签页右键菜单
const tabCtxVisible = ref(false)
const tabCtxX = ref(0)
const tabCtxY = ref(0)
const tabCtxItems = ref<(CtxItem | 'divider')[]>([])
const tabCtxTab = ref<BrowserTab | null>(null)
const tabCtxIndex = ref(-1)

const selectedSite = computed(() => sites.value.find((s) => s.id === selectedSiteId.value) ?? null)

// ---------- 树构建 ----------

const treeData = computed<SiteTreeNode[]>(() => {
    const map = new Map<string, SiteTreeNode>()
    for (const f of folders.value) {
        map.set('f:' + f.id, { key: 'f:' + f.id, id: f.id, parentId: f.parentId, name: f.name, type: 'folder', sort: f.sort || 0, children: [] })
    }
    for (const s of sites.value) {
        map.set('s:' + s.id, { key: 's:' + s.id, id: s.id, parentId: s.folderId, name: s.name, type: 'site', sort: s.sort || 0, children: [] })
    }
    const roots: SiteTreeNode[] = []
    for (const n of map.values()) {
        const parentKey = n.parentId ? 'f:' + n.parentId : ''
        const parent = parentKey ? map.get(parentKey) : undefined
        if (parent) parent.children!.push(n)
        else roots.push(n)
    }
    const sortRec = (arr: SiteTreeNode[]) => {
        arr.sort((a, b) => {
            if (a.type !== b.type) return a.type === 'folder' ? -1 : 1
            if (a.sort !== b.sort) return a.sort - b.sort
            return a.name.localeCompare(b.name)
        })
        arr.forEach((c) => c.children && sortRec(c.children))
    }
    sortRec(roots)
    return roots
})

async function loadAll() {
    try {
        folders.value = (await SiteService.ListFolders()) ?? []
        sites.value = (await SiteService.ListSites()) ?? []
    } catch (e: any) {
        ElMessage.error(`加载失败：${e?.message || e}`)
    }
    await nextTick()
    expandAll()
}

function expandAll() {
    const tree = treeRef.value as any
    if (tree?.store?.nodesMap) {
        for (const k in tree.store.nodesMap) tree.store.nodesMap[k].expanded = true
    }
}

async function loadLinks(siteId: number) {
    try {
        links.value = (await SiteService.ListLinks(siteId)) ?? []
    } catch (e: any) {
        ElMessage.error(`加载链接失败：${e?.message || e}`)
    }
    if (links.value.length) {
        selectLink(links.value[0].id)
    } else {
        selectedLinkId.value = null
        linkAccounts.value = []
    }
}

async function loadLinkAccounts(linkId: number) {
    try {
        linkAccounts.value = (await SiteService.ListAccounts(linkId)) ?? []
        for (const a of linkAccounts.value) {
            if (showPass[a.id] === undefined) showPass[a.id] = false
        }
    } catch (e: any) {
        ElMessage.error(`加载账号失败：${e?.message || e}`)
    }
}

onMounted(loadAll)

// 全屏时导航菜单被盖住，按 Esc 退出全屏作为兜底出口
// （焦点在内嵌 iframe 内时按键不会冒泡到这里，此时用标签栏右侧的全屏按钮退出）
function onEsc(e: KeyboardEvent) {
    if (e.key === 'Escape' && browserFullscreen.value) {
        e.preventDefault()
        browserFullscreen.value = false
    }
}

onMounted(() => window.addEventListener('keydown', onEsc))
onBeforeUnmount(() => window.removeEventListener('keydown', onEsc))

// 接收代理页内导航桥接脚本上报的当前页面地址（含 SPA 路由切换）
function isProxyUrlString(raw: string): boolean {
    try {
        return new URL(raw).pathname.startsWith('/spark-proxy/')
    } catch {
        return false
    }
}

function onProxyNavMessage(e: MessageEvent) {
    const data = e.data as { __sparkProxyNav?: number; href?: string } | null
    if (!data || data.__sparkProxyNav !== 1 || typeof data.href !== 'string' || !isProxyUrlString(data.href)) {
        return
    }
    const frames = Array.from(document.querySelectorAll<HTMLIFrameElement>('iframe.browser-frame'))
    const frame = frames.find((el) => el.contentWindow === e.source)
    if (!frame) return
    const tab = browserTabs.value.find((t) => t.key === frame.dataset.tabKey)
    if (!tab) return
    // 只更新记录，不直接改 tab.url（绑在 iframe src 上会触发二次加载）
    tab.lastUrl = data.href
    lastVisitedByRaw.set(tab.rawUrl, data.href)
}

onMounted(() => window.addEventListener('message', onProxyNavMessage))
onBeforeUnmount(() => window.removeEventListener('message', onProxyNavMessage))

// ---------- 树交互 ----------

function onNodeClick(data: SiteTreeNode) {
    if (data.type === 'site') {
        selectSite(data.id)
    }
}

function selectSite(id: number) {
    selectedSiteId.value = id
    activeTabKey.value = null // 回到站点详情
    selectedLinkId.value = null
    linkAccounts.value = []
    treeRef.value?.setCurrentKey('s:' + id)
    void loadLinks(id)
}

function selectLink(id: number) {
    selectedLinkId.value = id
    void loadLinkAccounts(id)
}

function onNodeContext(event: MouseEvent, data: SiteTreeNode) {
    event.preventDefault()
    event.stopPropagation()
    ctxNode.value = data
    ctxItems.value = buildCtx(data)
    openCtx(event)
}

function onBlankContext(event: MouseEvent) {
    event.preventDefault()
    ctxNode.value = null
    ctxItems.value = buildCtx(null)
    openCtx(event)
}

function buildCtx(data: SiteTreeNode | null): (CtxItem | 'divider')[] {
    if (!data) {
        return [
            { key: 'new-folder', label: '新建文件夹', icon: FolderAdd },
            { key: 'new-site', label: '新建站点', icon: Plus },
        ]
    }
    if (data.type === 'folder') {
        return [
            { key: 'new-folder', label: '新建文件夹', icon: FolderAdd },
            { key: 'new-site', label: '新建站点', icon: Plus },
            'divider',
            { key: 'rename', label: '重命名', icon: Edit },
            { key: 'delete', label: '删除', icon: Delete, danger: true },
        ]
    }
    return [
        { key: 'edit-site', label: '编辑站点', icon: Edit },
        { key: 'delete', label: '删除', icon: Delete, danger: true },
    ]
}

function openCtx(event: MouseEvent) {
    ctxX.value = event.clientX
    ctxY.value = event.clientY
    ctxVisible.value = false
    requestAnimationFrame(() => {
        ctxVisible.value = true
    })
}

async function onCtxPick(item: CtxItem) {
    const target = ctxNode.value
    switch (item.key) {
        case 'new-folder':
            await createFolder(target && target.type === 'folder' ? target.id : 0)
            break
        case 'new-site':
            await createSite(target && target.type === 'folder' ? target.id : 0)
            break
        case 'rename':
            if (target) await renameNode(target)
            break
        case 'edit-site':
            if (target) await editSite(target)
            break
        case 'delete':
            if (target) await deleteNode(target)
            break
    }
}

function toolbarCreate(type: 'folder' | 'site') {
    if (type === 'folder') void createFolder(0)
    else void createSite(0)
}

async function createFolder(parentFolderId = 0) {
    const v = await showInputDialog('新建文件夹', [{ key: 'name', label: '文件夹名称' }])
    if (!v) return
    const name = v.name.trim()
    if (!name) return
    try {
        await SiteService.CreateFolder(parentFolderId, name)
        await loadAll()
    } catch (e: any) {
        ElMessage.error(`创建失败：${e?.message || e}`)
    }
}

async function createSite(parentFolderId = 0) {
    const v = await showInputDialog('新建站点', [
        { key: 'name', label: '站点名称' },
        { key: 'note', label: '备注', optional: true },
    ])
    if (!v) return
    try {
        await SiteService.CreateSite(parentFolderId, v.name.trim(), v.note.trim())
        await loadAll()
    } catch (e: any) {
        ElMessage.error(`创建失败：${e?.message || e}`)
    }
}

async function renameNode(node: SiteTreeNode) {
    const v = await showInputDialog('重命名', [{ key: 'name', label: '名称', initial: node.name }])
    if (!v) return
    const name = v.name.trim()
    if (!name || name === node.name) return
    try {
        if (node.type === 'folder') await SiteService.RenameFolder(node.id, name)
        else {
            const site = sites.value.find((s) => s.id === node.id)
            await SiteService.UpdateSite(node.id, name, site?.note ?? '')
        }
        await loadAll()
    } catch (e: any) {
        ElMessage.error(`重命名失败：${e?.message || e}`)
    }
}

async function editSite(node: SiteTreeNode) {
    const site = sites.value.find((s) => s.id === node.id)
    const v = await showInputDialog('编辑站点', [
        { key: 'name', label: '站点名称', initial: site?.name ?? node.name },
        { key: 'note', label: '备注', initial: site?.note ?? '', optional: true },
    ])
    if (!v) return
    try {
        await SiteService.UpdateSite(node.id, v.name.trim(), v.note.trim())
        await loadAll()
    } catch (e: any) {
        ElMessage.error(`保存失败：${e?.message || e}`)
    }
}

async function deleteNode(node: SiteTreeNode) {
    const tip =
        node.type === 'folder'
            ? `确定删除文件夹「${node.name}」及其中的站点？`
            : `确定删除站点「${node.name}」及其链接与账号？`
    const ok = await showConfirmDialog('删除', tip, true, '删除')
    if (!ok) return
    try {
        if (node.type === 'folder') {
            await SiteService.DeleteFolder(node.id)
        } else {
            await SiteService.DeleteSite(node.id)
            if (selectedSiteId.value === node.id) {
                selectedSiteId.value = null
                links.value = []
                selectedLinkId.value = null
                linkAccounts.value = []
            }
        }
        await loadAll()
    } catch (e: any) {
        ElMessage.error(`删除失败：${e?.message || e}`)
    }
}

function allowDrop(dragging: any, drop: any, type: string): boolean {
    const dragId = dragging?.data?.id
    const dropId = drop?.data?.id
    if (dropId === dragId) return false
    const dropType = drop?.data?.type
    if (type === 'inner') {
        return dropType === 'folder'
    }
    // before / after：仅允许同类型节点之间排序（文件夹归文件夹、站点归站点）
    return dragging?.data?.type === drop?.data?.type
}

function onNodeDrop(dragging: any, drop: any, dropType: string) {
    const node = dragging.data as SiteTreeNode
    if (dropType === 'inner') {
        const newFolderId = drop.data.id as number
        if (newFolderId === node.id) return
        void reorderNode(node, newFolderId, 0, 'after')
        return
    }
    const targetId = drop.data.id as number
    if (targetId === node.id) return
    const newFolderId: number = drop.data.parentId ?? 0
    void reorderNode(node, newFolderId, targetId, dropType)
}

async function reorderNode(node: SiteTreeNode, newFolderId: number, targetId: number, position: string) {
    try {
        if (node.type === 'folder') {
            await SiteService.ReorderFolder(node.id, newFolderId, targetId, position)
        } else {
            await SiteService.ReorderSite(node.id, newFolderId, targetId, position)
        }
        await loadAll()
    } catch (e: any) {
        ElMessage.error(`移动失败：${e?.message || e}`)
        await loadAll()
    }
}

// ---------- 链接 ----------

async function createLink() {
    if (!selectedSiteId.value) return
    const v = await showInputDialog('添加链接', [
        { key: 'name', label: '链接名称（可留空）', optional: true },
        { key: 'url', label: '地址（URL）', placeholder: 'https://example.com' },
        { key: 'note', label: '备注', optional: true },
    ])
    if (!v) return
    try {
        await SiteService.CreateLink(selectedSiteId.value, v.name.trim(), v.url.trim(), v.note.trim())
        await loadLinks(selectedSiteId.value)
    } catch (e: any) {
        ElMessage.error(`添加失败：${e?.message || e}`)
    }
}

async function editLink(link: SiteLink) {
    const v = await showInputDialog('编辑链接', [
        { key: 'name', label: '链接名称（可留空）', initial: link.name, optional: true },
        { key: 'url', label: '地址（URL）', initial: link.url },
        { key: 'note', label: '备注', initial: link.note, optional: true },
    ])
    if (!v) return
    try {
        await SiteService.UpdateLink(link.id, v.name.trim(), v.url.trim(), v.note.trim())
        if (selectedSiteId.value) await loadLinks(selectedSiteId.value)
    } catch (e: any) {
        ElMessage.error(`保存失败：${e?.message || e}`)
    }
}

async function deleteLink(link: SiteLink) {
    const ok = await showConfirmDialog('删除链接', `确定删除链接「${link.name}」及其账号？`, true, '删除')
    if (!ok) return
    try {
        await SiteService.DeleteLink(link.id)
        if (selectedLinkId.value === link.id) {
            selectedLinkId.value = null
            linkAccounts.value = []
        }
        if (selectedSiteId.value) await loadLinks(selectedSiteId.value)
    } catch (e: any) {
        ElMessage.error(`删除失败：${e?.message || e}`)
    }
}

// ---------- 账号（属于链接） ----------

async function createAccount() {
    if (!selectedLinkId.value) return
    const v = await showInputDialog('添加账号', [
        { key: 'username', label: '账号' },
        { key: 'password', label: '密码', type: 'password' },
        { key: 'note', label: '备注', optional: true },
    ])
    if (!v) return
    try {
        await SiteService.CreateAccount(selectedLinkId.value, v.username.trim(), v.password, v.note.trim())
        await loadLinkAccounts(selectedLinkId.value)
    } catch (e: any) {
        ElMessage.error(`添加失败：${e?.message || e}`)
    }
}

async function editAccount(acc: SiteAccount) {
    const v = await showInputDialog('编辑账号', [
        { key: 'username', label: '账号', initial: acc.username },
        { key: 'password', label: '密码', type: 'password', initial: acc.password },
        { key: 'note', label: '备注', initial: acc.note, optional: true },
    ])
    if (!v) return
    try {
        await SiteService.UpdateAccount(acc.id, v.username.trim(), v.password, v.note.trim())
        if (selectedLinkId.value) await loadLinkAccounts(selectedLinkId.value)
    } catch (e: any) {
        ElMessage.error(`保存失败：${e?.message || e}`)
    }
}

async function deleteAccount(acc: SiteAccount) {
    const ok = await showConfirmDialog('删除账号', `确定删除账号「${acc.username}」？`, true, '删除')
    if (!ok) return
    try {
        await SiteService.DeleteAccount(acc.id)
        if (selectedLinkId.value) await loadLinkAccounts(selectedLinkId.value)
    } catch (e: any) {
        ElMessage.error(`删除失败：${e?.message || e}`)
    }
}

function togglePass(id: number) {
    showPass[id] = !showPass[id]
}

async function copyText(text: string, label = '') {
    try {
        await Clipboard.SetText(text)
        ElMessage.success(label ? `已复制${label}` : '已复制')
    } catch (e: any) {
        ElMessage.error(`复制失败：${e?.message || e}`)
    }
}

// ---------- 内嵌浏览器 ----------

function normalizeUrl(u: string): string {
    u = (u || '').trim()
    if (!u) return ''
    if (!/^[a-zA-Z][a-zA-Z0-9+.-]*:\/\//.test(u)) {
        u = 'https://' + u
    }
    return u
}

function openLink(link: SiteLink) {
    openTab(link.name || link.url, normalizeUrl(link.url))
}

function openLinkInBrowser(link: SiteLink) {
    void openInSystemBrowser(link.url)
}

// 在独立应用窗口（顶层 WebView）打开：不受 iframe 反嵌入头限制；
// 地址经本地代理访问（证书校验由代理跳过），POST / WebSocket 均正常。
async function openLinkInApp(link: SiteLink) {
    try {
        await SiteService.OpenInApp(normalizeUrl(link.url), link.name)
    } catch (e: any) {
        ElMessage.error(`窗口打开失败：${e?.message || e}`)
    }
}

// ---------- SSH 隧道 ----------

async function loadSshConnections(): Promise<SavedConnection[]> {
    try {
        const all = (await ConnService.List()) ?? []
        return all.filter((c) => (c.type || '').toLowerCase() === 'ssh')
    } catch (e: any) {
        ElMessage.error(`加载 SSH 连接失败：${e?.message || e}`)
        return []
    }
}

// 弹窗选择一个已保存的 SSH 连接（供隧道转发使用）
async function pickSshConnection(target: string): Promise<number | null> {
    const conns = await loadSshConnections()
    if (conns.length === 0) {
        ElMessage.warning('没有可用的 SSH 连接，请先在「连接管理」里保存 SSH 连接')
        return null
    }
    const options = conns.map((c) => ({ label: c.name || c.host, value: String(c.id) }))
    const v = await showInputDialog('选择 SSH 连接', [
        { key: 'connectionId', label: 'SSH 连接', type: 'select', options, initial: String(conns[0].id) },
        { key: 'target', label: '目标地址', initial: target, readonly: true },
    ])
    if (!v) return null
    return Number(v.connectionId)
}

// 建立 SSH 本地端口转发，然后按 mode 在内嵌标签页或独立窗口打开
async function openViaSsh(rawUrl: string, mode: 'tab' | 'window', title = '') {
    const connectionId = await pickSshConnection(rawUrl)
    if (!connectionId) return
    try {
        const targetUrl = normalizeUrl(rawUrl)
        const t = await SiteService.OpenTunnel(connectionId, targetUrl)
        // 窗口标题用站点名，多个 SSH 窗口才分得清；同一隧道复用同一本地地址，
        // 所以 OpenInApp 的按名去重能命中，重复点击是聚焦而不是再开一个窗口
        const winTitle = title || t.connectionName || 'SSH 隧道'
        // 通过本地代理打开「原始站点 URL」而不是 127.0.0.1 隧道地址：
        // 代理会自动识别活动隧道的 host:port 并改走隧道拨号，同时保留原始
        // Host / SNI / Referer，避免宝塔面板的域名绑定与 Host 校验失败。
        if (mode === 'window') {
            await SiteService.OpenInApp(targetUrl, winTitle)
            ElMessage.success('已建立 SSH 隧道，并在独立窗口打开')
        } else {
            ElMessage.success(`隧道已建立：${t.sourceUrl || t.localUrl}`)
            openTab(`SSH · ${title || rawUrl}`, targetUrl)
        }
        tunnels.value = (await SiteService.ListTunnels()) ?? []
    } catch (e: any) {
        ElMessage.error(`SSH 打开失败：${e?.message || e}`)
    }
}

function openLinkViaSsh(link: SiteLink) {
    void openViaSsh(link.url, 'tab', link.name)
}

function openLinkViaSshWindow(link: SiteLink) {
    void openViaSsh(link.url, 'window', link.name)
}

async function openTunnelManager() {
    try {
        tunnels.value = (await SiteService.ListTunnels()) ?? []
    } catch (e: any) {
        ElMessage.error(`加载隧道失败：${e?.message || e}`)
    }
    tunnelDialogVisible.value = true
}

function openTunnelTab(t: TunnelInfo) {
    openTab(`SSH · ${t.connectionName}`, t.sourceUrl || t.localUrl)
}

async function closeTunnel(id: string) {
    try {
        await SiteService.CloseTunnel(id)
        tunnels.value = (await SiteService.ListTunnels()) ?? []
    } catch (e: any) {
        ElMessage.error(`关闭隧道失败：${e?.message || e}`)
    }
}

// 打开「打开链接」弹窗（默认方式：内嵌打开）
function openUrlDialog() {
    openUrlValue.value = ''
    openUrlMode.value = 'open'
    openUrlDialogVisible.value = true
}

// 「打开链接」弹窗确认：按所选打开方式分发
async function confirmOpenUrl() {
    const raw = openUrlValue.value.trim()
    if (!raw) {
        ElMessage.warning('请输入链接地址')
        return
    }
    const url = normalizeUrl(raw)
    openUrlDialogVisible.value = false
    switch (openUrlMode.value) {
        case 'browser':
            await openInSystemBrowser(url)
            break
        case 'window':
            try {
                await SiteService.OpenInApp(url, url)
            } catch (e: any) {
                ElMessage.error(`窗口打开失败：${e?.message || e}`)
            }
            break
        case 'ssh':
            await openViaSsh(raw, 'tab')
            break
        case 'ssh-window':
            await openViaSsh(raw, 'window')
            break
        case 'open':
        default:
            openTab(url, url)
            break
    }
}

async function openTab(title: string, url: string) {
    const existing = browserTabs.value.find((t) => t.rawUrl === url)
    if (existing) {
        activeTabKey.value = existing.key
        return
    }
    // 打开前先确定恢复页面：优先用本页内嵌标签记录的实际地址，
    // 其次用后端记录的该站点最近访问页面（例如刚在独立窗口里登录过）
    let target = lastVisitedByRaw.get(url) || url
    if (!lastVisitedByRaw.has(url)) {
        try {
            const last = await SiteService.LastVisitedTarget(url)
            if (last) target = last
        } catch {
            /* 查询失败则使用原始入口地址 */
        }
    }
    // 走本地代理：跳过证书校验、改写页面内资源地址、支持 WebSocket 升级
    let loadUrl = url
    try {
        loadUrl = (await SiteService.ProxyUrl(target)) || url
    } catch {
        /* 代理不可用时退回直连 */
    }
    // 等待代理地址期间可能已有同名标签打开
    const dup = browserTabs.value.find((t) => t.rawUrl === url)
    if (dup) {
        activeTabKey.value = dup.key
        return
    }
    const key = 'tab-' + ++tabSeq
    browserTabs.value.push({ key, title, url: loadUrl, rawUrl: url, lastUrl: loadUrl })
    activeTabKey.value = key
}

function closeTab(key: string) {
    const idx = browserTabs.value.findIndex((t) => t.key === key)
    if (idx < 0) return
    const closing = browserTabs.value[idx]
    if (closing.lastUrl) lastVisitedByRaw.set(closing.rawUrl, closing.lastUrl)
    browserTabs.value.splice(idx, 1)
    if (activeTabKey.value === key) {
        activeTabKey.value =
            browserTabs.value[idx]?.key ?? browserTabs.value[idx - 1]?.key ?? null
    }
    // 没有标签可显示时退出全屏
    if (browserTabs.value.length === 0) {
        browserFullscreen.value = false
    }
}

// ---------- 标签页右键 ----------

function onTabContext(event: MouseEvent, tab: BrowserTab) {
    event.preventDefault()
    tabCtxTab.value = tab
    tabCtxIndex.value = browserTabs.value.findIndex((t) => t.key === tab.key)
    tabCtxItems.value = buildTabCtx()
    tabCtxX.value = event.clientX
    tabCtxY.value = event.clientY
    tabCtxVisible.value = false
    requestAnimationFrame(() => {
        tabCtxVisible.value = true
    })
}

function buildTabCtx(): (CtxItem | 'divider')[] {
    const total = browserTabs.value.length
    const idx = tabCtxIndex.value
    return [
        { key: 'close-current', label: '关闭当前', icon: Close, disabled: total === 0 },
        { key: 'close-others', label: '关闭其他', icon: CloseBold, disabled: total <= 1 },
        { key: 'close-right', label: '关闭右边', icon: DArrowRight, disabled: idx < 0 || idx >= total - 1 },
        { key: 'close-all', label: '关闭全部', icon: CircleClose, disabled: total === 0 },
    ]
}

function onTabCtxPick(item: CtxItem) {
    const tab = tabCtxTab.value
    if (!tab) return
    const idx = browserTabs.value.findIndex((t) => t.key === tab.key)
    switch (item.key) {
        case 'close-current':
            closeTab(tab.key)
            break
        case 'close-others':
            closeBrowserTabs(browserTabs.value.filter((t) => t.key !== tab.key), tab.key)
            break
        case 'close-right':
            closeBrowserTabs(idx >= 0 ? browserTabs.value.slice(idx + 1) : [])
            break
        case 'close-all':
            closeBrowserTabs([...browserTabs.value])
            break
    }
}

function closeBrowserTabs(list: BrowserTab[], activateKey?: string) {
    if (!list.length) return
    for (const t of list) {
        if (t.lastUrl) lastVisitedByRaw.set(t.rawUrl, t.lastUrl)
    }
    const keys = new Set(list.map((t) => t.key))
    browserTabs.value = browserTabs.value.filter((t) => !keys.has(t.key))
    if (keys.has(activeTabKey.value ?? '')) {
        activeTabKey.value =
            (activateKey && browserTabs.value.some((t) => t.key === activateKey) ? activateKey : undefined) ??
            browserTabs.value[0]?.key ??
            null
    }
    if (browserTabs.value.length === 0) {
        browserFullscreen.value = false
    }
}

function toggleFullscreen() {
    // 全屏切换会显隐左侧面板，ElementPlus Splitter 重排 DOM 时可能使 iframe
    // 重新挂载加载；先把地址同步为当前实际页面，避免回到最初入口（如登录页）
    for (const tab of browserTabs.value) {
        if (tab.lastUrl) tab.url = tab.lastUrl
    }
    browserFullscreen.value = !browserFullscreen.value
}

// iframe 挂载 key：刷新序号变化时强制重新加载当前标签页
function frameKey(tab: BrowserTab): string {
    return tab.key + '-' + (iframeSeq[tab.key] || 0)
}

function refreshTab(key: string) {
    const tab = browserTabs.value.find((t) => t.key === key)
    if (tab?.lastUrl) tab.url = tab.lastUrl
    iframeSeq[key] = (iframeSeq[key] || 0) + 1
}

async function openInSystemBrowser(url?: string) {
    if (!url) return
    try {
        await SiteService.OpenInBrowser(url)
    } catch (e: any) {
        ElMessage.error(`打开失败：${e?.message || e}`)
    }
}
</script>

<style scoped>
.sites-view {
    flex: 1;
    min-height: 0;
    display: flex;
    flex-direction: column;
    gap: 8px;
    padding: 10px 12px;
}

/* 全屏：脱离文档流盖住整个窗口（含最左侧导航菜单），拿到最大可视区域。
   z-index 低于 ElementPlus 弹层(2000+) 和 ContextMenu(3000)，弹窗仍能正常盖在上面。 */
.sites-view.is-fullscreen {
    position: fixed;
    inset: 0;
    z-index: 1000;
    gap: 0;
    padding: 0;
    background: var(--app-bg);
}

.sites-view.is-fullscreen .right-pane {
    border: none;
    border-radius: 0;
}

.sites-toolbar {
    display: flex;
    align-items: center;
    gap: 8px;
    flex-shrink: 0;
    flex-wrap: wrap;
}

.sites-toolbar .el-button+span {
    margin-left: 4px;
}

.toolbar-spacer {
    flex: 1;
}

.ignore-cert-label {
    font-size: 12px;
    color: var(--text-secondary);
    white-space: nowrap;
}

.ignore-cert-label.active {
    color: #e6a23c;
}

.proxy-badge {
    position: absolute;
    left: 12px;
    bottom: 10px;
    z-index: 10;
    font-size: 11.5px;
    color: #e6a23c;
    background: rgba(230, 162, 60, 0.12);
    border: 1px solid rgba(230, 162, 60, 0.4);
    border-radius: 4px;
    padding: 3px 8px;
    pointer-events: none;
}

.browser-area {
    position: relative;
}

.hint {
    font-size: 12px;
    color: var(--text-secondary);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
}

.sites-body {
    flex: 1;
    min-height: 0;
}

.sites-body :deep(.el-splitter) {
    height: 100%;
}

.sites-body :deep(.el-splitter-panel) {
    min-width: 0;
}

.sites-body :deep(.el-splitter-panel:not(:last-child)) {
    padding-right: 8px;
}

.sites-body :deep(.el-splitter-bar__dragger:before) {
    background-color: var(--border-color);
}

.sites-body :deep(.el-splitter-bar:hover .el-splitter-bar__dragger:before) {
    background-color: var(--el-color-primary);
}

.tree-pane {
    height: 100%;
    overflow: auto;
    padding: 4px;
    background: var(--panel-bg);
    border: 1px solid var(--border-color);
    border-radius: 6px;
}

.tree-node {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    overflow: hidden;
}

.tree-node-name {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
}

.right-pane {
    height: 100%;
    display: flex;
    flex-direction: column;
    background: var(--panel-bg);
    border: 1px solid var(--border-color);
    border-radius: 6px;
    overflow: hidden;
}

.tab-bar {
    display: flex;
    align-items: stretch;
    gap: 2px;
    padding: 4px 6px 0;
    border-bottom: 1px solid var(--border-color);
    flex-shrink: 0;
    overflow-x: auto;
}

.tab {
    display: flex;
    align-items: center;
    gap: 6px;
    padding: 6px 10px;
    font-size: 12.5px;
    color: var(--text-secondary);
    /* background: var(--panel-soft); */
    /* border: 1px solid var(--border-color); */
    border-bottom: none;
    border-radius: 6px 6px 0 0;
    cursor: pointer;
    max-width: 200px;
    flex-shrink: 0;
}

.tab.active {
    background: var(--active-bg);
    color: var(--active-text);
}

.tab-title {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
}

.tab-action,
.tab-close {
    color: var(--text-secondary);
    border-radius: 3px;
    flex-shrink: 0;
}

.tab-action:hover {
    color: var(--active-text);
    background: rgba(127, 176, 255, 0.15);
}

.tab-close:hover {
    color: #f56c6c;
    background: rgba(245, 108, 108, 0.15);
}

.fullscreen-btn {
    margin-left: auto;
    align-self: center;
    flex-shrink: 0;
    color: var(--text-secondary);
    border-radius: 4px;
}

.fullscreen-btn:hover,
.fullscreen-btn.active {
    color: var(--active-text);
    background: rgba(127, 176, 255, 0.15);
}

.site-detail {
    flex: 1;
    min-height: 0;
    display: flex;
    flex-direction: column;
    overflow: hidden;
}

.detail-head {
    display: flex;
    align-items: baseline;
    gap: 12px;
    padding: 12px 16px;
    border-bottom: 1px solid var(--border-color);
    flex-shrink: 0;
}

.detail-title {
    display: flex;
    align-items: center;
    gap: 8px;
    font-size: 15px;
    font-weight: 600;
    color: var(--text-primary);
}

.detail-note {
    font-size: 12.5px;
    color: var(--text-secondary);
}

.detail-body {
    flex: 1;
    min-height: 0;
    display: flex;
    gap: 12px;
    padding: 12px 16px;
}

.detail-col {
    flex: 1;
    min-width: 0;
    display: flex;
    flex-direction: column;
    border: 1px solid var(--border-color);
    border-radius: 6px;
    overflow: hidden;
}

.col-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    padding: 8px 12px;
    border-bottom: 1px solid var(--border-color);
    font-size: 12.5px;
    font-weight: 600;
    color: var(--text-primary);
    flex-shrink: 0;
}

.col-list {
    flex: 1;
    min-height: 0;
    overflow-y: auto;
    padding: 8px;
    display: flex;
    flex-direction: column;
    gap: 8px;
}

.empty {
    padding: 20px 10px;
    text-align: center;
    font-size: 12px;
    color: var(--text-secondary);
}

.link-card,
.account-card {
    padding: 8px 10px;
    border: 1px solid var(--border-color);
    border-radius: 6px;
    display: flex;
    flex-direction: column;
    gap: 12px;
}

.link-card {
    cursor: pointer;
}

.link-card:hover {
    border-color: var(--border-strong);
}

.link-card.active {
    border-color: #5b9dff;
    background: var(--card-active-bg);
}

.lc-title {
    font-size: 13px;
    font-weight: 600;
    color: var(--text-primary);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
}

.lc-url {
    font-size: 11.5px;
    color: var(--active-text);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
}

.lc-note,
.acc-note {
    font-size: 12px;
    color: var(--text-secondary);
    word-break: break-all;
}

.lc-actions {
    display: flex;
    align-items: center;
    gap: 8px;
    flex-wrap: wrap;
}

.account-card {
    background: var(--hover-bg);
}

.acc-actions {
    display: flex;
    align-items: center;
    justify-content: flex-end;
    gap: 4px;
    border-top: 1px solid var(--border-color);
    padding-top: 4px;
    margin-top: 2px;
}

.acc-row {
    display: flex;
    align-items: center;
    gap: 8px;
}

.acc-label {
    width: 34px;
    flex-shrink: 0;
    font-size: 12px;
    color: var(--text-secondary);
}

.acc-value {
    flex: 1;
    min-width: 0;
    font-size: 13px;
    color: var(--text-primary);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
}

.mono {
    font-family: var(--term-font);
}

.detail-empty {
    flex: 1;
    display: flex;
    flex-direction: column;
    align-items: center;
    justify-content: center;
    gap: 10px;
    color: var(--text-secondary);
}

.detail-empty p {
    margin: 0;
    font-size: 13px;
}

.browser-area {
    flex: 1;
    min-height: 0;
    display: flex;
    flex-direction: column;
}

.browser-frames {
    flex: 1;
    min-height: 0;
    position: relative;
}

.frame-wrap {
    position: absolute;
    inset: 0;
}

.frame-loading {
    position: absolute;
    inset: 0;
    display: flex;
    flex-direction: column;
    align-items: center;
    justify-content: center;
    gap: 12px;
    background: var(--panel-soft);
    color: var(--text-secondary);
    font-size: 12.5px;
}

.browser-frame {
    width: 100%;
    height: 100%;
    border: none;
    background: #fff;
}

.tunnel-list {
    display: flex;
    flex-direction: column;
    gap: 8px;
    max-height: 420px;
    overflow-y: auto;
}

.tunnel-item {
    display: flex;
    align-items: center;
    gap: 10px;
    padding: 8px 10px;
    border: 1px solid var(--border-color);
    border-radius: 6px;
    background: var(--hover-bg);
}

.tunnel-main {
    flex: 1;
    min-width: 0;
    display: flex;
    flex-direction: column;
    gap: 3px;
}

.tunnel-title {
    display: flex;
    align-items: center;
    gap: 8px;
    min-width: 0;
}

.tunnel-conn {
    font-size: 13px;
    font-weight: 600;
    color: var(--text-primary);
    flex-shrink: 0;
}

.tunnel-target {
    font-size: 11.5px;
    color: var(--text-secondary);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
}

.tunnel-url {
    font-size: 11.5px;
    color: var(--active-text);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
}

.tunnel-err {
    font-size: 11.5px;
    color: #f56c6c;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
}

.tunnel-actions {
    flex-shrink: 0;
    display: flex;
    gap: 4px;
}

.open-url-body {
    display: flex;
    flex-direction: column;
    gap: 14px;
}

.open-url-modes :deep(.el-radio-group) {
    display: flex;
    flex-wrap: wrap;
    gap: 4px;
}
</style>