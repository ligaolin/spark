<template>
    <el-dialog :model-value="modelValue" width="560px" top="12vh" :show-close="false" :close-on-click-modal="true"
        class="cmd-palette-dialog" @update:model-value="(v: boolean) => emit('update:modelValue', v)" @opened="focusInput"
        @closed="reset">
        <div class="cp-wrap">
            <el-input ref="inputRef" v-model="query" size="large" placeholder="输入命令或页面名称，↑↓ 选择，Enter 执行，Esc 关闭"
                clearable @keydown="onKeydown" />
            <div class="cp-list">
                <div v-for="(cmd, idx) in filtered" :key="cmd.id" class="cp-item"
                    :class="{ active: idx === activeIndex }" @mouseenter="activeIndex = idx" @click="run(cmd)">
                    <span class="cp-label">{{ cmd.label }}</span>
                    <span class="cp-hint">{{ cmd.hint }}</span>
                </div>
                <div v-if="!filtered.length" class="cp-empty">没有匹配的命令</div>
            </div>
        </div>
    </el-dialog>
</template>

<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import type { InputInstance } from 'element-plus'
import { useSettingsStore } from '../stores/settings'
import { emit as emitBus } from '../utils/bus'

interface Command {
    id: string
    label: string
    hint: string
    keywords: string
    run: () => void
}

const props = defineProps<{ modelValue: boolean }>()
const emit = defineEmits<{ (e: 'update:modelValue', v: boolean): void }>()

const router = useRouter()
const settings = useSettingsStore()

const query = ref('')
const activeIndex = ref(0)
const inputRef = ref<InputInstance>()

const commands = computed<Command[]>(() => {
    const nav = (path: string) => () => { void router.push(path) }
    return [
        { id: 'nav:/terminal', label: '打开 SSH 终端', hint: '页面', keywords: 'ssh terminal 终端', run: nav('/terminal') },
        { id: 'nav:/local-terminal', label: '打开本地终端', hint: '页面', keywords: 'local terminal 本地 终端 shell', run: nav('/local-terminal') },
        { id: 'nav:/connections', label: '打开连接管理', hint: '页面', keywords: 'connections 连接 服务器', run: nav('/connections') },
        { id: 'nav:/ftp', label: '打开 FTP 文件', hint: '页面', keywords: 'ftp 文件', run: nav('/ftp') },
        { id: 'nav:/documents', label: '打开文档管理', hint: '页面', keywords: 'documents 文档 笔记', run: nav('/documents') },
        { id: 'nav:/sites', label: '打开站点管理', hint: '页面', keywords: 'sites 站点 收藏', run: nav('/sites') },
        { id: 'nav:/remote-editor', label: '打开编辑器', hint: '页面', keywords: 'editor 编辑器 代码', run: nav('/remote-editor') },
        { id: 'nav:/rest', label: '打开 REST 请求', hint: '页面', keywords: 'rest http api 请求 压测', run: nav('/rest') },
        { id: 'nav:/settings', label: '打开设置', hint: '页面', keywords: 'settings 设置 配置', run: nav('/settings') },
        { id: 'terminal.new', label: '新建 SSH 会话', hint: '终端', keywords: 'new ssh 新建 会话', run: () => { void router.push('/terminal'); emitBus('terminal:new') } },
        { id: 'terminal.close', label: '关闭当前终端标签', hint: '终端', keywords: 'close 关闭 标签', run: () => emitBus('terminal:close-tab') },
        { id: 'panel.toggle', label: '开关终端信息面板', hint: '终端', keywords: 'panel 面板 文件 运维', run: () => emitBus('terminal:toggle-panel') },
        {
            id: 'theme.toggle',
            label: '切换明暗主题',
            hint: '外观',
            keywords: 'theme dark light 主题 暗色 亮色',
            run: () => {
                const next: 'dark' | 'light' = settings.theme === 'dark' ? 'light' : 'dark'
                void settings.setTheme(next).catch(() => undefined)
            },
        },
    ]
})

const filtered = computed(() => {
    const q = query.value.trim().toLowerCase()
    if (!q) return commands.value
    const tokens = q.split(/\s+/)
    return commands.value.filter((c) => {
        const hay = `${c.label} ${c.keywords}`.toLowerCase()
        return tokens.every((t) => hay.includes(t))
    })
})

watch(filtered, () => {
    activeIndex.value = 0
})

watch(
    () => props.modelValue,
    (v) => {
        if (v) {
            query.value = ''
            activeIndex.value = 0
        }
    },
)

function focusInput() {
    void nextTick(() => inputRef.value?.focus())
}

function reset() {
    query.value = ''
    activeIndex.value = 0
}

function onKeydown(e: KeyboardEvent) {
    if (e.key === 'ArrowDown') {
        e.preventDefault()
        if (filtered.value.length) activeIndex.value = (activeIndex.value + 1) % filtered.value.length
    } else if (e.key === 'ArrowUp') {
        e.preventDefault()
        if (filtered.value.length) {
            activeIndex.value = (activeIndex.value - 1 + filtered.value.length) % filtered.value.length
        }
    } else if (e.key === 'Enter') {
        e.preventDefault()
        const cmd = filtered.value[activeIndex.value]
        if (cmd) run(cmd)
    } else if (e.key === 'Escape') {
        e.preventDefault()
        emit('update:modelValue', false)
    }
}

function run(cmd: Command) {
    emit('update:modelValue', false)
    cmd.run()
}
</script>

<style scoped>
.cp-wrap {
    display: flex;
    flex-direction: column;
    gap: 10px;
}

.cp-list {
    max-height: 46vh;
    overflow-y: auto;
    border: 1px solid var(--border-color);
    border-radius: 6px;
    padding: 4px;
}

.cp-item {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 12px;
    padding: 8px 10px;
    border-radius: 5px;
    cursor: pointer;
    font-size: 13px;
}

.cp-item.active {
    background: var(--active-bg);
    color: var(--active-text);
}

.cp-hint {
    font-size: 11.5px;
    color: var(--text-muted);
    flex-shrink: 0;
}

.cp-empty {
    padding: 18px 0;
    text-align: center;
    font-size: 12.5px;
    color: var(--text-muted);
}
</style>
