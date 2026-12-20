<template>
    <el-config-provider :locale="zhCn">
        <el-splitter class="app-shell">
            <el-splitter-panel :min="120" :max="400" size="160px">
                <aside class="sidebar">
                    <div class="brand">
                        <img class="brand-logo" :src="logoUrl" alt="Spark" />
                        <span class="brand-name">Spark</span>
                        <span class="brand-sub">终端</span>
                    </div>
                    <nav class="nav">
                        <router-link v-for="item in menu" :key="item.path" :to="item.path" class="nav-item"
                            :class="{ active: route.path === item.path }">
                            <el-icon class="nav-icon">
                                <component :is="item.icon" />
                            </el-icon>
                            <span>{{ item.label }}</span>
                        </router-link>
                    </nav>
                    <div class="sidebar-foot">
                        <div class="foot-row">
                            <router-link to="/settings" class="foot-link" :class="{ active: route.path === '/settings' }">
                                <el-icon class="nav-icon">
                                    <Setting />
                                </el-icon>
                                <span>设置</span>
                            </router-link>
                            <button class="theme-toggle" :title="isDark ? '切换到亮色主题' : '切换到暗色主题'" @click="toggleTheme">
                                <el-icon class="nav-icon">
                                    <component :is="isDark ? Sunny : Moon" />
                                </el-icon>
                            </button>
                        </div>
                    </div>
                </aside>
            </el-splitter-panel>
            <el-splitter-panel :min="300">
                <main class="content">
                    <router-view v-slot="{ Component }">
                        <keep-alive :include="visibleCompNames">
                            <component :is="Component" />
                        </keep-alive>
                    </router-view>
                </main>
            </el-splitter-panel>
        </el-splitter>
        <!-- 页面内弹窗宿主（InputDialog / ConfirmDialog） -->
        <DialogHost />
        <!-- 新版本检查 / 下载弹窗 -->
        <UpdateDialog />
        <!-- AI 结果弹窗（终端助手 / 编辑器 / 文档助手共用） -->
        <AiResultDialog />
        <!-- 命令面板（Ctrl+Shift+P） -->
        <CommandPalette v-model="paletteVisible" />
    </el-config-provider>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { ElNotification } from 'element-plus'
import zhCn from 'element-plus/es/locale/lang/zh-cn'
import { useRoute, useRouter } from 'vue-router'
import { Window, Events } from '@wailsio/runtime'
import {
    Monitor,
    Connection,
    Link,
    Setting,
    Notebook,
    Collection,
    EditPen,
    Platform,
    Sunny,
    Moon,
    Promotion,
} from '@element-plus/icons-vue'
import DialogHost from './components/DialogHost.vue'
import UpdateDialog from './components/UpdateDialog.vue'
import AiResultDialog from './components/AiResultDialog.vue'
import CommandPalette from './components/CommandPalette.vue'
import { useShortcutsStore, eventToCombo } from './stores/shortcuts'
import { useSettingsStore } from './stores/settings'
import { useLocalTerminalStore } from './stores/localTerminal'
import { openDirInEditor, openFileInEditor } from './stores/remoteEditor'
import { makeLocalBackend, parentDir } from './utils/fileBackend'
import { ShellMenuService } from './utils/wails'
import { applyTheme, cacheTheme } from './utils/theme'
import { emit } from './utils/bus'
import { isAndroidApp } from './utils/platform'
import { checkForUpdates } from './utils/updateCheck'
import { installAnchorInterceptor } from './utils/openLink'
import logoUrl from './assets/logo.png'

const route = useRoute()
const router = useRouter()
const shortcuts = useShortcutsStore()
const settings = useSettingsStore()

const isDark = computed(() => settings.theme === 'dark')
const paletteVisible = ref(false)

async function toggleTheme() {
    try {
        await settings.setTheme(isDark.value ? 'light' : 'dark')
    } catch {
        // 持久化失败时也本地生效（不阻断切换）
        const next: 'dark' | 'light' = isDark.value ? 'light' : 'dark'
        applyTheme(next)
        cacheTheme(next)
    }
}

// 系统右键菜单 / 二次启动：打开本地终端（在指定目录）或编辑器（打开文件夹 / 文件）
async function handleLaunchRequest(req: { kind: string; path: string; isDir: boolean } | null) {
    if (!req || !req.path) return
    if (req.kind === 'terminal') {
        const store = useLocalTerminalStore()
        const dir = req.isDir ? req.path : parentDir(req.path, '/')
        store.addTab('', dir)
        await router.push('/local-terminal')
    } else if (req.kind === 'editor') {
        const backend = makeLocalBackend()
        if (req.isDir) {
            openDirInEditor(backend, req.path)
        } else {
            openFileInEditor(backend, { path: req.path })
        }
        await router.push('/remote-editor')
    }
}

const menu = computed(() => {
    const hidden = settings.hiddenMenuPaths
    const all = [
        ...(isAndroidApp() ? [] : [{ path: '/local-terminal', label: '本地终端', icon: Platform }]),
        { path: '/connections', label: '连接管理', icon: Connection },
        { path: '/terminal', label: 'SSH 终端', icon: Monitor },
        { path: '/ftp', label: 'FTP 文件', icon: Link },
        { path: '/rest', label: 'REST 请求', icon: Promotion },
        { path: '/documents', label: '文档管理', icon: Notebook },
        { path: '/sites', label: '站点管理', icon: Collection },
        { path: '/remote-editor', label: '编辑器', icon: EditPen },
    ]
    // 按设置里保存的顺序排列；未出现在顺序中的新菜单项排在最后（保持默认相对次序）
    const order = settings.menuOrderPaths
    const rank = new Map(order.map((p, i) => [p, i]))
    return all
        .filter((item) => !hidden.has(item.path))
        .sort(
            (a, b) =>
                (rank.get(a.path) ?? Number.MAX_SAFE_INTEGER) -
                (rank.get(b.path) ?? Number.MAX_SAFE_INTEGER),
        )
})

// 全部路由始终注册：隐藏菜单只影响侧边栏显示，不影响功能可用性（快捷键、SFTP 跳转等仍可使用）。
// keep-alive 固定缓存全部视图，避免切换隐藏状态时卸载正在使用的会话（终端/SFTP 连接等）。
const visibleCompNames = [
    'ConnectionsView',
    'TerminalView',
    'SftpView',
    'FtpView',
    'DocumentsView',
    'SitesView',
    'RemoteEditorView',
    'LocalTerminalView',
    'RestView',
    'SettingsView',
]

// 全局快捷键分发（输入框/终端等可输入区域不拦截；纯功能键 F1~F12 除外）
function onKeyDown(e: KeyboardEvent) {
    const t = e.target as HTMLElement | null
    const combo = eventToCombo(e)
    const isPureFunctionKey = !!combo && /^f(\d{1,2})$/.test(combo)
    // 命令面板快捷键在输入框 / 终端聚焦时也应可用
    const paletteKey = shortcuts.items.find((a) => a.id === 'ui.command-palette')?.key.toLowerCase() ?? ''
    const isPaletteKey = !!combo && combo === paletteKey
    if (t && (t.tagName === 'INPUT' || t.tagName === 'TEXTAREA' || t.isContentEditable) && !isPureFunctionKey && !isPaletteKey) {
        return
    }
    if (!combo) return
    const action = shortcuts.items.find((a) => a.key.toLowerCase() === combo)
    if (!action) return
    // 终端内快捷键由 TerminalPane 自己处理，这里只分发全局动作，
    // 避免在文件面板等非输入区域误拦截 Ctrl+C / Ctrl+V 等终端组合键
    const globalActions = new Set([
        'nav.local-terminal', 'nav.connections', 'nav.terminal', 'nav.ftp', 'nav.documents',
        'nav.sites', 'nav.editor', 'nav.rest', 'terminal.new', 'terminal.close',
        'panel.toggle', 'devtools.toggle', 'ui.command-palette',
    ])
    if (!globalActions.has(action.id)) return
    e.preventDefault()
    switch (action.id) {
        case 'ui.command-palette':
            paletteVisible.value = !paletteVisible.value
            break
        case 'nav.connections':
            router.push('/connections')
            break
        case 'nav.terminal':
            router.push('/terminal')
            break
        case 'nav.ftp':
            router.push('/ftp')
            break
        case 'nav.documents':
            router.push('/documents')
            break
        case 'nav.sites':
            router.push('/sites')
            break
        case 'nav.editor':
            router.push('/remote-editor')
            break
        case 'nav.rest':
            router.push('/rest')
            break
        case 'nav.local-terminal':
            router.push('/local-terminal')
            break
        case 'terminal.new':
            router.push('/terminal')
            emit('terminal:new')
            break
        case 'terminal.close':
            emit('terminal:close-tab')
            break
        case 'panel.toggle':
            emit('terminal:toggle-panel')
            break
        case 'devtools.toggle':
            Window.OpenDevTools()
            break
    }
}

onMounted(() => {
    shortcuts.load()
    settings.load().then(() => {
        // 远程数据库连不上时后端回退到本地库，这里显式告知，避免用户以为配置全丢了
        const dbWarn = settings.values['db.fallbackWarning']
        if (dbWarn) {
            void settings.set('db.fallbackWarning', '')
            ElNotification({
                title: '数据库回退提示',
                message: `本次已临时回退到本地数据库（配置/连接可能与预期不一致）：${dbWarn}`,
                type: 'warning',
                duration: 12000,
                showClose: true,
            })
        }
        // 数据库设置为准，覆盖启动时的本地缓存
        applyTheme(settings.theme)
        cacheTheme(settings.theme)
    })
    // Markdown 预览 / AI 回复里的 <a> 链接：拦下 WebView 内的默认导航，
    // 改按「编辑器链接打开方式」打开（否则会把整个应用页面顶掉）
    installAnchorInterceptor()
    window.addEventListener('keydown', onKeyDown)
    // 系统右键菜单打开：订阅二次启动事件，并取走首次启动暂存的请求
    Events.On('app:open', (evt: any) => {
        void handleLaunchRequest(evt?.data)
    })
    ShellMenuService.Consume()
        .then((req) => handleLaunchRequest(req))
        .catch(() => undefined)
    // 启动后延迟检查 GitHub 新版本：有新版时弹窗提示可点击下载更新。
    // 桌面端自动替换二进制并重启；安卓端下载 APK 后调起系统安装器。
    setTimeout(() => {
        void checkForUpdates(true)
    }, 1500)
})

onBeforeUnmount(() => {
    window.removeEventListener('keydown', onKeyDown)
})
</script>

<style scoped>
.app-shell {
    height: 100vh;
}

.sidebar {
    height: 100%;
    background: var(--sidebar-bg);
    display: flex;
    flex-direction: column;
}

.app-shell :deep(.el-splitter-bar__dragger:before) {
    background-color: var(--border-color);
}

.app-shell :deep(.el-splitter-bar:hover .el-splitter-bar__dragger:before) {
    background-color: var(--el-color-primary);
}

.app-shell :deep(.el-splitter-panel) {
    min-width: 0;
    overflow: hidden;
}

.brand {
    padding: 18px 16px 14px;
    display: flex;
    align-items: center;
    gap: 8px;
    border-bottom: 1px solid var(--border-color);
}

.brand-logo {
    width: 20px;
    height: 20px;
    border-radius: 4px;
    display: block;
    flex-shrink: 0;
}

.brand-name {
    font-size: 17px;
    font-weight: 700;
    letter-spacing: 0.5px;
}

.brand-sub {
    font-size: 11px;
    color: var(--text-secondary);
}

.nav {
    flex: 1;
    padding: 10px 8px;
    display: flex;
    flex-direction: column;
    gap: 2px;
}

.nav-item {
    display: flex;
    align-items: center;
    gap: 10px;
    padding: 9px 12px;
    border-radius: 6px;
    color: var(--text-secondary);
    text-decoration: none;
    font-size: 13px;
    transition: background 0.15s, color 0.15s;
}

.nav-item:hover {
    background: var(--hover-bg);
    color: var(--text-primary);
}

.nav-item.active {
    background: var(--active-bg);
    color: var(--active-text);
}

.nav-icon {
    font-size: 15px;
}

.sidebar-footer {
    padding: 12px 16px;
    font-size: 11px;
    color: var(--text-muted);
    border-top: 1px solid var(--border-color);
}

.sidebar-foot {
    padding: 8px;
    border-top: 1px solid var(--border-color);
}

.foot-row {
    display: flex;
    align-items: center;
    gap: 4px;
}

.foot-link {
    display: flex;
    align-items: center;
    gap: 10px;
    padding: 9px 12px;
    border-radius: 6px;
    color: var(--text-secondary);
    text-decoration: none;
    font-size: 13px;
    flex: 1;
    transition: background 0.15s, color 0.15s;
}

.foot-link:hover {
    background: var(--hover-bg);
    color: var(--text-primary);
}

.foot-link.active {
    background: var(--active-bg);
    color: var(--active-text);
}

/* 主题切换按钮：设置入口右侧的图标按钮 */
.theme-toggle {
    display: flex;
    align-items: center;
    justify-content: center;
    width: 32px;
    height: 32px;
    flex-shrink: 0;
    border: none;
    border-radius: 6px;
    background: transparent;
    color: var(--text-secondary);
    cursor: pointer;
    transition: background 0.15s, color 0.15s;
}

.theme-toggle:hover {
    background: var(--hover-bg);
    color: var(--text-primary);
}

.content {
    height: 100%;
    min-width: 0;
    display: flex;
    flex-direction: column;
}
</style>