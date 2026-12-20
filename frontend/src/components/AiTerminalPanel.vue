<template>
    <div class="ai-chat">
        <!-- 顶部：标题 / 服务器 / 历史 -->
        <div class="ai-head">
            <span class="ai-title">
                <el-icon>
                    <MagicStick />
                </el-icon>
                AI 助手
            </span>
            <span v-if="serverKey" class="ai-server" :title="`历史对话按服务器分组：${serverKey}`">
                {{ serverKey }}
            </span>
            <span class="bar-spacer" />
            <el-popover v-model:visible="historyVisible" placement="bottom-end" :width="280" trigger="click">
                <template #reference>
                    <button class="head-btn" :disabled="!sessionId" title="历史对话">
                        <el-icon>
                            <Clock />
                        </el-icon>
                    </button>
                </template>
                <div class="hist">
                    <div class="hist-head">
                        <span>历史对话</span>
                        <span v-if="serverKey" class="hist-server">{{ serverKey }}</span>
                    </div>
                    <div v-if="!conversations.length" class="hist-empty">当前服务器还没有历史对话</div>
                    <div v-for="c in conversations" :key="c.id" class="hist-item"
                        :class="{ active: c.id === activeConvId }" @click="selectConversation(c)">
                        <div class="hist-main">
                            <div class="hist-name">{{ c.title }}</div>
                            <div class="hist-time">{{ formatTime(c.updatedAt) }}</div>
                        </div>
                        <button class="mini" title="重命名" @click.stop="renameConversation(c)">
                            <el-icon>
                                <EditPen />
                            </el-icon>
                        </button>
                        <button class="mini" title="删除" @click.stop="deleteConversation(c)">
                            <el-icon>
                                <Delete />
                            </el-icon>
                        </button>
                    </div>
                </div>
            </el-popover>
            <button class="head-btn" :disabled="!entries.length" title="导出 Markdown 对话" @click="exportMarkdown">
                <el-icon>
                    <Download />
                </el-icon>
            </button>
            <button class="head-btn" :disabled="!sessionId || running" title="新对话" @click="newConversation">
                <el-icon>
                    <Plus />
                </el-icon>
            </button>
        </div>

        <!-- 消息区 -->
        <div ref="scrollRef" class="ai-body" @scroll.passive="onScroll">
            <div v-if="!entries.length" class="ai-empty">
                <el-icon :size="30" color="var(--accent)">
                    <MagicStick />
                </el-icon>
                <div class="empty-title">直接说目标，AI 会回答或按授权在服务器上执行命令</div>
                <div class="chips">
                    <button v-for="s in suggestions" :key="s" class="chip" :disabled="!sessionId"
                        @click="sendSuggestion(s)">
                        {{ s }}
                    </button>
                </div>
            </div>

            <template v-for="(e, i) in entries" :key="i">
                <!-- 用户消息 -->
                <div v-if="e.kind === 'user'" class="row end">
                    <div class="bubble user">{{ e.text }}</div>
                    <button v-if="!running && i === lastUserIndex" class="mini user-edit" title="编辑后重发"
                        @click="editLastUser">
                        <el-icon>
                            <EditPen />
                        </el-icon>
                    </button>
                </div>

                <!-- AI 消息：Markdown 渲染 -->
                <div v-else-if="e.kind === 'reply'" class="row">
                    <div class="avatar">
                        <el-icon>
                            <MagicStick />
                        </el-icon>
                    </div>
                    <div class="ai-msg">
                        <!-- 流式阶段用纯文本，避免每个 token 都重排 Markdown；结束后一次性渲染 -->
                        <div v-if="e.streaming && e.text" class="md-stream">{{ e.text }}</div>
                        <MdPreview v-else-if="e.text" :model-value="e.text" :theme="mdTheme" language="zh-CN"
                            :editor-id="`ai-md-${sessionId}-${i}`" class="md-body" />
                        <span v-if="e.streaming" class="caret" />
                        <div v-if="!e.streaming && e.text" class="msg-actions">
                            <button class="mini" title="复制" @click="copyText(e.text)">
                                <el-icon>
                                    <CopyDocument />
                                </el-icon>
                            </button>
                            <button v-if="!running && i === lastReplyVisibleIndex" class="mini" title="重新生成"
                                @click="regenerate">
                                <el-icon>
                                    <Refresh />
                                </el-icon>
                            </button>
                            <span v-if="e.meta" class="msg-meta">{{ e.meta }}</span>
                        </div>
                    </div>
                </div>

                <!-- 思考过程（可折叠） -->
                <div v-else-if="e.kind === 'reasoning'" class="row">
                    <div class="avatar reasoning-avatar">
                        <el-icon>
                            <MagicStick />
                        </el-icon>
                    </div>
                    <div class="reasoning">
                        <div class="reasoning-head" @click="e.collapsed = !e.collapsed">
                            <el-icon class="exec-caret">
                                <ArrowRight v-if="e.collapsed" />
                                <ArrowDown v-else />
                            </el-icon>
                            <span>思考过程{{ e.durationMs ? ` · ${(e.durationMs / 1000).toFixed(1)}s` : '' }}</span>
                            <button class="mini reasoning-copy" title="复制思考过程" @click.stop="copyText(e.text)">
                                <el-icon>
                                    <CopyDocument />
                                </el-icon>
                            </button>
                        </div>
                        <pre v-show="!e.collapsed" class="reasoning-body">{{ e.text }}</pre>
                    </div>
                </div>

                <!-- 系统提示 -->
                <div v-else-if="e.kind === 'notice'" class="notice" :class="{ err: e.error }">{{ e.text }}</div>

                <!-- 命令卡片 -->
                <div v-else class="exec" :class="e.status">
                    <div class="exec-head" @click="e.collapsed = !e.collapsed">
                        <el-icon class="exec-caret">
                            <ArrowRight v-if="e.collapsed" />
                            <ArrowDown v-else />
                        </el-icon>
                        <span class="exec-cmd mono">{{ e.command }}</span>
                        <span class="exec-status" :class="statusClass(e)">{{ statusText(e) }}</span>
                    </div>
                    <div v-if="e.reason" class="exec-reason">{{ e.reason }}</div>
                    <div v-if="e.why" class="exec-why">{{ e.why }}</div>
                    <div v-show="!e.collapsed" class="exec-body">
                        <div class="exec-tools">
                            <button class="mini" title="复制命令" @click.stop="copyText(e.command)">
                                <el-icon>
                                    <CopyDocument />
                                </el-icon>
                            </button>
                            <button v-if="e.output" class="mini" title="复制输出" @click.stop="copyText(e.output)">
                                <el-icon>
                                    <DocumentCopy />
                                </el-icon>
                            </button>
                        </div>
                        <pre v-if="e.output" class="exec-output mono">{{ e.output }}</pre>
                        <div v-else-if="e.status === 'running'" class="exec-running">执行中…</div>
                        <div v-else-if="e.status === 'interrupted'" class="exec-running">上次执行被中断（会话已结束）</div>
                    </div>
                </div>
            </template>

            <!-- 思考中 -->
            <div v-if="thinkingLabel" class="row">
                <div class="avatar">
                    <el-icon>
                        <MagicStick />
                    </el-icon>
                </div>
                <div class="thinking">
                    <span class="dots"><i></i><i></i><i></i></span>
                    {{ thinkingLabel }}
                </div>
            </div>
        </div>

        <!-- 回到底部 -->
        <button v-if="!stick && entries.length" class="to-bottom" title="回到最新" @click="scrollToLatest(true)">
            <el-icon>
                <ArrowDown />
            </el-icon>
        </button>

        <!-- 待确认命令 -->
        <div v-if="pending" class="ask">
            <div class="ask-title">
                <el-icon>
                    <WarnTriangleFilled />
                </el-icon>
                需要你确认这条命令
            </div>
            <div v-if="pending.ask.why" class="exec-why">{{ pending.ask.why }}</div>
            <div v-if="pending.ask.reason" class="exec-reason">{{ pending.ask.reason }}</div>
            <el-input v-model="pending.edited" type="textarea" :autosize="{ minRows: 2, maxRows: 6 }"
                class="ask-input" @keydown.enter.exact="onAskEnter" />
            <div class="ask-actions">
                <el-button size="small" type="primary" @click="approve">批准执行</el-button>
                <el-button size="small" @click="reject">拒绝</el-button>
            </div>
        </div>

        <!-- 输入区 -->
        <div class="composer">
            <div v-if="editingLast" class="edit-hint">
                <span>正在编辑上一条消息，发送后将替换原消息并重新生成</span>
                <button class="mini" title="取消编辑" @click="cancelEdit">取消</button>
            </div>
            <el-input v-model="input" type="textarea" :autosize="{ minRows: 1, maxRows: 6 }" resize="none"
                :placeholder="sessionId ? '描述你的目标，Enter 发送，Shift+Enter 换行' : '请先连接 SSH 会话'"
                :disabled="!sessionId" @keydown.enter.exact="onSendEnter" />
            <div class="composer-bar">
                <el-select v-model="model" size="small" class="ai-model" filterable allow-create default-first-option
                    placeholder="选择模型" title="当前会话使用的模型（仅影响本会话）" @change="onModelChange">
                    <el-option v-for="m in modelOptions" :key="m" :label="m" :value="m" />
                </el-select>
                <el-select v-model="authMode" size="small" class="ai-auth" title="授权模式（运行中也可切换）"
                    @change="onAuthChange">
                    <el-option label="仅可查看" value="ask" />
                    <el-option label="敏感操作询问" value="sensitive" />
                    <el-option label="完全授权" value="full" />
                </el-select>
                <el-popover v-model:visible="ctxVisible" placement="top-end" :width="270" trigger="click">
                    <template #reference>
                        <button class="ctx-btn" title="引用上下文（当前目录 / 终端最近输出 / 选中文本）">
                            <el-icon>
                                <DocumentCopy />
                            </el-icon>
                            <span>引用</span>
                        </button>
                    </template>
                    <div class="ctx-menu">
                        <button class="ctx-item" :disabled="ctxLoading || !sessionId" @click="insertContext('cwd')">
                            插入当前目录
                        </button>
                        <button class="ctx-item" :disabled="ctxLoading || !sessionId" @click="insertContext('output')">
                            插入终端最近输出
                        </button>
                        <button class="ctx-item" :disabled="!selectedTerminalText || !sessionId"
                            @click="insertContext('selection')">
                            插入选中文本{{ selectedTerminalText ? `（${selectedTerminalText.length} 字）` : '（终端未选中）' }}
                        </button>
                    </div>
                </el-popover>
                <span class="bar-spacer" />
                <el-button v-if="canContinue" size="small" text :disabled="running" @click="continueTurn">
                    继续
                </el-button>
                <el-button size="small" text :disabled="!entries.length" @click="clear">清空</el-button>
                <button v-if="running" class="send stop" title="停止" @click="stop">
                    <el-icon>
                        <VideoPause />
                    </el-icon>
                </button>
                <button v-else class="send" :disabled="!canSend" title="发送" @click="send">
                    <el-icon>
                        <Promotion />
                    </el-icon>
                </button>
            </div>
        </div>
    </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch, watchEffect } from 'vue'
import { Events, Clipboard } from '@wailsio/runtime'
import { ElMessage } from 'element-plus'
import {
    MagicStick,
    Promotion,
    VideoPause,
    ArrowDown,
    ArrowRight,
    CopyDocument,
    DocumentCopy,
    WarnTriangleFilled,
    Clock,
    Plus,
    EditPen,
    Delete,
    Refresh,
    Download,
} from '@element-plus/icons-vue'
import { MdPreview } from 'md-editor-v3'
import 'md-editor-v3/lib/style.css'
import { AgentService, AIService, TerminalService, EVENTS, type AgentAsk, type AgentContextInfo, type AgentConversationInfo, type AgentDone, type AgentOutput, type AgentReasoning, type AgentReply, type AgentStep, type TokenUsage } from '../utils/wails'
import { showConfirmDialog, showInputDialog } from '../utils/dialog'
import { useSettingsStore } from '../stores/settings'
import { useTerminalStore } from '../stores/terminal'

const props = defineProps<{ sessionId: string }>()

const settings = useSettingsStore()
const terminalStore = useTerminalStore()
const selectedTerminalText = computed(() => terminalStore.selectionByTab[terminalStore.activeKey] ?? '')
const mdTheme = computed(() => (settings.theme === 'dark' ? 'dark' : 'light'))

type ExecStatus = 'pending' | 'running' | 'done' | 'rejected' | 'blocked' | 'interrupted'

type ExecEntry = {
    kind: 'exec'
    step: number
    command: string
    reason?: string
    why?: string
    status: ExecStatus
    output: string
    exitCode: number | null
    collapsed: boolean
    startedAt?: number
    endedAt?: number
}
type ReplyEntry = { kind: 'reply'; text: string; streaming: boolean; meta?: string }
type ReasoningEntry = { kind: 'reasoning'; step: number; text: string; durationMs: number; collapsed: boolean }
type Entry =
    | { kind: 'user'; text: string }
    | ReplyEntry
    | ReasoningEntry
    | { kind: 'notice'; text: string; error?: boolean }
    | ExecEntry

// 空状态建议：覆盖最常见的几类诉求，点一下就直接发出去
const suggestions = [
    '磁盘占用情况',
    'nginx 在运行吗，占多少内存',
    '最近有哪些错误日志',
    '内存占用最高的 5 个进程',
]

const authModes = reactive<Record<string, 'ask' | 'sensitive' | 'full'>>({})
const authMode = computed<'ask' | 'sensitive' | 'full'>({
    get: () => authModes[props.sessionId] || 'sensitive',
    set: (v) => {
        if (props.sessionId) authModes[props.sessionId] = v
    },
})
// 模型按会话覆盖，不影响全局默认模型；同时按服务器记住上次选择
const globalModel = ref('')
const sessionModels = reactive<Record<string, string>>({})
// 模型列表从供应商 /models 接口动态获取（不内置）
const modelList = ref<string[]>([])
const modelOptions = computed<string[]>(() => {
    const list = [...modelList.value]
    if (model.value && !list.includes(model.value)) list.unshift(model.value)
    return list
})
const input = ref('')
const editingLast = ref(false)

const histories = reactive<Record<string, Entry[]>>({})
const runningBySession = reactive<Record<string, boolean>>({})
const pendingBySession = reactive<Record<string, { ask: AgentAsk; edited: string } | null>>({})
// 正在思考的提示文案（thinking 事件带过来的说明）
const thinkingBySession = reactive<Record<string, string | null>>({})
const startedBySession = reactive<Record<string, number>>({})
const canContinueBySession = reactive<Record<string, boolean>>({})

const scrollRef = ref<HTMLElement | null>(null)
const stick = ref(true)
const unsubs: Array<() => void> = []

const entries = computed<Entry[]>(() => histories[props.sessionId] ?? [])
const running = computed(() => !!runningBySession[props.sessionId])
const pending = computed(() => pendingBySession[props.sessionId] ?? null)
const canSend = computed(() => input.value.trim().length > 0 && !running.value && !!props.sessionId)
const canContinue = computed(() => !running.value && !!canContinueBySession[props.sessionId])

const lastUserIndex = computed(() => {
    const list = entries.value
    for (let i = list.length - 1; i >= 0; i--) {
        if (list[i].kind === 'user') return i
    }
    return -1
})
const lastReplyVisibleIndex = computed(() => {
    const list = entries.value
    return list.length > 0 && list[list.length - 1].kind === 'reply' ? list.length - 1 : -1
})

const thinkingLabel = ref('')
let thinkingTimer: ReturnType<typeof setInterval> | null = null

function ensure(sid: string): Entry[] {
    if (!histories[sid]) histories[sid] = []
    return histories[sid]
}

function push(sid: string, e: Entry) {
    ensure(sid).push(e)
    scrollToLatest(true)
}

// ---------- 滚动 ----------

let scrollRafId: number | null = null

function isAtBottom(el: HTMLElement): boolean {
    return el.scrollHeight - el.scrollTop - el.clientHeight <= 32
}

function onScroll() {
    const el = scrollRef.value
    if (el) stick.value = isAtBottom(el)
}

function scrollToLatest(force = false) {
    if (force) stick.value = true
    if (!stick.value) return
    if (scrollRafId !== null) return
    scrollRafId = requestAnimationFrame(() => {
        scrollRafId = null
        const el = scrollRef.value
        if (el) el.scrollTop = el.scrollHeight
    })
}

// ---------- 历史对话（按服务器持久化） ----------

const serverKey = ref('')

function persistedModelKey(): string {
    return serverKey.value ? `spark:ai:model:${serverKey.value}` : ''
}
function persistedSessionModel(): string {
    const k = persistedModelKey()
    if (!k) return ''
    try {
        return localStorage.getItem(k) || ''
    } catch {
        return ''
    }
}
const model = computed<string>({
    get: () => sessionModels[props.sessionId] || persistedSessionModel() || globalModel.value,
    set: (v: string) => {
        if (props.sessionId) sessionModels[props.sessionId] = v
    },
})

const activeConvId = ref(0)
const conversations = ref<AgentConversationInfo[]>([])
const historyVisible = ref(false)
const restoredSessions = new Set<string>()
let saveTimer: ReturnType<typeof setTimeout> | null = null

function restoreTranscript(sid: string, json: string) {
    if (!json) return
    try {
        const list = JSON.parse(json) as Entry[]
        if (!Array.isArray(list)) return
        // 恢复时清掉流式标记，避免出现不会结束的光标；
        // 上次会话结束时仍未完成的命令标记为已中断，避免一直停留在"执行中/待确认"
        histories[sid] = list.map((e) => {
            if (e.kind === 'reply') return { ...e, streaming: false }
            if (e.kind === 'reasoning') return { ...e, collapsed: true }
            if (e.kind === 'exec' && (e.status === 'running' || e.status === 'pending')) {
                return { ...e, status: 'interrupted' as ExecStatus, collapsed: true }
            }
            return e
        })
        scrollToLatest(true)
    } catch {
        /* 记录损坏时忽略，保留空对话 */
    }
}

async function refreshConversations() {
    if (!props.sessionId) return
    try {
        conversations.value = (await AgentService.ListConversations(props.sessionId)) || []
    } catch {
        /* 忽略 */
    }
}

async function initSession() {
    const sid = props.sessionId
    if (!sid) {
        serverKey.value = ''
        activeConvId.value = 0
        conversations.value = []
        return
    }
    if (restoredSessions.has(sid)) {
        void refreshConversations()
        return
    }
    restoredSessions.add(sid)
    if (!serverKey.value) {
        serverKey.value = await TerminalService.ServerKey(sid).catch(() => '')
    }
    applySessionModel(sid)
    // 后端内存里已有当前对话（应用未重启）就直接恢复；否则取该服务器最近一条
    try {
        const active = await AgentService.ActiveConversation(sid)
        if (active.serverKey) {
            serverKey.value = active.serverKey
            applySessionModel(sid)
        }
        if (active.id) {
            activeConvId.value = active.id
            if (!(histories[sid]?.length)) restoreTranscript(sid, active.transcript || '')
            void refreshConversations()
            return
        }
    } catch {
        /* 忽略，继续按列表恢复 */
    }
    try {
        const list = (await AgentService.ListConversations(sid)) || []
        conversations.value = list
        if (list.length && !(histories[sid]?.length)) await selectConversation(list[0], true)
    } catch {
        /* 忽略 */
    }
}

async function syncActiveConversation() {
    if (!props.sessionId) return
    try {
        const info = await AgentService.ActiveConversation(props.sessionId)
        if (info.id && info.id !== activeConvId.value) {
            activeConvId.value = info.id
            void refreshConversations()
        }
    } catch {
        /* 忽略 */
    }
}

async function selectConversation(c: AgentConversationInfo, silent = false) {
    const sid = props.sessionId
    if (!sid) return
    if (running.value) {
        if (!silent) ElMessage.warning('AI 正在处理，请稍后再切换对话')
        return
    }
    if (c.id === activeConvId.value) {
        historyVisible.value = false
        return
    }
    try {
        const info = await AgentService.SelectConversation(sid, c.id)
        activeConvId.value = info.id
        histories[sid] = []
        runningBySession[sid] = false
        pendingBySession[sid] = null
        thinkingBySession[sid] = null
        canContinueBySession[sid] = false
        editingLast.value = false
        restoreTranscript(sid, info.transcript || '')
        historyVisible.value = false
        void refreshConversations()
    } catch (e: any) {
        if (!silent) ElMessage.error(`切换对话失败：${e?.message || e}`)
    }
}

async function newConversation() {
    const sid = props.sessionId
    if (!sid || running.value) return
    try {
        await AgentService.NewConversation(sid)
    } catch (e: any) {
        ElMessage.error(`新建对话失败：${e?.message || e}`)
        return
    }
    activeConvId.value = 0
    histories[sid] = []
    pendingBySession[sid] = null
    thinkingBySession[sid] = null
    canContinueBySession[sid] = false
    editingLast.value = false
    historyVisible.value = false
    input.value = ''
}

async function renameConversation(c: AgentConversationInfo) {
    const v = await showInputDialog('重命名对话', [{ key: 'title', label: '标题', initial: c.title }])
    const title = v?.title?.trim()
    if (!title || title === c.title) return
    try {
        await AgentService.RenameConversation(c.id, title)
        await refreshConversations()
    } catch (e: any) {
        ElMessage.error(`重命名失败：${e?.message || e}`)
    }
}

async function deleteConversation(c: AgentConversationInfo) {
    const ok = await showConfirmDialog('删除对话', `确定删除「${c.title}」？删除后无法恢复。`, true, '删除')
    if (!ok) return
    try {
        await AgentService.DeleteConversation(c.id)
    } catch (e: any) {
        ElMessage.error(`删除失败：${e?.message || e}`)
        return
    }
    if (c.id === activeConvId.value) {
        activeConvId.value = 0
        histories[props.sessionId] = []
    }
    await refreshConversations()
}

function formatTime(iso: string): string {
    if (!iso) return ''
    const d = new Date(iso)
    if (Number.isNaN(d.getTime())) return ''
    const pad = (n: number) => String(n).padStart(2, '0')
    return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`
}

// 对话记录落盘：消息流频繁变化，用防抖合并写入
function scheduleSave() {
    if (!activeConvId.value) return
    if (saveTimer) clearTimeout(saveTimer)
    saveTimer = setTimeout(() => {
        saveTimer = null
        void persistTranscript()
    }, 1200)
}

async function persistTranscript() {
    const sid = props.sessionId
    if (!sid || !activeConvId.value) return
    const list = histories[sid]
    if (!list || !list.length) return
    try {
        await AgentService.SaveTranscript(sid, JSON.stringify(list))
    } catch {
        /* 持久化失败不影响对话 */
    }
}

watch(
    () => histories[props.sessionId],
    () => scheduleSave(),
    { deep: true },
)

watch(() => props.sessionId, () => void initSession())

// ---------- 操作 ----------

function applySessionModel(sid: string) {
    const m = sessionModels[sid] || persistedSessionModel() || globalModel.value
    if (sid && m) AgentService.SetModel(sid, m).catch(() => undefined)
}

function onModelChange() {
    const sid = props.sessionId
    const m = model.value
    if (!sid || !m) return
    // 仅覆盖本会话使用的模型，不改全局默认模型
    sessionModels[sid] = m
    const k = persistedModelKey()
    if (k) {
        try {
            localStorage.setItem(k, m)
        } catch {
            /* 忽略存储失败 */
        }
    }
    AgentService.SetModel(sid, m).catch(() => undefined)
}

async function onAuthChange() {
    if (!props.sessionId) return
    try {
        // 无论是否在运行都同步到后端；运行中会立刻对后续步骤/待确认命令生效
        await AgentService.SetAuthMode(props.sessionId, authMode.value)
    } catch (e: any) {
        ElMessage.error(`切换授权模式失败：${e?.message || e}`)
    }
}

async function copyText(text: string) {
    if (!text) return
    try {
        await Clipboard.SetText(text)
        ElMessage.success('已复制')
    } catch (e: any) {
        ElMessage.error(`复制失败：${e?.message || e}`)
    }
}

function sendSuggestion(text: string) {
    input.value = text
    void send()
}

// 中文输入法选词时的回车（isComposing / keyCode 229）不能触发发送或批准
function isImeComposing(e: KeyboardEvent): boolean {
    return e.isComposing || e.keyCode === 229
}

function onSendEnter(e: KeyboardEvent) {
    if (isImeComposing(e)) return
    e.preventDefault()
    void send()
}

function onAskEnter(e: KeyboardEvent) {
    if (isImeComposing(e)) return
    e.preventDefault()
    void approve()
}

function startRunningUi(sid: string, label: string) {
    runningBySession[sid] = true
    startedBySession[sid] = Date.now()
    thinkingBySession[sid] = label
    canContinueBySession[sid] = false
    pendingBySession[sid] = null
}

async function send() {
    const text = input.value.trim()
    if (!text || running.value) return
    if (!props.sessionId) {
        ElMessage.warning('请先连接 SSH 会话')
        return
    }
    const sid = props.sessionId
    const wasEditing = editingLast.value
    editingLast.value = false
    if (wasEditing) {
        const idx = lastUserIndex.value
        if (idx >= 0) {
            histories[sid] = entries.value.slice(0, idx)
        }
    }
    push(sid, { kind: 'user', text })
    input.value = ''
    startRunningUi(sid, '正在思考')
    try {
        if (model.value) await AgentService.SetModel(sid, model.value).catch(() => undefined)
        if (wasEditing) await AgentService.RetryWith(sid, text)
        else await AgentService.Send(sid, text, authMode.value)
    } catch (e: any) {
        runningBySession[sid] = false
        thinkingBySession[sid] = null
        push(sid, { kind: 'notice', text: `⚠️ ${e?.message || e}`, error: true })
    }
}

function editLastUser() {
    if (running.value) return
    const idx = lastUserIndex.value
    if (idx < 0) return
    const e = entries.value[idx]
    if (e.kind !== 'user') return
    input.value = e.text
    editingLast.value = true
}

function cancelEdit() {
    editingLast.value = false
    input.value = ''
}

async function regenerate() {
    const sid = props.sessionId
    if (!sid || running.value) return
    const idx = lastUserIndex.value
    if (idx < 0) return
    // 只保留到用户消息，后面的回答/命令/提示都重新生成
    histories[sid] = entries.value.slice(0, idx + 1)
    editingLast.value = false
    startRunningUi(sid, '正在重新生成')
    try {
        if (model.value) await AgentService.SetModel(sid, model.value).catch(() => undefined)
        await AgentService.Retry(sid)
    } catch (e: any) {
        runningBySession[sid] = false
        thinkingBySession[sid] = null
        push(sid, { kind: 'notice', text: `⚠️ ${e?.message || e}`, error: true })
    }
}

async function continueTurn() {
    const sid = props.sessionId
    if (!sid || running.value) return
    const list = histories[sid]
    if (list && list.length) {
        const last = list[list.length - 1]
        if (last.kind === 'notice' && last.error) list.pop()
    }
    startRunningUi(sid, '正在继续')
    try {
        if (model.value) await AgentService.SetModel(sid, model.value).catch(() => undefined)
        await AgentService.Continue(sid)
    } catch (e: any) {
        runningBySession[sid] = false
        thinkingBySession[sid] = null
        push(sid, { kind: 'notice', text: `⚠️ ${e?.message || e}`, error: true })
    }
}

// ---------- 引用上下文 / 导出 ----------

const ctxVisible = ref(false)
const ctxLoading = ref(false)

function appendInput(snippet: string) {
    const base = (input.value || '').replace(/\s+$/, '')
    input.value = base ? `${base}\n${snippet}` : snippet.trim()
}

async function insertContext(kind: 'cwd' | 'output' | 'selection') {
    if (!props.sessionId) return
    if (kind === 'selection') {
        const sel = selectedTerminalText.value
        if (!sel) {
            ElMessage.info('请先在终端里选中文本')
            return
        }
        appendInput(`【选中的终端文本】\n\`\`\`\`\n${sel}\n\`\`\`\``)
        ctxVisible.value = false
        return
    }
    ctxLoading.value = true
    try {
        const info: AgentContextInfo = await AgentService.ContextInfo(props.sessionId)
        if (kind === 'cwd') {
            appendInput(`当前目录：${info.cwd || '未知'}`)
        } else {
            const out = (info.recentOutput || '').trim()
            if (!out) {
                ElMessage.info('终端最近没有输出可引用')
                return
            }
            appendInput(`【终端最近输出】\n\`\`\`\`\n${out}\n\`\`\`\``)
        }
        ctxVisible.value = false
    } catch (e: any) {
        ElMessage.error(`获取终端上下文失败：${e?.message || e}`)
    } finally {
        ctxLoading.value = false
    }
}

function buildMarkdown(): string {
    const lines: string[] = ['# Spark AI 对话', '']
    for (const e of entries.value) {
        if (e.kind === 'user') {
            lines.push('## 用户', '', e.text, '')
        } else if (e.kind === 'reply') {
            lines.push('## AI 助手', '', e.text, '')
            if (e.meta) lines.push(`> ${e.meta}`, '')
        } else if (e.kind === 'reasoning') {
            lines.push('<details><summary>思考过程</summary>', '', '````', e.text, '````', '', '</details>', '')
        } else if (e.kind === 'notice') {
            lines.push(`> ${e.text}`, '')
        } else if (e.kind === 'exec') {
            lines.push(`### 命令${e.reason ? `：${e.reason}` : ''}`, '', '```bash', e.command, '```', '')
            if (e.why) lines.push(`> ${e.why}`, '')
            lines.push(`状态：${statusText(e)}`, '')
            if (e.output) lines.push('```', e.output, '```', '')
        }
    }
    return lines.join('\n')
}

async function exportMarkdown() {
    if (!entries.value.length) return
    const stamp = new Date().toISOString().slice(0, 19).replace(/[:T]/g, '-')
    try {
        const path = await AgentService.ExportMarkdown(`spark-ai-${stamp}.md`, buildMarkdown())
        if (path) ElMessage.success(`已导出到 ${path}`)
    } catch (e: any) {
        ElMessage.error(`导出失败：${e?.message || e}`)
    }
}

async function stop() {
    if (props.sessionId) await AgentService.Cancel(props.sessionId).catch(() => undefined)
}

async function approve() {
    const p = pendingBySession[props.sessionId]
    if (!p) return
    const cmd = p.edited.trim()
    if (!cmd) {
        ElMessage.warning('命令不能为空')
        return
    }
    pendingBySession[props.sessionId] = null
    await AgentService.Respond(props.sessionId, true, cmd).catch((e: any) => ElMessage.error(e?.message || String(e)))
}

async function reject() {
    pendingBySession[props.sessionId] = null
    await AgentService.Respond(props.sessionId, false, '').catch(() => undefined)
}

async function clear() {
    const ok = await showConfirmDialog('清空对话', '确定清空当前对话？该对话的历史记录也会一并删除。', true, '清空')
    if (!ok) return
    histories[props.sessionId] = []
    runningBySession[props.sessionId] = false
    pendingBySession[props.sessionId] = null
    thinkingBySession[props.sessionId] = null
    canContinueBySession[props.sessionId] = false
    editingLast.value = false
    await AgentService.Clear(props.sessionId).catch(() => undefined)
    activeConvId.value = 0
    await refreshConversations()
}

// ---------- 事件 ----------

function lastExec(sid: string): ExecEntry | null {
    const list = histories[sid] ?? []
    for (let i = list.length - 1; i >= 0; i--) {
        if (list[i].kind === 'exec') return list[i] as ExecEntry
    }
    return null
}

function lastReply(sid: string): ReplyEntry | null {
    const list = histories[sid] ?? []
    const last = list[list.length - 1]
    return last && last.kind === 'reply' ? (last as ReplyEntry) : null
}

function statusText(e: ExecEntry): string {
    switch (e.status) {
        case 'pending':
            return '待确认'
        case 'running':
            return '执行中'
        case 'rejected':
            return '已拒绝'
        case 'blocked':
            return '已被规则拦截'
        case 'interrupted':
            return '已中断'
        case 'done': {
            const base = e.exitCode === null ? '完成' : `exit=${e.exitCode}`
            if (e.startedAt && e.endedAt) {
                const ms = e.endedAt - e.startedAt
                return `${base} · ${ms < 1000 ? `${ms}ms` : `${(ms / 1000).toFixed(1)}s`}`
            }
            return base
        }
    }
}

function statusClass(e: ExecEntry): string {
    if (e.status === 'rejected' || e.status === 'blocked') return 'bad'
    if (e.status === 'done' && e.exitCode !== 0) return 'bad'
    if (e.status === 'pending' || e.status === 'interrupted') return 'warn'
    if (e.status === 'running') return 'run'
    return ''
}

// agent:reply —— 流式增量；done 表示这条消息结束
function onReply(evt: any) {
    const d = evt?.data as AgentReply | undefined
    if (!d?.sessionId) return
    if (d.done) {
        const last = lastReply(d.sessionId)
        if (last) last.streaming = false
        if (d.error) {
            if (last) {
                last.text = last.text ? `${last.text}\n\n> ⚠️ ${d.error}` : `⚠️ ${d.error}`
            } else {
                push(d.sessionId, { kind: 'notice', text: `⚠️ ${d.error}`, error: true })
            }
        }
        scrollToLatest()
        return
    }
    if (!d.content) return
    const last = lastReply(d.sessionId)
    if (last && last.streaming) {
        last.text += d.content
    } else {
        push(d.sessionId, { kind: 'reply', text: d.content, streaming: true })
    }
    scrollToLatest()
}

// agent:step —— thinking / propose / running / rejected / blocked
function onStep(evt: any) {
    const d = evt?.data as AgentStep | undefined
    if (!d?.sessionId) return
    const sid = d.sessionId
    switch (d.status) {
        case 'thinking':
            thinkingBySession[sid] = d.reason || '正在思考'
            break
        case 'propose':
            thinkingBySession[sid] = null
            push(sid, {
                kind: 'exec',
                step: d.step,
                command: d.command || '',
                reason: d.reason,
                why: d.why,
                status: 'pending',
                output: '',
                exitCode: null,
                collapsed: true,
            })
            break
        case 'running': {
            thinkingBySession[sid] = null
            // 运行中切换授权模式后后端可能直接放行了待确认命令，清掉残留确认框
            pendingBySession[sid] = null
            const e = lastExec(sid)
            if (e) {
                e.status = 'running'
                e.command = d.command || e.command
                e.startedAt = Date.now()
            }
            break
        }
        case 'rejected': {
            const e = lastExec(sid)
            if (e) {
                e.status = 'rejected'
                e.collapsed = false
            }
            break
        }
        case 'blocked':
            // 被「不允许串联」之类的规则挡下的命令：展示出来，然后 AI 会自动改
            thinkingBySession[sid] = null
            push(sid, {
                kind: 'exec',
                step: d.step,
                command: d.command || '',
                reason: d.reason,
                why: d.why,
                status: 'blocked',
                output: '',
                exitCode: null,
                collapsed: false,
            })
            break
    }
}

function onAsk(evt: any) {
    const d = evt?.data as AgentAsk | undefined
    if (!d?.sessionId) return
    thinkingBySession[d.sessionId] = null
    pendingBySession[d.sessionId] = { ask: d, edited: d.command }
    scrollToLatest(true)
}

function onOutput(evt: any) {
    const d = evt?.data as AgentOutput | undefined
    if (!d?.sessionId) return
    const e = lastExec(d.sessionId)
    if (e) {
        e.command = d.command
        e.output = d.output
        e.exitCode = d.exitCode
        e.status = 'done'
        e.endedAt = Date.now()
        // 出错时自动展开，省去一次点击
        e.collapsed = d.exitCode === 0
    }
    scrollToLatest()
}

// agent:reasoning —— 一步的思考过程（一次性给出，默认折叠）
function onReasoning(evt: any) {
    const d = evt?.data as AgentReasoning | undefined
    if (!d?.sessionId || !d.text) return
    const sid = d.sessionId
    thinkingBySession[sid] = null
    const entry: ReasoningEntry = {
        kind: 'reasoning',
        step: d.step,
        text: d.text,
        durationMs: d.durationMs || 0,
        collapsed: true,
    }
    const list = ensure(sid)
    // 流式回答的气泡已经先显示了：把思考过程插到它前面
    if (list.length > 0 && list[list.length - 1].kind === 'reply') {
        list.splice(list.length - 1, 0, entry)
    } else {
        list.push(entry)
    }
    scrollToLatest()
}

function formatTurnMeta(sid: string, usage?: TokenUsage | null): string {
    const parts: string[] = []
    const started = startedBySession[sid]
    if (started) {
        const secs = (Date.now() - started) / 1000
        parts.push(`耗时 ${secs.toFixed(1)}s`)
    }
    if (usage && (usage.totalTokens || usage.promptTokens || usage.completionTokens)) {
        parts.push(`输入 ${usage.promptTokens} / 输出 ${usage.completionTokens} tokens`)
    }
    return parts.join(' · ')
}

function onDone(evt: any) {
    const d = evt?.data as AgentDone | undefined
    if (!d?.sessionId) return
    const sid = d.sessionId
    runningBySession[sid] = false
    pendingBySession[sid] = null
    thinkingBySession[sid] = null
    const last = lastReply(sid)
    if (last) last.streaming = false
    // 把本轮耗时 / token 用量挂到最后一条回答上（没有回答则作为低调提示）
    const meta = formatTurnMeta(sid, d.usage)
    delete startedBySession[sid]
    if (meta) {
        if (last) last.meta = meta
        else if (!d.error) push(sid, { kind: 'notice', text: meta })
    }
    canContinueBySession[sid] =
        !!d.error || d.summary === '已取消' || d.summary === 'SSH 会话已断开'
    if (d.error) {
        push(sid, { kind: 'notice', text: `⚠️ ${d.error}`, error: true })
    } else if (d.summary && d.summary !== '已取消' && d.summary !== '已由用户取消') {
        push(sid, { kind: 'notice', text: d.summary })
    }
    // 第一条消息之后后端才创建持久化记录，这里同步到它的 id 并落盘
    void syncActiveConversation().then(() => scheduleSave())
}

onMounted(() => {
    AIService.GetConfig()
        .then((cfg) => {
            globalModel.value = cfg.model
            if (props.sessionId) applySessionModel(props.sessionId)
        })
        .catch(() => undefined)
    AIService.ListModels()
        .then((ids) => {
            if (ids && ids.length) modelList.value = ids
        })
        .catch(() => undefined)
    unsubs.push(Events.On(EVENTS.agentReply, onReply))
    unsubs.push(Events.On(EVENTS.agentStep, onStep))
    unsubs.push(Events.On(EVENTS.agentAsk, onAsk))
    unsubs.push(Events.On(EVENTS.agentOutput, onOutput))
    unsubs.push(Events.On(EVENTS.agentReasoning, onReasoning))
    unsubs.push(Events.On(EVENTS.agentDone, onDone))
    unsubs.push(Events.On(EVENTS.sessionClosed, (evt: any) => {
        const sid = evt?.data?.sessionId
        if (sid) {
            delete histories[sid]
            delete runningBySession[sid]
            delete pendingBySession[sid]
            delete thinkingBySession[sid]
            delete startedBySession[sid]
            delete canContinueBySession[sid]
            delete sessionModels[sid]
            delete authModes[sid]
            restoredSessions.delete(sid)
            // 历史记录留在数据库里，重连同一台服务器后还能找回
            if (sid === props.sessionId) {
                activeConvId.value = 0
                conversations.value = []
                serverKey.value = ''
            }
        }
    }))
    void initSession()
})

watch(() => props.sessionId, () => {
    editingLast.value = false
    ctxVisible.value = false
})

// 只在对话进行中开启计时器更新「思考中（N s）」文案，闲着不占资源
watchEffect((onCleanup) => {
    if (!running.value) {
        thinkingLabel.value = ''
        return
    }
    const sid = props.sessionId
    const update = () => {
        const base = thinkingBySession[sid]
        if (!base) { thinkingLabel.value = ''; return }
        const started = startedBySession[sid]
        if (!started) { thinkingLabel.value = base; return }
        const secs = Math.max(1, Math.round((Date.now() - started) / 1000))
        thinkingLabel.value = `${base}（${secs}s）`
    }
    update()
    thinkingTimer = setInterval(update, 1000)
    onCleanup(() => {
        if (thinkingTimer !== null) {
            clearInterval(thinkingTimer)
            thinkingTimer = null
        }
    })
})

onBeforeUnmount(() => {
    unsubs.forEach((u) => u())
    if (scrollRafId !== null) cancelAnimationFrame(scrollRafId)
    if (thinkingTimer !== null) {
        clearInterval(thinkingTimer)
        thinkingTimer = null
    }
    if (saveTimer !== null) {
        clearTimeout(saveTimer)
        saveTimer = null
        // 面板卸载前把最后一次渲染结果落盘，避免丢掉尾部输出
        void persistTranscript()
    }
})
</script>

<style scoped>
.ai-chat {
    display: flex;
    flex-direction: column;
    height: 100%;
    min-height: 0;
    position: relative;
}

/* ---------- 顶部 ---------- */

.ai-head {
    display: flex;
    align-items: center;
    gap: 8px;
    padding: 6px 10px;
    border-bottom: 1px solid var(--border-color);
    flex-shrink: 0;
}

.ai-title {
    display: flex;
    align-items: center;
    gap: 5px;
    font-size: 12.5px;
    font-weight: 600;
    color: var(--text-primary);
    flex-shrink: 0;
}

.ai-server {
    font-size: 11px;
    color: var(--text-muted);
    font-family: var(--term-font);
    max-width: 150px;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
}

.head-btn {
    border: none;
    background: transparent;
    color: var(--text-secondary);
    cursor: pointer;
    padding: 4px;
    border-radius: 4px;
    display: inline-flex;
    align-items: center;
    font-size: 14px;
    flex-shrink: 0;
}

.head-btn:hover:not(:disabled) {
    color: var(--text-primary);
    background: var(--hover-bg);
}

.head-btn:disabled {
    opacity: 0.4;
    cursor: not-allowed;
}

/* ---------- 历史对话 ---------- */

.hist {
    display: flex;
    flex-direction: column;
    gap: 2px;
    max-height: 340px;
    overflow-y: auto;
}

.hist-head {
    display: flex;
    justify-content: space-between;
    align-items: center;
    gap: 8px;
    font-size: 12px;
    font-weight: 600;
    color: var(--text-primary);
    padding: 2px 4px 6px;
    border-bottom: 1px solid var(--border-color);
    margin-bottom: 4px;
}

.hist-server {
    font-family: var(--term-font);
    font-size: 11px;
    font-weight: 400;
    color: var(--text-muted);
    max-width: 150px;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
}

.hist-empty {
    font-size: 12px;
    color: var(--text-muted);
    padding: 10px 4px;
    text-align: center;
}

.hist-item {
    display: flex;
    align-items: center;
    gap: 2px;
    padding: 6px;
    border-radius: 6px;
    cursor: pointer;
}

.hist-item:hover {
    background: var(--hover-bg);
}

.hist-item.active {
    background: var(--active-bg);
}

.hist-item.active .hist-name {
    color: var(--active-text);
}

.hist-main {
    flex: 1;
    min-width: 0;
}

.hist-name {
    font-size: 12.5px;
    color: var(--text-primary);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
}

.hist-time {
    font-size: 11px;
    color: var(--text-muted);
    margin-top: 2px;
}

.ai-model {
    width: 140px;
    flex-shrink: 0;
}

/* ---------- 消息区 ---------- */

.ai-body {
    flex: 1;
    min-height: 0;
    overflow-y: auto;
    padding: 12px 10px 4px;
    display: flex;
    flex-direction: column;
    gap: 12px;
}

.row {
    display: flex;
    gap: 8px;
    align-items: flex-start;
    max-width: 100%;
}

.row.end {
    justify-content: flex-end;
}

.avatar {
    flex-shrink: 0;
    width: 24px;
    height: 24px;
    border-radius: 50%;
    background: var(--active-bg);
    color: var(--active-text);
    display: flex;
    align-items: center;
    justify-content: center;
    font-size: 13px;
    margin-top: 2px;
}

.bubble.user {
    max-width: 84%;
    padding: 7px 11px;
    border-radius: 12px 12px 3px 12px;
    background: var(--active-bg);
    color: var(--active-text);
    font-size: 12.5px;
    line-height: 1.6;
    white-space: pre-wrap;
    word-break: break-word;
}

.ai-msg {
    flex: 1;
    min-width: 0;
    font-size: 12.5px;
    line-height: 1.65;
    color: var(--text-primary);
    position: relative;
}

/* 流式输出的纯文本占位：逻辑与最终 Markdown 视图保持一致的字号/行高 */
.md-stream {
    white-space: pre-wrap;
    word-break: break-word;
    font-size: 12.5px;
    line-height: 1.65;
}

/* Markdown 预览：去掉 md-editor 自带的边框/背景/内边距，融进对话流 */
.ai-msg :deep(.md-body),
.ai-msg :deep(.md-editor-preview-wrapper) {
    padding: 0;
    margin: 0;
    background: transparent;
    color: var(--text-primary);
    font-size: 12.5px;
    line-height: 1.65;
}

.ai-msg :deep(.md-editor-preview) {
    font-size: 12.5px;
    line-height: 1.65;
    background: transparent;
    color: var(--text-primary);
    word-break: break-word;
}

.ai-msg :deep(.md-editor-preview h1),
.ai-msg :deep(.md-editor-preview h2),
.ai-msg :deep(.md-editor-preview h3),
.ai-msg :deep(.md-editor-preview h4) {
    font-size: 13.5px;
    margin: 10px 0 6px;
    border-bottom: none;
    padding-bottom: 0;
}

.ai-msg :deep(.md-editor-preview p) {
    margin: 6px 0;
}

.ai-msg :deep(.md-editor-preview ul),
.ai-msg :deep(.md-editor-preview ol) {
    padding-left: 20px;
    margin: 6px 0;
}

.ai-msg :deep(.md-editor-preview pre) {
    background: var(--term-bg);
    border-radius: 6px;
    padding: 8px 10px;
    margin: 8px 0;
    overflow-x: auto;
}

.ai-msg :deep(.md-editor-preview code) {
    font-family: var(--term-font);
    font-size: 11.5px;
}

.ai-msg :deep(.md-editor-preview table) {
    border-collapse: collapse;
    font-size: 12px;
}

.ai-msg :deep(.md-editor-preview th),
.ai-msg :deep(.md-editor-preview td) {
    border: 1px solid var(--border-color);
    padding: 3px 7px;
}

.ai-msg :deep(.md-editor-preview blockquote) {
    margin: 6px 0;
    padding-left: 10px;
    border-left: 3px solid var(--border-strong);
    color: var(--text-secondary);
}

.caret {
    display: inline-block;
    width: 7px;
    height: 13px;
    margin-left: 2px;
    vertical-align: text-bottom;
    background: var(--accent);
    animation: blink 1s steps(2, start) infinite;
}

@keyframes blink {
    50% {
        opacity: 0;
    }
}

.msg-actions {
    display: flex;
    gap: 2px;
    margin-top: 2px;
    opacity: 0;
    transition: opacity 0.15s;
}

.ai-msg:hover .msg-actions {
    opacity: 1;
}

.mini {
    border: none;
    background: transparent;
    color: var(--text-muted);
    cursor: pointer;
    padding: 1px 3px;
    border-radius: 4px;
    font-size: 11px;
    display: inline-flex;
    align-items: center;
}

.mini:hover {
    color: var(--text-primary);
    background: var(--hover-bg);
}

/* ---------- 空状态 ---------- */

.ai-empty {
    flex: 1;
    display: flex;
    flex-direction: column;
    align-items: center;
    justify-content: center;
    gap: 10px;
    text-align: center;
    padding: 0 8px;
}

.empty-title {
    font-size: 12.5px;
    color: var(--text-secondary);
    line-height: 1.6;
}

.chips {
    display: flex;
    flex-wrap: wrap;
    gap: 6px;
    justify-content: center;
}

.chip {
    font-size: 12px;
    padding: 4px 10px;
    border-radius: 999px;
    border: 1px solid var(--border-color);
    background: transparent;
    color: var(--text-secondary);
    cursor: pointer;
    transition: all 0.15s;
}

.chip:hover:not(:disabled) {
    border-color: var(--accent);
    color: var(--accent);
}

.chip:disabled {
    opacity: 0.45;
    cursor: not-allowed;
}

/* ---------- 提示 / 思考中 ---------- */

.notice {
    align-self: center;
    font-size: 11.5px;
    color: var(--text-muted);
    text-align: center;
    max-width: 92%;
}

.notice.err {
    color: #f56c6c;
}

.thinking {
    display: flex;
    align-items: center;
    gap: 7px;
    font-size: 12.5px;
    color: var(--text-secondary);
    padding-top: 3px;
}

.dots {
    display: inline-flex;
    gap: 3px;
}

.dots i {
    width: 4px;
    height: 4px;
    border-radius: 50%;
    background: var(--accent);
    animation: bounce 1.2s infinite ease-in-out;
}

.dots i:nth-child(2) {
    animation-delay: 0.15s;
}

.dots i:nth-child(3) {
    animation-delay: 0.3s;
}

@keyframes bounce {

    0%,
    60%,
    100% {
        opacity: 0.3;
        transform: translateY(0);
    }

    30% {
        opacity: 1;
        transform: translateY(-3px);
    }
}

/* ---------- 命令卡片 ---------- */

.exec {
    border: 1px solid var(--border-color);
    background: var(--term-bg);
    border-radius: 8px;
    padding: 6px 9px;
    max-width: 100%;
    min-width: 0;
}

.exec.pending {
    border-color: #e6a23c;
}

.exec.rejected,
.exec.blocked {
    border-color: rgba(245, 108, 108, 0.55);
}

.exec-head {
    display: flex;
    align-items: flex-start;
    gap: 6px;
    cursor: pointer;
}

.exec-caret {
    flex-shrink: 0;
    color: var(--text-muted);
    margin-top: 2px;
    font-size: 12px;
}

.exec-cmd {
    flex: 1;
    min-width: 0;
    font-size: 12px;
    color: var(--text-primary);
    word-break: break-all;
    white-space: pre-wrap;
}

.exec-status {
    flex-shrink: 0;
    font-size: 11px;
    color: var(--text-muted);
}

.exec-status.run {
    color: var(--accent);
}

.exec-status.warn {
    color: #e6a23c;
}

.exec-status.bad {
    color: #f56c6c;
}

.exec-reason {
    font-size: 11.5px;
    color: var(--text-secondary);
    margin-top: 4px;
    padding-left: 18px;
}

.exec-why {
    font-size: 11.5px;
    color: #e6a23c;
    margin-top: 3px;
    padding-left: 18px;
}

.exec-body {
    margin-top: 5px;
    padding-left: 18px;
}

.exec-tools {
    display: flex;
    justify-content: flex-end;
    gap: 2px;
}

.exec-output {
    margin: 2px 0 0;
    font-size: 11.5px;
    line-height: 1.5;
    color: var(--text-primary);
    white-space: pre-wrap;
    word-break: break-all;
    max-height: 220px;
    overflow-y: auto;
    background: var(--hover-bg);
    border-radius: 5px;
    padding: 6px 8px;
}

.exec-running {
    font-size: 11.5px;
    color: var(--text-muted);
    padding: 2px 0;
}

/* ---------- 思考过程 ---------- */

.reasoning {
    flex: 1;
    min-width: 0;
    border: 1px solid var(--border-color);
    background: var(--hover-bg);
    border-radius: 8px;
    padding: 5px 8px;
}

.reasoning-head {
    display: flex;
    align-items: center;
    gap: 5px;
    cursor: pointer;
    font-size: 11.5px;
    color: var(--text-secondary);
    user-select: none;
}

.reasoning-head .exec-caret {
    margin-top: 0;
}

.reasoning-copy {
    margin-left: auto;
}

.reasoning-body {
    margin: 6px 0 0;
    font-size: 11.5px;
    line-height: 1.55;
    color: var(--text-muted);
    white-space: pre-wrap;
    word-break: break-word;
    max-height: 220px;
    overflow-y: auto;
    font-family: var(--term-font);
}

.msg-meta {
    margin-left: 4px;
    font-size: 10.5px;
    color: var(--text-muted);
    white-space: nowrap;
}

.user-edit {
    align-self: center;
    margin-left: 4px;
    flex-shrink: 0;
}

/* ---------- 输入区扩展 ---------- */

.edit-hint {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    font-size: 11px;
    color: #e6a23c;
    padding: 0 2px 4px;
    border-bottom: 1px dashed var(--border-color);
    margin-bottom: 4px;
}

.edit-hint .mini {
    display: inline-flex;
    align-items: center;
    border: none;
    background: transparent;
    color: var(--text-secondary);
    cursor: pointer;
    font-size: 11px;
    padding: 1px 4px;
}

.ctx-btn {
    display: inline-flex;
    align-items: center;
    gap: 3px;
    border: 1px solid var(--border-color);
    background: transparent;
    color: var(--text-secondary);
    border-radius: 5px;
    font-size: 11.5px;
    padding: 2px 6px;
    cursor: pointer;
    flex-shrink: 0;
    height: 24px;
}

.ctx-btn:hover {
    color: var(--accent);
    border-color: var(--accent);
}

.ctx-menu {
    display: flex;
    flex-direction: column;
    gap: 2px;
}

.ctx-item {
    text-align: left;
    border: none;
    background: transparent;
    color: var(--text-primary);
    font-size: 12px;
    padding: 6px 8px;
    border-radius: 5px;
    cursor: pointer;
}

.ctx-item:hover:not(:disabled) {
    background: var(--hover-bg);
    color: var(--accent);
}

.ctx-item:disabled {
    opacity: 0.45;
    cursor: not-allowed;
}

/* ---------- 回到底部 ---------- */

.to-bottom {
    position: absolute;
    right: 14px;
    bottom: 116px;
    width: 28px;
    height: 28px;
    border-radius: 50%;
    border: 1px solid var(--border-color);
    background: var(--panel-bg);
    color: var(--text-secondary);
    cursor: pointer;
    display: flex;
    align-items: center;
    justify-content: center;
    box-shadow: 0 2px 8px rgba(0, 0, 0, 0.25);
    z-index: 5;
}

.to-bottom:hover {
    color: var(--accent);
    border-color: var(--accent);
}

/* ---------- 待确认 ---------- */

.ask {
    flex-shrink: 0;
    margin: 0 10px 8px;
    border: 1px solid #e6a23c;
    background: rgba(230, 162, 60, 0.08);
    border-radius: 8px;
    padding: 8px 10px;
    display: flex;
    flex-direction: column;
    gap: 6px;
}

.ask-title {
    display: flex;
    align-items: center;
    gap: 5px;
    font-size: 12.5px;
    font-weight: 600;
    color: #e6a23c;
}

.ask .exec-reason,
.ask .exec-why {
    padding-left: 0;
    margin-top: 0;
}

.ask-input :deep(.el-textarea__inner) {
    font-size: 12px;
    font-family: var(--term-font);
    line-height: 1.5;
}

.ask-actions {
    display: flex;
    gap: 6px;
}

/* ---------- 输入区 ---------- */

.composer {
    flex-shrink: 0;
    margin: 0 10px 10px;
    border: 1px solid var(--border-color);
    border-radius: 10px;
    background: var(--panel-bg);
    padding: 6px 8px 4px;
    transition: border-color 0.15s;
}

.composer:focus-within {
    border-color: var(--accent);
}

.composer :deep(.el-textarea__inner) {
    font-size: 12.5px;
    line-height: 1.55;
    padding: 2px 2px 4px;
    box-shadow: none;
    background: transparent;
}

.composer-bar {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 4px 5px;
    padding-top: 2px;
}

.bar-spacer {
    flex: 1;
    min-width: 0;
}

.ai-model {
    width: 112px;
}

.ai-auth {
    width: 104px;
}

.send {
    width: 26px;
    height: 26px;
    border-radius: 50%;
    border: none;
    background: var(--accent);
    color: #fff;
    cursor: pointer;
    display: flex;
    align-items: center;
    justify-content: center;
    font-size: 13px;
    flex-shrink: 0;
}

.send:disabled {
    opacity: 0.4;
    cursor: not-allowed;
}

.send.stop {
    background: #f56c6c;
}

.send:not(:disabled):hover {
    filter: brightness(1.12);
}
</style>