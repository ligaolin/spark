<template>
    <el-dialog :model-value="modelValue" title="Shell 集成" width="600px" append-to-body
        @update:model-value="(v: boolean) => emit('update:modelValue', v)">
        <div class="si-body">
            <div v-if="loading" class="si-loading">正在检测远端 Shell…</div>
            <div v-else-if="error" class="si-error">{{ error }}</div>
            <template v-else-if="info">
                <div class="si-row">
                    <span class="si-label">远端 Shell</span>
                    <span class="mono-inline">{{ info.shell }}</span>
                    <span class="si-label" style="margin-left: 12px">配置文件</span>
                    <span class="mono-inline">{{ info.rcFile }}</span>
                </div>
                <div class="si-row">
                    <span class="si-label">当前状态</span>
                    <el-tag size="small" :type="info.installed ? 'success' : 'info'">
                        {{ info.installed ? '已安装' : '未安装' }}
                    </el-tag>
                </div>
                <div class="si-desc">
                    仅在点击「安装」时向上述配置文件写入下面这段带标记的片段，用于在提示符前上报工作目录（OSC 7），
                    让 Spark 断线重连时恢复到上次所在目录。不会改动你已有的配置，可随时点「卸载」按标记整块移除；
                    对之后新开的终端会话生效。
                </div>
                <pre class="si-code">{{ info.snippet }}</pre>
            </template>
        </div>
        <template #footer>
            <div class="si-foot">
                <el-button v-if="info?.snippet" size="small" :disabled="!info" @click="copySnippet">复制片段</el-button>
                <el-button v-if="info?.installed" size="small" type="danger" :loading="busy" @click="uninstall">
                    卸载
                </el-button>
                <el-button v-if="info?.snippet" size="small" type="primary" :loading="busy" @click="install">
                    {{ info?.installed ? '重新写入' : '安装' }}
                </el-button>
                <el-button size="small" @click="emit('update:modelValue', false)">关闭</el-button>
            </div>
        </template>
    </el-dialog>
</template>

<script setup lang="ts">
import { ref, watch } from 'vue'
import { ElMessage } from 'element-plus'
import { Clipboard } from '@wailsio/runtime'
import { TerminalService } from '../utils/wails'
import type { ShellIntegrationInfo } from '../utils/wails'

const props = defineProps<{
    modelValue: boolean
    sessionId: string
}>()

const emit = defineEmits<{ (e: 'update:modelValue', v: boolean): void }>()

const loading = ref(false)
const busy = ref(false)
const error = ref('')
const info = ref<ShellIntegrationInfo | null>(null)

async function load() {
    if (!props.sessionId) {
        error.value = '当前没有已连接的 SSH 会话'
        info.value = null
        return
    }
    loading.value = true
    error.value = ''
    try {
        info.value = await TerminalService.ShellIntegrationStatus(props.sessionId)
    } catch (e: any) {
        info.value = null
        error.value = `检测失败：${e?.message || e}`
    } finally {
        loading.value = false
    }
}

watch(
    () => [props.modelValue, props.sessionId] as const,
    ([open]) => {
        if (open) void load()
    },
)

async function install() {
    busy.value = true
    try {
        info.value = await TerminalService.InstallShellIntegration(props.sessionId)
        ElMessage.success(`已写入 ${info.value.rcFile}，新开终端后生效`)
    } catch (e: any) {
        ElMessage.error(`安装失败：${e?.message || e}`)
    } finally {
        busy.value = false
    }
}

async function uninstall() {
    busy.value = true
    try {
        info.value = await TerminalService.UninstallShellIntegration(props.sessionId)
        ElMessage.success('已移除 Shell 集成片段')
    } catch (e: any) {
        ElMessage.error(`卸载失败：${e?.message || e}`)
    } finally {
        busy.value = false
    }
}

async function copySnippet() {
    if (!info.value?.snippet) return
    try {
        await Clipboard.SetText(info.value.snippet)
        ElMessage.success('已复制片段')
    } catch (e: any) {
        ElMessage.error(`复制失败：${e?.message || e}`)
    }
}
</script>

<style scoped>
.si-body {
    display: flex;
    flex-direction: column;
    gap: 10px;
}

.si-loading,
.si-error {
    font-size: 13px;
    color: var(--text-secondary);
    padding: 12px 0;
}

.si-error {
    color: #f56c6c;
}

.si-row {
    display: flex;
    align-items: center;
    gap: 8px;
    font-size: 13px;
    flex-wrap: wrap;
}

.si-label {
    color: var(--text-secondary);
    font-size: 12px;
}

.si-desc {
    font-size: 12px;
    line-height: 1.7;
    color: var(--text-secondary);
    background: var(--hover-bg);
    border: 1px solid var(--border-color);
    border-radius: 6px;
    padding: 8px 10px;
}

.si-code {
    margin: 0;
    padding: 10px;
    border: 1px solid var(--border-color);
    border-radius: 6px;
    background: var(--term-bg, #111);
    color: var(--text-primary);
    font-family: var(--term-font, monospace);
    font-size: 12px;
    line-height: 1.5;
    max-height: 220px;
    overflow: auto;
    white-space: pre;
}

.mono-inline {
    font-family: var(--term-font, monospace);
    background: var(--hover-bg);
    border-radius: 3px;
    padding: 1px 4px;
    font-size: 12px;
}

.si-foot {
    display: flex;
    justify-content: flex-end;
    gap: 8px;
}
</style>
