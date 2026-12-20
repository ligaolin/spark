<template>
    <div ref="rootRef" class="file-panel" :class="{ 'drop-target': dragDepth > 0 }" data-file-drop-target="1"
        :data-file-panel-id="panelId" tabindex="0" @mousedown="focusPanel" @keydown="onPanelKeydown"
        @dragenter="onDragEnter" @dragover="onDragOver" @dragleave="onDragLeave"
        @drop="onDrop" @contextmenu.prevent="onBlankContext">
        <div class="panel-head">
            <span class="panel-title">{{ title }}</span>
            <span v-if="loading" class="panel-loading">
                <el-icon class="is-loading">
                    <Loading />
                </el-icon>
            </span>
            <slot name="head"></slot>
        </div>

        <div class="path-bar">
            <el-button size="small" text @click="goUp" :disabled="isRoot" title="上级目录">
                <el-icon>
                    <Top />
                </el-icon>
            </el-button>
            <el-button size="small" text @click="goHome" title="主目录">
                <el-icon>
                    <House />
                </el-icon>
            </el-button>
            <el-button size="small" text @click="refresh" title="刷新">
                <el-icon>
                    <Refresh />
                </el-icon>
            </el-button>
            <el-button size="small" text :class="{ active: showSearch }" :title="showSearch ? '切回文件列表' : '搜索（文件名 / 文件内容）'"
                @click="toggleSearch">
                <el-icon>
                    <Search />
                </el-icon>
            </el-button>
            <!-- 收藏：对应本面板（远程=服务器目录，本地=本机目录），与导航按钮同行 -->
            <el-popover v-if="favKey !== undefined" placement="bottom-start" :width="270" trigger="click">
                <template #reference>
                    <el-button size="small" text :title="props.backend.kind === 'local' ? '收藏的本地目录' : '收藏的远程目录'">
                        <el-icon class="fav-star" :class="{ active: favorites.length > 0 }">
                            <Star />
                        </el-icon>
                    </el-button>
                </template>
                <div class="fav-panel">
                    <div class="fav-head">
                        <span class="fav-title">
                            {{ props.backend.kind === 'local' ? '收藏的本地目录' : '收藏的远程目录' }}
                        </span>
                        <el-button size="small" text type="primary" @click="addFavorite">
                            ＋ 收藏当前目录
                        </el-button>
                    </div>
                    <div class="fav-list">
                        <div v-for="f in favorites" :key="f.id" class="fav-item">
                            <span class="fav-path" :title="f.path" @click="jumpFavorite(f)">{{ f.path }}</span>
                            <el-icon class="fav-del" @click="deleteFavorite(f)">
                                <Close />
                            </el-icon>
                        </div>
                        <div v-if="favorites.length === 0" class="fav-empty">
                            暂无收藏<br />点击"＋ 收藏当前目录"
                        </div>
                    </div>
                </div>
            </el-popover>
            <el-input v-model="pathInput" class="path-input" size="small" @keyup.enter="cd(pathInput)"
                @blur="pathInput = currentPath" :placeholder="placeholder" />
        </div>

        <div v-show="showSearch" class="table-wrap search-wrap">
            <SearchPanel ref="searchRef" :backend="backend" @pick="onSearchPick" />
        </div>
        <div v-show="!showSearch" ref="tableWrapRef" class="table-wrap file-table" @mousedown="onTableMouseDown">
            <!-- 虚拟滚动文件列表：只渲染可视区域内的行，大目录（数万项）也不卡顿 -->
            <div class="vtable">
                <div class="vheader">
                    <div class="vcell vcol-name">名称</div>
                    <div class="vcell vcol-size">大小</div>
                    <div class="vcell vcol-time">修改时间</div>
                    <div v-if="showMode" class="vcell vcol-mode">权限</div>
                </div>
                <div ref="vlistRef" class="vlist" @scroll.passive="onVScroll">
                    <div class="vlist-phantom" :style="{ height: totalHeight + 'px' }"></div>
                    <div class="vlist-viewport" :style="{ transform: `translateY(${offsetY}px)` }">
                        <div v-for="row in visibleEntries" :key="row.path" class="vrow" :data-path="row.path"
                            :class="rowClassName({ row })"
                            @click="onRowClick(row, $event)" @dblclick="onDblClick(row)"
                            @contextmenu="onRowContext(row, null, $event)">
                            <div class="vcell vcol-name">
                                <span class="entry-name" :class="{ renaming: renamingPath === row.path }"
                                    :draggable="renamingPath !== row.path" :title="dragHint"
                                    @dragstart="onDragStart($event, row)" @dragover="onRowDragOver($event, row)"
                                    @dragleave="onRowDragLeave($event, row)" @drop="onRowDrop($event, row)">
                                    <el-icon v-if="row.isDir" color="#e6c06c">
                                        <Folder />
                                    </el-icon>
                                    <el-icon v-else-if="row.symlink" color="var(--active-text)">
                                        <Link />
                                    </el-icon>
                                    <el-icon v-else color="var(--text-secondary)">
                                        <Document />
                                    </el-icon>
                                    <el-input v-if="renamingPath === row.path" :ref="setRenameInputRef"
                                        v-model="renameDraft" size="small" class="rename-input"
                                        @click.stop @mousedown.stop @dblclick.stop @keyup.enter="onRenameEnter"
                                        @keyup.esc="cancelRename" @blur="commitRename" />
                                    <span v-else class="name-text" :title="row.name">{{ row.name }}</span>
                                    <el-tag v-if="row.symlink" size="small" type="info" class="link-tag">链接</el-tag>
                                </span>
                            </div>
                            <div class="vcell vcol-size mono dim">
                                {{ row.isDir ? (dirSizes[row.path] !== undefined ? formatSize(dirSizes[row.path]) : '-') : formatSize(row.size) }}
                            </div>
                            <div class="vcell vcol-time dim">{{ formatTime(row.modTime) }}</div>
                            <div v-if="showMode" class="vcell vcol-mode mono dim">{{ row.mode }}</div>
                        </div>
                    </div>
                    <div v-if="entries.length === 0" class="vempty">空目录</div>
                </div>
            </div>
            <!-- 框选矩形覆盖层 -->
            <div v-if="boxSelecting" class="box-select-overlay" :style="boxStyle"></div>
        </div>

        <div class="panel-foot">
            <slot name="actions" :selected="selected" :selectedRows="selectedRows" :currentPath="currentPath" />
            <span v-if="multiSelect && selectedRows.length > 0" class="sel-info">
                已选 <b>{{ selectedRows.length }}</b> 项（点击可取消）
            </span>
            <span v-else-if="selected" class="sel-info">
                已选：<b>{{ selected.name }}</b>
            </span>
        </div>

        <ContextMenu v-model="ctxVisible" :x="ctxX" :y="ctxY" :items="ctxItems" @pick="onCtxPick" />

        <!-- 弹出式文本编辑器：仅非文档式（dockEditor=false）时使用 -->
        <TextEditor v-if="!props.dockEditor" ref="editorRef" />

        <PermissionDialog v-model="permVisible" :path="permPath" :mode="permMode" :is-dir="permIsDir"
            :owner="permOwner" :users="permOwnerUsers" :owner-loading="permOwnerLoading" @apply="onPermApply" />

        <!-- 图片 / PDF 预览 -->
        <FilePreviewDialog v-model="previewVisible" :title="previewTitle" :src="previewSrc" :kind="previewKind" />

        <!-- 镜像同步：本地目录 ↔ 当前远程目录 -->
        <MirrorSyncDialog v-if="props.backend.compareMirror" v-model="mirrorVisible"
            :backend="props.backend" :remote-dir="mirrorRemoteDir" :session-id="props.sessionId"
            :transfer-kind="props.transferKind" :transfer-scope="props.transferScope"
            @done="refresh" />

        <!-- 服务器间直传 -->
        <ServerRelayDialog v-if="props.backend.relayTo" v-model="relayVisible" :src-path="relayEntry.path"
            :src-name="relayEntry.name" :is-dir="relayEntry.isDir" :backend="props.backend"
            :session-id="props.sessionId" :exclude-conn-id="props.favKey" @done="refresh" />

        <!-- 批量重命名 -->
        <BatchRenameDialog v-model="batchRenameVisible" :names="batchRenameNames"
            :existing-names="entries.map((e) => e.name)" @apply="applyBatchRename" />
    </div>
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { ElMessage } from 'element-plus'
import {
    Top,
    House,
    Refresh,
    Loading,
    Folder,
    Document,
    Link,
    FolderAdd,
    Upload,
    Download,
    Edit,
    EditPen,
    Delete,
    Lock,
    FolderOpened,
    Star,
    Close,
    Search,
    CopyDocument,
    DocumentCopy,
    Box,
    Scissor,
    Files,
    Odometer,
    Connection,
    Promotion,
} from '@element-plus/icons-vue'
import ContextMenu from './ContextMenu.vue'
import type { CtxItem } from './ContextMenu.vue'
import TextEditor from './TextEditor.vue'
import SearchPanel from './SearchPanel.vue'
import PermissionDialog from './PermissionDialog.vue'
import FilePreviewDialog from './FilePreviewDialog.vue'
import MirrorSyncDialog from './MirrorSyncDialog.vue'
import ServerRelayDialog from './ServerRelayDialog.vue'
import BatchRenameDialog from './BatchRenameDialog.vue'
import { FavoriteService, makeFavorite } from '../utils/wails'
import type { Favorite, OSUser } from '../utils/wails'
import { Clipboard } from '@wailsio/runtime'
import { showInputDialog, showConfirmDialog } from '../utils/dialog'
import { registerDropPanel } from '../utils/externalDrop'
import type { DropPayload, FileEntry, PanelAction, SearchResult } from '../types'
import { formatSize, formatTime } from '../types'
import { joinPath, parentDir, uniqueName, type FileBackend } from '../utils/fileBackend'
import { fileClipboard } from '../utils/fileClipboard'
import { useTransfersStore, type TransferKind, type TransferOp } from '../stores/transfers'
import { notifyScope } from '../utils/transferNotify'

const props = defineProps<{
    backend: FileBackend
    title: string
    placeholder?: string
    showMode?: boolean
    // 是否已连接远程（未连接时禁用上传/下载等菜单项）
    connected?: boolean
    // 收藏键：本地面板传 0；远程面板传连接 ID（不传则显示收藏入口）
    favKey?: number
    // 启用复选框多选（用于批量上传）
    multiSelect?: boolean
    // 文档式编辑器：开启后文件不在弹出窗中编辑，改为发 action（open-file /
    // open-in-editor）交给父组件的编辑板块处理
    dockEditor?: boolean
    // 传输任务归属（用于进度条与提示按页面隔离）；不传则不显示进度任务
    transferKind?: TransferKind
    transferScope?: string
    sessionId?: string
}>()

const emit = defineEmits<{
    (e: 'drop', payload: DropPayload): void
    (e: 'action', payload: PanelAction): void
}>()

// 面板唯一 id：用于外部拖放（files:dropped 事件）定位落点所在的面板
let panelSeq = 0
const panelId = `fp-${Date.now()}-${++panelSeq}`
let unregisterDrop: (() => void) | null = null

// 外部拖入（资源管理器文件 / 目录，绝对路径由 Wails 原生层转发）
function handleExternalFiles(paths: string[]) {
    if (!paths.length) return
    emit('drop', { source: 'files', paths })
}

// 收藏（本面板对应：本地 = 本机目录，远程 = 服务器目录）
const favorites = ref<Favorite[]>([])

async function loadFavorites() {
    const key = props.favKey ?? 0
    const kind = props.backend.kind === 'local' ? 'local' : 'remote'
    if (kind === 'remote' && key === 0) {
        favorites.value = []
        return
    }
    try {
        favorites.value = (await FavoriteService.List(kind, key)) ?? []
    } catch (e: any) {
        ElMessage.error(`加载收藏失败：${e?.message || e}`)
    }
}

watch(
    () => [props.favKey, props.backend.kind] as const,
    () => loadFavorites(),
    { immediate: true },
)

async function addFavorite() {
    const key = props.favKey ?? 0
    const kind = props.backend.kind === 'local' ? 'local' : 'remote'
    if (kind === 'remote' && key === 0) {
        ElMessage.warning('请先选择连接')
        return
    }
    const path = currentPath.value
    if (!path) {
        ElMessage.warning('请先进入要收藏的目录')
        return
    }
    try {
        await FavoriteService.Create(makeFavorite({ kind, connectionId: key, path }))
        ElMessage.success(`已收藏 ${path}`)
        await loadFavorites()
    } catch (e: any) {
        ElMessage.error(e?.message || String(e))
    }
}

async function jumpFavorite(f: Favorite) {
    if (props.backend.kind === 'remote' && !props.connected) {
        ElMessage.warning('请先连接远程服务器')
        return
    }
    await cd(f.path)
}

async function deleteFavorite(f: Favorite) {
    const ok = await showConfirmDialog('删除收藏', `确定删除收藏「${f.path}」？`, true, '删除')
    if (!ok) return
    try {
        await FavoriteService.Delete(f.id)
        await loadFavorites()
    } catch (e: any) {
        ElMessage.error(`删除失败：${e?.message || e}`)
    }
}

const currentPath = ref('')
const pathInput = ref('')
const entries = ref<FileEntry[]>([])
// 虚拟滚动：固定行高，只渲染可视区域附近的行（大目录不再一次性创建大量 DOM）
const ROW_HEIGHT = 28
const OVERSCAN = 8
const vlistRef = ref<HTMLElement>()
const scrollTop = ref(0)
const viewportHeight = ref(400)
let vlistObserver: ResizeObserver | null = null
const totalHeight = computed(() => entries.value.length * ROW_HEIGHT)
const visibleStart = computed(() => Math.max(0, Math.floor(scrollTop.value / ROW_HEIGHT) - OVERSCAN))
const visibleEntries = computed(() => {
    if (entries.value.length === 0) return []
    const count = Math.ceil(viewportHeight.value / ROW_HEIGHT) + OVERSCAN * 2
    return entries.value.slice(visibleStart.value, visibleStart.value + count)
})
const offsetY = computed(() => visibleStart.value * ROW_HEIGHT)

function onVScroll(e: Event) {
    scrollTop.value = (e.target as HTMLElement).scrollTop
}
// 手动「计算大小」得到的目录总大小（path -> bytes），仅当前目录列表内有效
const dirSizes = ref<Record<string, number>>({})
const loading = ref(false)
const selected = ref<FileEntry | null>(null)
const selectedRows = ref<FileEntry[]>([])
const rootRef = ref<HTMLElement>()

// 行内重命名（VSCode 式）：正在编辑的行路径与输入内容
const renamingPath = ref('')
const renameDraft = ref('')
const renameInputRef = ref<{ focus: () => void; select?: () => void } | null>(null)

function setRenameInputRef(el: any) {
    renameInputRef.value = el
}

// 编辑器 / 搜索
const editorRef = ref<InstanceType<typeof TextEditor>>()
const searchRef = ref<InstanceType<typeof SearchPanel>>()
const showSearch = ref(false)

function openEditor(file: { path: string; name: string }, lineNo?: number) {
    if (props.dockEditor) {
        emit('action', {
            action: 'open-file',
            entry: { path: file.path, name: file.name, isDir: false },
        })
        return
    }
    editorRef.value?.open(props.backend, file, lineNo)
}

// 图片 / PDF 预览
const previewVisible = ref(false)
const previewSrc = ref('')
const previewTitle = ref('')
const previewKind = ref<'image' | 'pdf'>('image')

// 镜像同步（本地 ↔ 远程目录）
const mirrorVisible = ref(false)
const mirrorRemoteDir = ref('')

// 服务器间直传（SFTP → 另一台已保存的服务器）
const relayVisible = ref(false)
const relayEntry = ref<{ path: string; name: string; isDir: boolean }>({ path: '', name: '', isDir: false })

const IMAGE_EXTS = ['png', 'jpg', 'jpeg', 'gif', 'webp', 'bmp', 'svg', 'ico', 'avif']
const PREVIEW_MIME: Record<string, string> = {
    png: 'image/png',
    jpg: 'image/jpeg',
    jpeg: 'image/jpeg',
    gif: 'image/gif',
    webp: 'image/webp',
    bmp: 'image/bmp',
    svg: 'image/svg+xml',
    ico: 'image/x-icon',
    avif: 'image/avif',
    pdf: 'application/pdf',
}

function fileExt(name: string): string {
    const dot = name.lastIndexOf('.')
    return dot > 0 ? name.slice(dot + 1).toLowerCase() : ''
}

function previewKindOf(name: string): 'image' | 'pdf' | '' {
    const ext = fileExt(name)
    if (IMAGE_EXTS.includes(ext)) return 'image'
    if (ext === 'pdf') return 'pdf'
    return ''
}

function canPreview(entry: FileEntry | null): boolean {
    return !!entry && !entry.isDir && !!previewKindOf(entry.name) && !!props.backend.readBinary
}

async function previewFile(entry: FileEntry) {
    const kind = previewKindOf(entry.name)
    if (!kind || !props.backend.readBinary) return
    const tip = ElMessage({ message: `正在加载「${entry.name}」…`, type: 'info', duration: 0 })
    try {
        const b64 = await props.backend.readBinary(entry.path)
        const mime = PREVIEW_MIME[fileExt(entry.name)] || 'application/octet-stream'
        previewKind.value = kind
        previewSrc.value = `data:${mime};base64,${b64}`
        previewTitle.value = entry.name
        previewVisible.value = true
    } catch (e: any) {
        ElMessage.error(`预览失败：${e?.message || e}`)
    } finally {
        tip.close()
    }
}

// 切换内嵌搜索面板：再次点击切回文件列表（VS Code 式），不再弹窗
async function toggleSearch() {
    if (showSearch.value) {
        showSearch.value = false
        return
    }
    if (props.backend.kind === 'remote' && props.connected === false) {
        ElMessage.warning('请先连接远程服务器')
        return
    }
    let dir = currentPath.value
    if (!dir) {
        try {
            dir = await props.backend.home()
        } catch {
            /* ignore */
        }
    }
    if (!dir) {
        ElMessage.warning('请先进入目录')
        return
    }
    showSearch.value = true
    await nextTick()
    searchRef.value?.open(dir)
}

function onSearchPick(r: SearchResult) {
    if (r.isDir) {
        showSearch.value = false
        void cd(r.path)
    } else {
        openEditor({ path: r.path, name: r.name }, r.lineNo)
    }
}

// 拖拽高亮状态（用计数器避免子元素间移动时闪烁）
const dragDepth = ref(0)
// 当前悬停的可放置目录路径（用于高亮该目录行）
const dropTargetPath = ref('')

// 框选（拉框多选）状态
const tableWrapRef = ref<HTMLElement>()
const boxSelecting = ref(false)
const boxStart = ref({ x: 0, y: 0 })
const boxCurrent = ref({ x: 0, y: 0 })
// 框选预览结果（非响应式，仅在 mouseup 提交时转为 selectedRows）
let boxPreview: FileEntry[] = []
let boxAdditive = false
let boxRaf = 0

const boxStyle = computed(() => {
    const x1 = boxStart.value.x
    const y1 = boxStart.value.y
    const x2 = boxCurrent.value.x
    const y2 = boxCurrent.value.y
    return {
        left: `${Math.min(x1, x2)}px`,
        top: `${Math.min(y1, y2)}px`,
        width: `${Math.abs(x2 - x1)}px`,
        height: `${Math.abs(y2 - y1)}px`,
    }
})

const dragHint = computed(() =>
    props.backend.kind === 'local'
        ? '拖到右侧远程面板上传，或拖到本面板目录内移动'
        : '拖到左侧本地面板下载，或拖到本面板目录内移动',
)

// 本面板接受的数据类型
const mimeLocal = 'application/x-spark-local'
const mimeRemote = 'application/x-spark-remote'

function hasRelevantData(e: DragEvent): boolean {
    const types = e.dataTransfer?.types || []
    if (props.backend.kind === 'local') {
        return types.includes(mimeRemote)
    }
    // 远程面板：接受内部本地条目 + 操作系统文件
    return types.includes(mimeLocal) || types.includes('Files')
}

function onDragStart(e: DragEvent, row: FileEntry) {
    const mime = props.backend.kind === 'local' ? mimeLocal : mimeRemote
    // 拖拽的条目属于多选集合时，携带整个多选集合一起传输；否则只带当前条目
    let entries: { path: string; name: string; isDir: boolean }[]
    if (props.multiSelect && selectedRows.value.some((r) => r.path === row.path)) {
        entries = selectedRows.value.map((r) => ({ path: r.path, name: r.name, isDir: r.isDir }))
    } else {
        entries = [{ path: row.path, name: row.name, isDir: row.isDir }]
    }
    e.dataTransfer?.setData(mime, JSON.stringify(entries))
    if (e.dataTransfer) {
        // 允许复制（跨面板传输）与移动（同面板拖入目录）两种放置效果
        e.dataTransfer.effectAllowed = 'copyMove'
    }
}

function onDragEnter(e: DragEvent) {
    if (hasRelevantData(e)) {
        dragDepth.value++
    }
}

function onDragOver(e: DragEvent) {
    if (hasRelevantData(e)) {
        e.preventDefault()
        if (e.dataTransfer) {
            e.dataTransfer.dropEffect = 'copy'
        }
    }
}

function onDragLeave() {
    dragDepth.value = Math.max(0, dragDepth.value - 1)
}

// 解析拖拽负载中的条目数组（内部面板条目均以数组序列化）
function readEntries(dt: DataTransfer, mime: string): { path: string; name: string; isDir: boolean }[] {
    const raw = dt.getData(mime)
    if (!raw) return []
    try {
        const parsed = JSON.parse(raw)
        return Array.isArray(parsed) ? parsed : [parsed]
    } catch {
        return []
    }
}

function onDrop(e: DragEvent) {
    dragDepth.value = 0
    handleDrop(e, undefined)
}

// 目录行上的拖拽：判断是同面板移动还是跨面板传输
function rowRelevantData(e: DragEvent): 'move' | 'copy' | null {
    const types = e.dataTransfer?.types || []
    const own = props.backend.kind === 'local' ? mimeLocal : mimeRemote
    const other = props.backend.kind === 'local' ? mimeRemote : mimeLocal
    if (types.includes(own)) return 'move'
    if (props.backend.kind === 'local') {
        return types.includes(other) ? 'copy' : null
    }
    return types.includes(other) || types.includes('Files') ? 'copy' : null
}

function onRowDragOver(e: DragEvent, row: FileEntry) {
    if (!row.isDir) return
    const kind = rowRelevantData(e)
    if (!kind) return
    e.preventDefault()
    e.stopPropagation()
    if (e.dataTransfer) {
        e.dataTransfer.dropEffect = kind === 'move' ? 'move' : 'copy'
    }
    dropTargetPath.value = row.path
}

function onRowDragLeave(e: DragEvent, row: FileEntry) {
    if (dropTargetPath.value === row.path) {
        dropTargetPath.value = ''
    }
}

function onRowDrop(e: DragEvent, row: FileEntry) {
    if (!row.isDir) return
    const kind = rowRelevantData(e)
    if (!kind) return
    e.preventDefault()
    e.stopPropagation()
    dragDepth.value = 0
    dropTargetPath.value = ''
    if (kind === 'move') {
        void moveToDir(e, row.path)
    } else {
        handleDrop(e, row.path)
    }
}

// 归一化路径用于比较（折叠分隔符、去末尾分隔符，统一为 /）
function normPath(p: string): string {
    return p.replace(/[\\/]+$/, '').replace(/[\\/]/g, '/')
}

// 判断 target 是否等于 base 或位于 base 之下（分隔符无关，兼容 Windows/POSIX）
function isDescendantOrSelf(target: string, base: string): boolean {
    const t = normPath(target)
    const b = normPath(base)
    if (t === b) return true
    return t.startsWith(b + '/')
}

// 同面板移动：把条目拖到某个目录内（改名/移动）
async function moveToDir(e: DragEvent, targetDir: string) {
    const dt = e.dataTransfer
    if (!dt) return
    const mime = props.backend.kind === 'local' ? mimeLocal : mimeRemote
    const entries = readEntries(dt, mime)
    if (!entries.length) return
    const sep = props.backend.sep
    // 过滤非法移动：
    //  - 目录不能移动到其自身或其子目录内
    //  - 已在目标目录内的条目跳过（无操作）
    const valid: { path: string; name: string; target: string }[] = []
    let skipped = 0
    for (const en of entries) {
        if (en.isDir && isDescendantOrSelf(targetDir, en.path)) {
            skipped++
            continue
        }
        const target = joinPath(targetDir, en.name, sep)
        if (normPath(target) === normPath(en.path)) {
            skipped++
            continue
        }
        valid.push({ path: en.path, name: en.name, target })
    }
    if (valid.length === 0) {
        ElMessage.warning('所选条目已在目标目录中，或不能移动到自身/子目录')
        return
    }
    let ok = 0
    const failed: string[] = []
    for (const en of valid) {
        try {
            await props.backend.rename(en.path, en.target)
            ok++
        } catch (err: any) {
            failed.push(en.name)
            ElMessage.error(`移动 ${en.name} 失败：${err?.message || err}`)
        }
    }
    if (failed.length === 0) {
        ElMessage.success(skipped ? `已移动 ${ok} 项（跳过 ${skipped} 项）` : `已移动 ${ok} 项到 ${targetDir}`)
    } else {
        ElMessage.error(`移动完成：成功 ${ok} 项，失败 ${failed.length} 项（${failed.slice(0, 3).join('、')}）`)
    }
    await refresh()
}

// 统一的跨面板放置处理；targetDir 缺省为面板当前目录
function handleDrop(e: DragEvent, targetDir?: string) {
    if (!hasRelevantData(e)) return
    e.preventDefault()
    const dt = e.dataTransfer
    if (!dt) return

    if (props.backend.kind === 'local') {
        const entries = readEntries(dt, mimeRemote)
        if (entries.length) {
            emit('drop', { source: 'remote', entries, targetDir })
        }
        return
    }

    // 远程面板
    const localEntries = readEntries(dt, mimeLocal)
    if (localEntries.length) {
        emit('drop', { source: 'local', entries: localEntries, targetDir })
        return
    }
    // 操作系统文件（资源管理器拖入）：HTML5 拿不到路径时静默等待 Wails 原生
    // 拖放（EnableFileDrop）通过 files:dropped 事件补送绝对路径（见 externalDrop）
    const paths: string[] = []
    const files = dt.files
    for (let i = 0; i < files.length; i++) {
        const f = files[i] as File & { path?: string }
        if (f.path) {
            paths.push(f.path)
        }
    }
    if (paths.length > 0) {
        emit('drop', { source: 'files', paths, targetDir })
    }
}

// ---------- 框选（拉框多选） ----------

function selectionRect() {
    const x1 = boxStart.value.x
    const y1 = boxStart.value.y
    const x2 = boxCurrent.value.x
    const y2 = boxCurrent.value.y
    return {
        left: Math.min(x1, x2),
        right: Math.max(x1, x2),
        top: Math.min(y1, y2),
        bottom: Math.max(y1, y2),
    }
}

function intersects(
    r: { left: number; right: number; top: number; bottom: number },
    s: { left: number; right: number; top: number; bottom: number },
): boolean {
    return !(r.right < s.left || r.left > s.right || r.bottom < s.top || r.top > s.bottom)
}

// 从空白区域按下左键启动框选（点在行/表头/滚动条上时不启动）
function onTableMouseDown(e: MouseEvent) {
    if (!props.multiSelect) return
    if (e.button !== 0) return
    const target = e.target as HTMLElement
    if (target.closest('.vrow')) return
    if (target.closest('.vheader')) return
    if (target.closest('.el-scrollbar__bar')) return
    // 点在列表原生滚动条上时不启动框选
    if (vlistRef.value) {
        const lr = vlistRef.value.getBoundingClientRect()
        if (e.clientX >= lr.left + vlistRef.value.clientWidth) return
    }
    const wrap = tableWrapRef.value
    if (!wrap) return

    const rect = wrap.getBoundingClientRect()
    boxStart.value = { x: e.clientX - rect.left, y: e.clientY - rect.top }
    boxCurrent.value = { x: e.clientX - rect.left, y: e.clientY - rect.top }
    boxSelecting.value = true
    boxAdditive = e.ctrlKey || e.metaKey
    boxPreview = []
    e.preventDefault()
    document.body.style.userSelect = 'none'
    window.addEventListener('mousemove', onBoxMove)
    window.addEventListener('mouseup', onBoxUp)
}

function onBoxMove(e: MouseEvent) {
    if (!boxSelecting.value) return
    const wrap = tableWrapRef.value
    if (!wrap) return
    const rect = wrap.getBoundingClientRect()
    boxCurrent.value = { x: e.clientX - rect.left, y: e.clientY - rect.top }
    if (boxRaf) return
    boxRaf = requestAnimationFrame(() => {
        boxRaf = 0
        updateBoxPreview()
    })
}

function updateBoxPreview() {
    const wrap = tableWrapRef.value
    if (!wrap) return
    const rows = Array.from(wrap.querySelectorAll<HTMLElement>('.vrow'))
    const wrapRect = wrap.getBoundingClientRect()
    const sel = selectionRect()
    const preview: FileEntry[] = []
    const byPath = new Map(entries.value.map((e) => [e.path, e]))
    rows.forEach((rowEl) => {
        const r = rowEl.getBoundingClientRect()
        const rowBox = {
            left: r.left - wrapRect.left,
            right: r.right - wrapRect.left,
            top: r.top - wrapRect.top,
            bottom: r.bottom - wrapRect.top,
        }
        const hit = intersects(rowBox, sel)
        rowEl.classList.toggle('is-box-preview', hit)
        const entry = byPath.get(rowEl.dataset.path || '')
        if (hit && entry) preview.push(entry)
    })
    boxPreview = preview
}

function onBoxUp() {
    if (!boxSelecting.value) return
    boxSelecting.value = false
    window.removeEventListener('mousemove', onBoxMove)
    window.removeEventListener('mouseup', onBoxUp)
    document.body.style.userSelect = ''
    if (boxRaf) {
        cancelAnimationFrame(boxRaf)
        boxRaf = 0
    }
    updateBoxPreview() // 用最终框选范围刷新一次
    commitBoxSelection()
}

function commitBoxSelection() {
    const wrap = tableWrapRef.value
    if (wrap) {
        wrap.querySelectorAll<HTMLElement>('.vrow.is-box-preview').forEach((el) => {
            el.classList.remove('is-box-preview')
        })
    }
    const boxed = boxPreview
    boxPreview = []
    if (boxed.length === 0) {
        // 点击空白处或框选区域未覆盖任何条目：清空多选（Ctrl 按住则保持不变）
        if (!boxAdditive) {
            selectedRows.value = []
            selected.value = null
        }
        return
    }

    if (boxAdditive) {
        // Ctrl/Cmd 框选：并入现有选择
        const map = new Map(selectedRows.value.map((r) => [r.path, r]))
        for (const it of boxed) {
            if (!map.has(it.path)) map.set(it.path, it)
        }
        selectedRows.value = Array.from(map.values())
    } else {
        selectedRows.value = boxed
    }
    // 同步单选引用（父组件在无多选时回退使用 selected）
    selected.value = boxed[boxed.length - 1] ?? null
}

function clearBoxSelect() {
    if (boxSelecting.value) {
        boxSelecting.value = false
        window.removeEventListener('mousemove', onBoxMove)
        window.removeEventListener('mouseup', onBoxUp)
        document.body.style.userSelect = ''
    }
    const wrap = tableWrapRef.value
    if (wrap) {
        wrap.querySelectorAll<HTMLElement>('.vrow.is-box-preview').forEach((el) => {
            el.classList.remove('is-box-preview')
        })
    }
    boxPreview = []
}

const isRoot = computed(() => {
    const p = currentPath.value
    if (!p) return true
    // 到达根目录时 parentDir 返回自身（如 /、C:/）
    return parentDir(p, props.backend.sep) === p
})

// 右键菜单状态
const ctxVisible = ref(false)
const ctxX = ref(0)
const ctxY = ref(0)
const ctxItems = ref<(CtxItem | 'divider')[]>([])
const ctxEntry = ref<FileEntry | null>(null)

const linked = computed(() => props.connected !== false)

const transfers = useTransfersStore()

// ---------- 键盘：F2 重命名 / Ctrl+C 复制 / Ctrl+X 剪切 / Ctrl+V 粘贴 ----------

function focusPanel(e: MouseEvent) {
    const t = e.target as HTMLElement | null
    if (t?.closest('input, textarea, .el-select, .el-button, [contenteditable="true"]')) return
    rootRef.value?.focus({ preventScroll: true })
}

function onPanelKeydown(e: KeyboardEvent) {
    const t = e.target as HTMLElement | null
    if (t && (t.tagName === 'INPUT' || t.tagName === 'TEXTAREA' || t.isContentEditable)) return

    if (e.key === 'F2') {
        e.preventDefault()
        e.stopPropagation()
        void rename()
        return
    }
    if (!(e.ctrlKey || e.metaKey) || e.altKey || e.shiftKey) return
    const k = e.key.toLowerCase()
    if (k === 'c') {
        e.preventDefault()
        e.stopPropagation()
        copySelected(false)
    } else if (k === 'x') {
        e.preventDefault()
        e.stopPropagation()
        copySelected(true)
    } else if (k === 'v') {
        e.preventDefault()
        e.stopPropagation()
        void paste()
    }
}

function copySelected(cut: boolean) {
    const entry = selected.value
    if (!entry) return
    fileClipboard.value = {
        path: entry.path,
        name: entry.name,
        isDir: entry.isDir,
        cut,
        scope: props.backend.scope,
    }
    ElMessage.success(cut ? `已剪切：${entry.name}` : `已复制：${entry.name}`)
}

async function copyText(text: string, what: string) {
    try {
        await Clipboard.SetText(text)
        ElMessage.success(`已复制${what}：${text}`)
    } catch (e: any) {
        ElMessage.error(`复制${what}失败：${e?.message || e}`)
    }
}

function canPaste(): boolean {
    const c = fileClipboard.value
    return !!c && !!props.backend.copy && c.scope === props.backend.scope
}

async function paste() {
    const c = fileClipboard.value
    if (!c) return
    if (c.scope !== props.backend.scope) {
        ElMessage.warning('不能跨服务器 / 连接粘贴，请在同一文件面板内操作')
        return
    }
    const dir = currentPath.value
    if (!dir) return
    const sameDir = parentDir(c.path, props.backend.sep) === dir
    if (c.cut && sameDir) {
        ElMessage.info('已在该目录中')
        return
    }
    if (!c.cut && !props.backend.copy) {
        ElMessage.warning('当前面板不支持复制')
        return
    }
    const targetName = uniqueName(entries.value.map((e) => e.name), c.name)
    const target = joinPathSafe(dir, targetName, props.backend.sep)
    const cut = c.cut
    // 远程复制（粘贴）登记为传输任务：大文件也能在传输面板看到进度和结果；
    // 同盘移动只是重命名，不产生字节传输，无需记录
    const taskKey =
        !cut && props.transferKind && props.transferScope && props.sessionId
            ? transfers.start({
                kind: props.transferKind,
                scope: props.transferScope,
                sessionId: props.sessionId,
                op: 'copy',
                label: `复制 ${c.name}`,
                fileTotal: 1,
            })
            : ''
    if (taskKey) transfers.expectName(taskKey, props.sessionId!, 'copy', targetName)
    try {
        if (cut) {
            await props.backend.rename(c.path, target)
        } else {
            await props.backend.copy!(c.path, target, c.isDir)
        }
        if (cut) fileClipboard.value = null
        if (taskKey) {
            transfers.tick(taskKey)
            transfers.finish(taskKey)
        }
        notify('success', cut ? `已移动：${targetName}` : `已粘贴：${targetName}`)
        await refresh()
        const created = entries.value.find((e) => e.name === targetName)
        if (created) selected.value = created
    } catch (e: any) {
        const msg = `粘贴失败：${e?.message || e}`
        if (taskKey) {
            transfers.tick(taskKey, { error: msg })
            transfers.fail(taskKey, msg)
        }
        notify('error', msg)
    }
}

// ---------- 压缩 / 解压（仅 SFTP 后端提供 archive/extract 时可用） ----------

const ARCHIVE_EXTS = ['.tar.gz', '.tar.bz2', '.tar.xz', '.tgz', '.tbz2', '.tbz', '.txz', '.tar', '.zip']

function archiveExt(name: string): string {
    const lower = name.toLowerCase()
    return ARCHIVE_EXTS.find((e) => lower.endsWith(e)) ?? ''
}

function trackStart(op: TransferOp, label: string, fileTotal = 1): string {
    if (!props.transferKind || !props.transferScope || !props.sessionId) return ''
    return transfers.start({
        kind: props.transferKind,
        scope: props.transferScope,
        sessionId: props.sessionId,
        op,
        label,
        fileTotal,
    })
}

function trackDone(key: string) {
    if (!key) return
    transfers.tick(key)
    transfers.finish(key)
}

function trackFail(key: string, msg: string) {
    if (!key) return
    transfers.tick(key, { error: msg })
    transfers.fail(key, msg)
}

async function compressEntry(entry: FileEntry) {
    await compressEntries([entry])
}

async function extractEntry(entry: FileEntry) {
    if (!props.backend.extract || !currentPath.value) return
    const ext = archiveExt(entry.name)
    const base = (ext ? entry.name.slice(0, -ext.length) : entry.name).trim() || '解压结果'
    const targetName = uniqueName(entries.value.map((e) => e.name), base)
    const targetDir = joinPathSafe(currentPath.value, targetName, props.backend.sep)
    const taskKey = trackStart('extract', `解压 ${entry.name}`)
    try {
        // 目标目录由后端在服务器上创建，避免刚建目录就失败留下空目录
        await props.backend.extract(entry.path, targetDir)
        trackDone(taskKey)
        notify('success', `已解压到：${targetName}/`)
        await refresh()
        const created = entries.value.find((e) => e.name === targetName)
        if (created) selected.value = created
    } catch (e: any) {
        const msg = `解压失败：${e?.message || e}`
        trackFail(taskKey, msg)
        notify('error', msg)
    }
}

// ---------- 批量重命名 / 批量压缩 / 批量解压 ----------

const batchRenameVisible = ref(false)
const batchRenameNames = ref<string[]>([])
let batchRenameEntries: FileEntry[] = []

function openBatchRename() {
    const rows = selectedRows.value.slice()
    if (rows.length < 2) {
        ElMessage.warning('请先多选至少 2 个条目')
        return
    }
    batchRenameEntries = rows
    batchRenameNames.value = rows.map((r) => r.name)
    batchRenameVisible.value = true
}

async function applyBatchRename(newNames: string[]) {
    const rows = batchRenameEntries
    batchRenameEntries = []
    if (!rows.length) return
    const sep = props.backend.sep
    const parentOf = (p: string) => parentDir(p, sep)
    const planned = rows
        .map((row, i) => ({ row, name: (newNames[i] ?? '').trim() || row.name }))
        .filter((p) => p.name !== p.row.name)
        .map((p) => ({ ...p, currentPath: p.row.path }))
    if (!planned.length) return
    let ok = 0
    const failed: string[] = []
    // 存在名称互换/链式占用时，先把会被其他条目占用的旧名改到临时名，避免覆盖或冲突
    const targets = new Set(planned.map((p) => p.name))
    const tempSet = new Set(entries.value.map((e) => e.name))
    for (const p of planned) {
        if (!targets.has(p.row.name)) continue
        const tmpName = uniqueName(tempSet, `.spark-renaming-${p.row.name}`)
        tempSet.add(tmpName)
        const tmpPath = joinPathSafe(parentOf(p.row.path), tmpName, sep)
        try {
            await props.backend.rename(p.row.path, tmpPath)
            p.currentPath = tmpPath
        } catch (e: any) {
            failed.push(`${p.row.name}: ${e?.message || e}`)
            p.currentPath = ''
        }
    }
    for (const p of planned) {
        if (!p.currentPath) continue
        const target = joinPathSafe(parentOf(p.row.path), p.name, sep)
        try {
            await props.backend.rename(p.currentPath, target)
            ok++
        } catch (e: any) {
            failed.push(`${p.row.name}: ${e?.message || e}`)
        }
    }
    const msg =
        failed.length === 0
            ? `已重命名 ${ok} 项`
            : `重命名完成：成功 ${ok} 项，失败 ${failed.length} 项（${failed.slice(0, 3).join('；')}）`
    notify(failed.length === 0 ? 'success' : 'error', msg)
    await refresh()
}

async function compressEntries(list: FileEntry[]) {
    if (!props.backend.archive || !currentPath.value) return
    const items = list.filter((e) => !!e.path)
    if (items.length === 0) {
        ElMessage.warning('请先选择要压缩的条目')
        return
    }
    if (items.length > 1 && !props.backend.archiveMany) {
        ElMessage.warning('当前面板不支持一次压缩多个条目')
        return
    }
    const baseName = items.length === 1 ? items[0].name : `${items[0].name}等${items.length}项`
    const targetName = uniqueName(entries.value.map((e) => e.name), `${baseName}.tar.gz`)
    const target = joinPathSafe(currentPath.value, targetName, props.backend.sep)
    const taskKey = trackStart(
        'compress',
        items.length === 1 ? `压缩 ${items[0].name}` : `压缩 ${items.length} 项`,
        items.length,
    )
    try {
        if (items.length === 1) {
            await props.backend.archive(items[0].path, target)
        } else {
            await props.backend.archiveMany!(items.map((i) => i.path), target)
        }
        trackDone(taskKey)
        notify('success', `已压缩：${targetName}`)
        await refresh()
        const created = entries.value.find((e) => e.name === targetName)
        if (created) selected.value = created
    } catch (e: any) {
        const msg = `压缩失败：${e?.message || e}`
        trackFail(taskKey, msg)
        notify('error', msg)
    }
}

async function extractEntries(list: FileEntry[]) {
    if (!props.backend.extract || !currentPath.value) return
    const archives = list.filter((e) => !e.isDir && !!archiveExt(e.name))
    if (archives.length === 0) {
        ElMessage.warning('所选条目中没有可解压的压缩包')
        return
    }
    const taskKey = trackStart('extract', `解压 ${archives.length} 项`, archives.length)
    const createdNames: string[] = []
    let ok = 0
    const failed: string[] = []
    for (const entry of archives) {
        const ext = archiveExt(entry.name)
        const base = (ext ? entry.name.slice(0, -ext.length) : entry.name).trim() || '解压结果'
        const used = entries.value.map((e) => e.name).concat(createdNames)
        const targetName = uniqueName(used, base)
        const targetDir = joinPathSafe(currentPath.value, targetName, props.backend.sep)
        try {
            await props.backend.extract(entry.path, targetDir)
            createdNames.push(targetName)
            ok++
            if (taskKey) transfers.tick(taskKey)
        } catch (e: any) {
            failed.push(`${entry.name}: ${e?.message || e}`)
            if (taskKey) transfers.tick(taskKey, { error: `${entry.name}: ${e?.message || e}` })
        }
    }
    const msg =
        failed.length === 0
            ? `已解压 ${ok} 项`
            : `解压完成：成功 ${ok} 项，失败 ${failed.length} 项（${failed.slice(0, 3).join('；')}）`
    if (taskKey) {
        if (failed.length === 0) transfers.finish(taskKey)
        else transfers.fail(taskKey, msg)
    }
    notify(failed.length === 0 ? 'success' : 'error', msg)
    await refresh()
}

// 目录右键「计算大小」：本地直接遍历、SFTP 优先服务端 du、FTP 递归 LIST。
// 结果缓存到当前列表，大小列对已计算的目录直接显示数值。
async function calcDirSize(entry: FileEntry) {
    if (!props.backend.dirSize) return
    const tip = ElMessage({ message: `正在计算「${entry.name}」大小…`, type: 'info', duration: 0 })
    try {
        const r = await props.backend.dirSize(entry.path)
        dirSizes.value = { ...dirSizes.value, [entry.path]: r.size }
        tip.close()
        const count = r.files >= 0 ? `（${r.files} 个文件）` : ''
        ElMessage.success(`「${entry.name}」大小：${formatSize(r.size)}${count}`)
    } catch (e: any) {
        tip.close()
        ElMessage.error(`计算大小失败：${e?.message || e}`)
    }
}

function onBlankContext(e: MouseEvent) {
    ctxEntry.value = null
    ctxItems.value = buildMenu(null)
    openCtx(e)
}

function onRowContext(row: FileEntry, _column: unknown, event: MouseEvent) {
    // 必须先 preventDefault：行右键这里会 stopPropagation，事件到不了
    // 面板/全局的 contextmenu 处理器，不拦截就会弹出系统菜单盖住我们的菜单
    event.preventDefault()
    event.stopPropagation() // 避免触发面板空白菜单
    // 多选：右键已选中项保留多选；右键未选中项则切换为单选该项
    if (props.multiSelect) {
        if (!selectedRows.value.some((r) => r.path === row.path)) {
            selectedRows.value = [row]
        }
    }
    selected.value = row
    ctxEntry.value = row
    ctxItems.value = buildMenu(row)
    openCtx(event)
}

function openCtx(e: MouseEvent) {
    ctxX.value = e.clientX
    ctxY.value = e.clientY
    ctxVisible.value = false
    // 下一帧再打开，确保位置更新
    requestAnimationFrame(() => {
        ctxVisible.value = true
    })
}

function buildMenu(entry: FileEntry | null): (CtxItem | 'divider')[] {
    const isLocal = props.backend.kind === 'local'
    if (!entry) {
        // 空白区域：操作当前目录
        return [
            { key: 'pick-upload', label: '上传文件…', icon: Upload, disabled: !linked.value },
            { key: 'pick-upload-dir', label: '上传目录…', icon: FolderAdd, disabled: !linked.value },
            'divider',
            { key: 'paste', label: '粘贴', icon: Files, disabled: !linked.value || !canPaste() },
            'divider',
            // 文档式编辑板块：打开当前目录
            ...(props.dockEditor
                ? [
                    {
                        key: 'open-in-editor',
                        label: '用编辑器打开当前目录',
                        icon: EditPen,
                        disabled: !linked.value || !currentPath.value,
                    } as CtxItem,
                    'divider' as const,
                ]
                : []),
            { key: 'mkdir', label: '新建目录', icon: FolderAdd },
            { key: 'refresh', label: '刷新', icon: Refresh },
            { key: 'up', label: '返回上级', icon: Top, disabled: isRoot.value },
            { key: 'home', label: '主目录', icon: House },
            ...(props.backend.compareMirror && !isLocal
                ? [
                    'divider' as const,
                    {
                        key: 'mirror-sync',
                        label: '镜像同步当前目录…',
                        icon: Connection,
                        disabled: !linked.value || !currentPath.value,
                    } as CtxItem,
                ]
                : []),
        ]
    }
    // 是否处于多选上下文：右键选中项之一，且选中数量 > 1
    const multi =
        props.multiSelect &&
        selectedRows.value.length > 1 &&
        selectedRows.value.some((r) => r.path === entry.path)

    if (multi) {
        const n = selectedRows.value.length
        // 单栏远程模式下多选支持下载与删除
        const items: (CtxItem | 'divider')[] = []
        if (!isLocal) {
            items.push({ key: 'download-multi', label: `下载选中（${n}）`, icon: Download, disabled: !linked.value })
            items.push('divider')
        }
        items.push({ key: 'batch-rename', label: `批量重命名（${n}）`, icon: Edit })
        if (props.backend.archive) {
            items.push({ key: 'compress-multi', label: `压缩选中为 .tar.gz（${n}）`, icon: Box, disabled: !linked.value })
            if (selectedRows.value.every((r) => !r.isDir && archiveExt(r.name))) {
                items.push({ key: 'extract-multi', label: `解压选中（${n}）`, icon: FolderOpened, disabled: !linked.value })
            }
        }
        items.push('divider')
        items.push({ key: 'remove', label: `删除选中（${n}）`, icon: Delete, danger: true })
        return items
    }

    // 文件/目录：操作条目
    const items: (CtxItem | 'divider')[] = []
    items.push({
        key: 'open',
        label: entry.isDir ? '打开 / 进入' : canPreview(entry) ? '打开 / 预览' : '打开（编辑）',
        icon: FolderOpened,
    })
    if (!isLocal) {
        items.push(
            'divider',
            entry.isDir
                ? { key: 'download-entry', label: '下载目录（含全部内容）', icon: Download, disabled: !linked.value }
                : { key: 'download-entry', label: '下载', icon: Download, disabled: !linked.value },
        )
    }
    if (props.dockEditor && !isLocal) {
        items.push(
            'divider',
            entry.isDir
                ? { key: 'open-in-editor', label: '用编辑器打开目录', icon: EditPen, disabled: !linked.value }
                : { key: 'open-in-editor', label: '用编辑器打开当前目录', icon: EditPen, disabled: !linked.value },
        )
    }
    if (!isLocal && props.backend.relayTo) {
        items.push({ key: 'relay-to', label: '传输到其他服务器…', icon: Promotion, disabled: !linked.value })
    }
    items.push('divider', { key: 'copy', label: '复制', icon: CopyDocument })
    items.push({ key: 'cut', label: '剪切', icon: Scissor })
    items.push({ key: 'paste', label: '粘贴到当前目录', icon: Files, disabled: !canPaste() })
    items.push('divider')
    items.push({ key: 'copy-path', label: '复制路径', icon: DocumentCopy })
    items.push({ key: 'copy-rel-path', label: '复制相对路径', icon: Link })
    if (entry.isDir && props.backend.dirSize) {
        items.push({ key: 'dir-size', label: '计算大小', icon: Odometer })
    }
    if (entry.isDir && props.backend.compareMirror && !isLocal) {
        items.push({ key: 'mirror-sync', label: '镜像同步…', icon: Connection, disabled: !linked.value })
    }
    items.push('divider', { key: 'rename', label: '重命名', icon: Edit })
    if (!isLocal && props.backend.chmod) {
        items.push({ key: 'chmod', label: '修改权限', icon: Lock })
    }
    if (props.backend.archive) {
        items.push('divider')
        items.push({ key: 'compress', label: '压缩为 .tar.gz', icon: Box, disabled: !linked.value })
        if (!entry.isDir && archiveExt(entry.name)) {
            items.push({ key: 'extract', label: '解压到同名目录', icon: FolderOpened, disabled: !linked.value })
        }
    }
    items.push('divider', { key: 'remove', label: '删除', icon: Delete, danger: true })
    return items
}

async function onCtxPick(item: CtxItem) {
    const entry = ctxEntry.value
    switch (item.key) {
        case 'pick-upload':
            emit('action', { action: 'pick-upload' })
            break
        case 'pick-upload-dir':
            emit('action', { action: 'pick-upload-dir' })
            break
        case 'mkdir':
            await mkdir()
            break
        case 'refresh':
            await refresh()
            break
        case 'up':
            await goUp()
            break
        case 'home':
            await goHome()
            break
        case 'open':
            if (entry?.isDir) await cd(entry.path)
            else if (entry && canPreview(entry)) await previewFile(entry)
            else if (entry) openEditor(entry)
            break
        case 'open-in-editor':
            // 目录 → 该目录；文件 / 空白 → 当前目录
            if (entry && entry.isDir) {
                emit('action', {
                    action: 'open-in-editor',
                    entry: { path: entry.path, name: entry.name, isDir: true },
                })
            } else if (currentPath.value) {
                emit('action', {
                    action: 'open-in-editor',
                    entry: { path: currentPath.value, name: '', isDir: true },
                })
            }
            break
        case 'paste':
            await paste()
            break
        case 'copy':
            copySelected(false)
            break
        case 'copy-path':
            if (entry) await copyText(entry.path, '路径')
            break
        case 'copy-rel-path':
            if (entry) await copyText(`./${entry.name}`, '相对路径')
            break
        case 'dir-size':
            if (entry) await calcDirSize(entry)
            break
        case 'mirror-sync': {
            const dir = entry?.isDir ? entry.path : currentPath.value
            if (!dir) {
                ElMessage.warning('请先进入远程目录')
                break
            }
            mirrorRemoteDir.value = dir
            mirrorVisible.value = true
            break
        }
        case 'cut':
            copySelected(true)
            break
        case 'rename':
            await rename()
            break
        case 'download-entry':
            if (entry) {
                emit('action', {
                    action: 'download-entry',
                    entry: { path: entry.path, name: entry.name, isDir: entry.isDir },
                })
            }
            break
        case 'download-multi':
            emit('action', { action: 'download-multi' })
            break
        case 'batch-rename':
            openBatchRename()
            break
        case 'compress-multi':
            await compressEntries(selectedRows.value.slice())
            break
        case 'extract-multi':
            await extractEntries(selectedRows.value.slice())
            break
        case 'relay-to':
            if (entry) {
                relayEntry.value = { path: entry.path, name: entry.name, isDir: entry.isDir }
                relayVisible.value = true
            }
            break
        case 'chmod':
            await chmod()
            break
        case 'compress':
            if (entry) await compressEntry(entry)
            break
        case 'extract':
            if (entry) await extractEntry(entry)
            break
        case 'remove':
            await remove()
            break
    }
}

async function cd(path: string) {
    if (!path) return
    loading.value = true
    try {
        const list = await props.backend.list(path)
        currentPath.value = path
        pathInput.value = path
        entries.value = list
        scrollTop.value = 0
        if (vlistRef.value) vlistRef.value.scrollTop = 0
        dirSizes.value = {}
        selected.value = null
        selectedRows.value = []
    } catch (e: any) {
        ElMessage.error(`打开目录失败：${e?.message || e}`)
    } finally {
        loading.value = false
    }
}

async function goUp() {
    if (isRoot.value) return
    await cd(parentDir(currentPath.value, props.backend.sep))
}

async function goHome() {
    try {
        const home = await props.backend.home()
        await cd(home || props.backend.sep)
    } catch (e: any) {
        ElMessage.error(`获取主目录失败：${e?.message || e}`)
    }
}

async function refresh() {
    await cd(currentPath.value)
}

// 点击行：单选模式切换当前行；多选模式切换该行的选中状态
function onRowClick(row: FileEntry, _e?: MouseEvent) {
    selected.value = row
    if (!props.multiSelect) return
    const idx = selectedRows.value.findIndex((r) => r.path === row.path)
    if (idx >= 0) {
        selectedRows.value.splice(idx, 1)
    } else {
        selectedRows.value.push(row)
    }
}

// 选中 / 多选 / 框选预览 / 拖放目标目录高亮
function rowClassName({ row }: { row: FileEntry }): string {
    const classes: string[] = []
    if (!props.multiSelect && selected.value?.path === row.path) {
        classes.push('is-selected')
    }
    if (props.multiSelect && selectedRows.value.some((r) => r.path === row.path)) {
        classes.push('is-multi-selected')
    }
    if (dropTargetPath.value && row.path === dropTargetPath.value) {
        classes.push('is-drop-target')
    }
    return classes.join(' ')
}

async function onDblClick(row: FileEntry) {
    if (row.isDir) {
        await cd(row.path)
    } else if (canPreview(row)) {
        await previewFile(row)
    } else {
        openEditor(row)
    }
}

async function mkdir() {
    const values = await showInputDialog('新建目录', [{ key: 'name', label: '目录名称' }])
    if (!values) return
    const name = values.name.trim()
    if (!name) return
    const target = joinPathSafe(currentPath.value, name, props.backend.sep)
    try {
        await props.backend.mkdir(target)
        ElMessage.success('已创建')
        await refresh()
    } catch (e: any) {
        ElMessage.error(`创建失败：${e?.message || e}`)
    }
}

async function rename() {
    const entry = selected.value
    if (!entry) {
        ElMessage.warning('请先选择文件或目录')
        return
    }
    renamingPath.value = entry.path
    renameDraft.value = entry.name
    await nextTick()
    renameInputRef.value?.focus()
    renameInputRef.value?.select?.()
}

function onRenameEnter(e: KeyboardEvent) {
    if (e.isComposing) return
    void commitRename()
}

function cancelRename() {
    renamingPath.value = ''
}

async function commitRename() {
    const oldPath = renamingPath.value
    if (!oldPath) return
    renamingPath.value = ''
    const entry = entries.value.find((e) => e.path === oldPath)
    if (!entry) return
    const name = renameDraft.value.trim()
    if (!name || name === entry.name) return
    if (entries.value.some((e) => e.name === name)) {
        ElMessage.warning(`「${name}」已存在`)
        return
    }
    const target = joinPathSafe(parentDir(oldPath, props.backend.sep), name, props.backend.sep)
    try {
        await props.backend.rename(oldPath, target)
        ElMessage.success('已重命名')
        await refresh()
        // 刷新后把选中行落在新名称上，方便继续操作
        selected.value = entries.value.find((e) => e.path === target) ?? null
        if (props.multiSelect) selectedRows.value = selected.value ? [selected.value] : []
    } catch (e: any) {
        ElMessage.error(`重命名失败：${e?.message || e}`)
    }
}

function notify(type: 'success' | 'warning' | 'error' | 'info', message: string) {
    if (props.transferScope) notifyScope(props.transferScope, type, message)
    else ElMessage[type](message)
}

async function remove() {
    // 多选模式且选中多项时批量删除；否则删除单选
    const targets =
        props.multiSelect && selectedRows.value.length > 0
            ? selectedRows.value.slice()
            : selected.value
                ? [selected.value]
                : []
    if (targets.length === 0) {
        ElMessage.warning('请先选择文件或目录')
        return
    }
    const tip =
        targets.length === 1
            ? targets[0].isDir
                ? `确定删除目录 ${targets[0].name} 及其全部内容？`
                : `确定删除文件 ${targets[0].name}？`
            : `确定删除选中的 ${targets.length} 个项目？`
    const ok = await showConfirmDialog('删除', tip, true, '删除')
    if (!ok) return

    const canTrack =
        !!props.transferKind && !!props.transferScope && !!props.sessionId
    const taskKey = canTrack
        ? transfers.start({
            kind: props.transferKind!,
            scope: props.transferScope!,
            sessionId: props.sessionId!,
            op: 'delete',
            label: targets.length === 1 ? `删除 ${targets[0].name}` : `删除 ${targets.length} 项`,
            fileTotal: targets.length,
        })
        : ''

    let okCount = 0
    const failed: string[] = []
    for (const t of targets) {
        try {
            await props.backend.remove(t.path, t.isDir)
            okCount++
            if (taskKey) transfers.tick(taskKey)
        } catch (e: any) {
            failed.push(t.name)
            if (taskKey) transfers.tick(taskKey, { error: `${t.name}: ${e?.message || e}` })
        }
    }
    const msg =
        failed.length === 0
            ? `已删除 ${okCount} 项`
            : `删除完成：成功 ${okCount} 项，失败 ${failed.length} 项（${failed.slice(0, 3).join('、')}${failed.length > 3 ? '…' : ''}）`
    if (taskKey) {
        if (failed.length === 0) transfers.finish(taskKey)
        else transfers.fail(taskKey, msg)
    }
    notify(failed.length === 0 ? 'success' : 'error', msg)
    await refresh()
}

// ---------- 修改权限（宝塔风格：所有者 / 用户组 / 公共 的 rwx 矩阵） ----------

const permVisible = ref(false)
const permPath = ref('')
const permMode = ref('755')
const permIsDir = ref(false)
const permOwner = ref('')
const permOwnerUsers = ref<OSUser[]>([])
const permOwnerLoading = ref(false)

async function chmod() {
    if (!selected.value) {
        ElMessage.warning('请先选择文件或目录')
        return
    }
    if (!props.backend.chmod) return
    permPath.value = selected.value.path
    permMode.value = selected.value.mode || '755'
    permIsDir.value = selected.value.isDir
    permVisible.value = true
    void loadPermOwner(selected.value.path)
}

// 拉取当前所有者 + 系统账号列表（仅 SFTP 支持；失败时下拉保持只读）
async function loadPermOwner(path: string) {
    permOwner.value = ''
    permOwnerUsers.value = []
    const ownerFn = props.backend.owner
    if (!ownerFn) return
    const usersFn = props.backend.listUsers
    permOwnerLoading.value = true
    try {
        const [owner, users] = await Promise.all([
            ownerFn(path).catch(() => null),
            usersFn ? usersFn().catch(() => []) : Promise.resolve([]),
        ])
        if (!permVisible.value || permPath.value !== path) return
        permOwner.value = owner?.user || ''
        permOwnerUsers.value = users
    } finally {
        permOwnerLoading.value = false
    }
}

async function onPermApply(payload: { mode: number; recursive: boolean; uid: number; gid: number }) {
    const path = permPath.value
    if (!path) return
    try {
        if (payload.uid >= 0 && props.backend.chown) {
            await props.backend.chown(path, payload.uid, payload.gid, payload.recursive)
        }
        if (payload.recursive && props.backend.chmodRecursive) {
            await props.backend.chmodRecursive(path, payload.mode)
        } else {
            await props.backend.chmod!(path, payload.mode)
        }
        permVisible.value = false
        ElMessage.success(
            payload.uid >= 0
                ? '所有者与权限已修改'
                : payload.recursive
                    ? '已应用（含子目录）'
                    : '权限已修改',
        )
        await refresh()
    } catch (e: any) {
        ElMessage.error(`修改失败：${e?.message || e}`)
    }
}

function joinPathSafe(base: string, name: string, sep: string): string {
    if (!base || base === sep) return `${sep}${name}`
    return `${base.replace(/\/+$/, '')}/${name}`
}

function clear() {
    entries.value = []
    dirSizes.value = {}
    selected.value = null
    selectedRows.value = []
    currentPath.value = ''
    pathInput.value = ''
}

// 工具栏「下载」入口：多选时批量下载，否则下载单选条目（交给父组件选择保存目录）
function download() {
    if (props.backend.kind === 'local') {
        ElMessage.warning('本地面板无需下载')
        return
    }
    if (props.multiSelect && selectedRows.value.length > 0) {
        emit('action', { action: 'download-multi' })
        return
    }
    const entry = selected.value
    if (!entry) {
        ElMessage.warning('请先选择文件或目录')
        return
    }
    emit('action', {
        action: 'download-entry',
        entry: { path: entry.path, name: entry.name, isDir: entry.isDir },
    })
}

defineExpose({
    currentPath,
    selected,
    selectedRows,
    cd,
    refresh,
    goHome,
    mkdir,
    rename,
    remove,
    chmod,
    download,
    clear,
})

// 本地面板挂载后自动进入主目录；远程面板由父组件在连接成功后触发 goHome
// KeepAlive 驱逐后重建时，远程已连接的面板也需要重新加载目录
onMounted(() => {
    if (props.backend.kind === 'local') {
        goHome()
    } else if (props.connected) {
        goHome()
    }
    // 监听虚拟列表高度变化，用于计算可视行范围
    if (vlistRef.value) {
        viewportHeight.value = vlistRef.value.clientHeight || 400
        vlistObserver = new ResizeObserver(() => {
            if (vlistRef.value) viewportHeight.value = vlistRef.value.clientHeight || 400
        })
        vlistObserver.observe(vlistRef.value)
    }
    // 注册外部文件拖放（Wails 原生层解析绝对路径后按坐标转发到这里）
    if (rootRef.value) {
        unregisterDrop = registerDropPanel(rootRef.value, handleExternalFiles)
    }
})

onBeforeUnmount(() => {
    clearBoxSelect()
    vlistObserver?.disconnect()
    vlistObserver = null
    unregisterDrop?.()
})
</script>

<style scoped>
.file-panel {
    display: flex;
    flex-direction: column;
    height: 100%;
    min-height: 0;
    background: var(--panel-bg);
    border: 1px solid var(--border-color);
    border-radius: 6px;
    overflow: hidden;
    transition: box-shadow 0.15s, border-color 0.15s;
}

.file-panel.drop-target {
    border-color: var(--accent);
    box-shadow: inset 0 0 0 2px rgba(79, 140, 255, 0.45);
}

.panel-head {
    display: flex;
    align-items: center;
    gap: 8px;
    padding: 8px 12px;
    border-bottom: 1px solid var(--border-color);
    flex-shrink: 0;
}

.panel-title {
    font-size: 12.5px;
    font-weight: 600;
    letter-spacing: 0.5px;
    color: var(--text-primary);
}

.panel-loading {
    display: flex;
    align-items: center;
    color: var(--accent);
}

.fav-star {
    color: var(--text-secondary);
    font-size: 15px;
}

.fav-star.active {
    color: #e6c06c;
}

.fav-panel {
    display: flex;
    flex-direction: column;
    gap: 8px;
}

.fav-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    border-bottom: 1px solid var(--border-color);
    padding-bottom: 6px;
}

.fav-title {
    font-size: 12.5px;
    font-weight: 600;
}

.fav-list {
    max-height: 240px;
    overflow-y: auto;
    display: flex;
    flex-direction: column;
    gap: 2px;
}

.fav-item {
    display: flex;
    align-items: center;
    gap: 8px;
    padding: 5px 8px;
    border-radius: 5px;
    cursor: pointer;
}

.fav-item:hover {
    background: var(--hover-strong);
}

.fav-path {
    flex: 1;
    font-family: var(--term-font);
    font-size: 12px;
    color: var(--text-primary);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
}

.fav-del {
    color: var(--text-secondary);
    border-radius: 4px;
    padding: 2px;
    flex-shrink: 0;
}

.fav-del:hover {
    color: #f56c6c;
    background: rgba(245, 108, 108, 0.12);
}

.fav-empty {
    font-size: 12px;
    color: var(--text-secondary);
    text-align: center;
    padding: 14px 0;
    line-height: 1.7;
}

.path-bar {
    display: flex;
    align-items: center;
    gap: 2px;
    padding: 4px 8px;
    border-bottom: 1px solid var(--border-color);
    flex-shrink: 0;
}

.table-wrap {
    flex: 1;
    min-height: 0;
    position: relative;
    /* 底部留出空白：列表滚到底时仍有空隙可起手框选（拖选） */
    padding: 20px;
}

/* 内嵌搜索面板占据整个文件区，去掉文件列表为框选预留的内边距 */
.table-wrap.search-wrap {
    padding: 0;
}

.path-bar :deep(.el-button.active) {
    color: var(--active-text);
    background: var(--hover-strong);
}

.box-select-overlay {
    position: absolute;
    z-index: 5;
    background: color-mix(in srgb, var(--accent) 12%, transparent);
    border: 1px solid var(--accent);
    pointer-events: none;
}

.entry-name {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    cursor: grab;
    user-select: none;
}

.entry-name.renaming {
    cursor: text;
    width: 100%;
}

.name-text {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
}

.rename-input {
    width: 100%;
    min-width: 120px;
}

.rename-input :deep(.el-input__wrapper) {
    padding: 0 4px;
}

.link-tag {
    transform: scale(0.8);
    margin-left: 2px;
}

.dim {
    color: var(--text-secondary);
    font-size: 12px;
}

.more-rows-btn {
    flex-shrink: 0;
    padding: 0 4px;
    font-size: 12px;
}

.panel-foot {
    display: flex;
    align-items: center;
    gap: 6px;
    padding: 6px 10px;
    border-top: 1px solid var(--border-color);
    flex-shrink: 0;
    min-height: 36px;
}

.sel-info {
    margin-left: auto;
    font-size: 12px;
    color: var(--text-secondary);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
}

/* ---------- 虚拟滚动文件列表 ---------- */
.file-table {
    padding: 0;
}

.vtable {
    height: 100%;
    display: flex;
    flex-direction: column;
}

.vheader {
    display: flex;
    align-items: center;
    height: 30px;
    flex-shrink: 0;
    padding: 0 8px;
    border-bottom: 1px solid var(--border-color);
    background: var(--panel-bg);
    font-size: 12px;
    color: var(--text-secondary);
}

.vlist {
    flex: 1;
    min-height: 0;
    overflow-y: auto;
    position: relative;
}

.vlist-phantom {
    width: 1px;
    pointer-events: none;
}

.vlist-viewport {
    position: absolute;
    top: 0;
    left: 0;
    right: 0;
    will-change: transform;
}

.vrow {
    display: flex;
    align-items: center;
    height: 28px;
    box-sizing: border-box;
    padding: 0 8px;
    font-size: 12.5px;
    cursor: pointer;
}

.vrow:hover {
    background: var(--hover-bg);
}

.vrow.is-selected {
    background: var(--active-bg);
    color: var(--active-text);
}

.vrow.is-multi-selected,
.vrow.is-box-preview {
    background: var(--active-bg);
    box-shadow: inset 3px 0 0 var(--accent);
}

.vrow.is-multi-selected:hover {
    background: var(--hover-strong);
}

.vrow.is-drop-target {
    box-shadow: inset 0 0 0 2px var(--accent);
}

.vcell {
    min-width: 0;
    box-sizing: border-box;
    padding-right: 8px;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    display: flex;
    align-items: center;
}

.vcol-name {
    flex: 1;
}

.vcell.vcol-name .entry-name {
    min-width: 0;
    max-width: 100%;
}

.vcol-size {
    width: 80px;
    justify-content: flex-end;
    text-align: right;
}

.vcol-time {
    width: 110px;
}

.vcol-mode {
    width: 90px;
}

.vempty {
    position: absolute;
    inset: 0;
    display: flex;
    align-items: center;
    justify-content: center;
    font-size: 12px;
    color: var(--text-secondary);
    pointer-events: none;
}
</style>