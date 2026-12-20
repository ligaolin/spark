<template>
  <div class="ops-view">
    <div class="ops-toolbar">
      <el-input v-model="keyword" size="small" placeholder="搜索容器 / 镜像 / 端口" clearable class="ops-search" />
      <el-button size="small" :loading="loading" @click="refresh">刷新</el-button>
      <el-switch v-model="auto" size="small" active-text="自动" />
    </div>
    <div v-if="loadError" class="ops-error">{{ loadError }}</div>

    <div class="ops-table">
      <el-table
        :data="filtered"
        size="small"
        height="100%"
        :empty-text="loadError ? '加载失败' : '暂无容器数据'"
        highlight-current-row
        @current-change="select"
        @row-dblclick="showLogs"
      >
        <el-table-column label="名称" min-width="110" prop="name" show-overflow-tooltip>
          <template #default="{ row }">
            <span class="mono">{{ row.name || row.id.slice(0, 12) }}</span>
          </template>
        </el-table-column>
        <el-table-column label="状态" width="82">
          <template #default="{ row }">
            <span class="state" :class="stateClass(row)">{{ row.state }}</span>
          </template>
        </el-table-column>
        <el-table-column label="镜像" min-width="110" prop="image" show-overflow-tooltip />
        <el-table-column label="端口" min-width="100" prop="ports" show-overflow-tooltip />
      </el-table>
    </div>

    <div class="ops-foot">
      <span class="ops-info">
        共 {{ filtered.length }} 个容器<template v-if="selectedRow"> · {{ selectedName }}</template>
      </span>
      <div class="ops-actions">
        <el-button size="small" type="primary" plain :disabled="!canExec || busy" @click="execTerminal">进入终端</el-button>
        <el-button size="small" :disabled="!selectedRow || busy" @click="act('start')">启动</el-button>
        <el-button size="small" :disabled="!selectedRow || busy" @click="act('restart')">重启</el-button>
        <el-button size="small" type="danger" plain :disabled="!selectedRow || busy" @click="act('stop')">停止</el-button>
        <el-button size="small" type="danger" :disabled="!selectedRow || busy" @click="act('remove')">删除</el-button>
        <el-button size="small" :disabled="!selectedRow" @click="showLogs(selectedRow)">日志</el-button>
      </div>
    </div>

    <el-dialog v-model="logVisible" :title="`日志 · ${logName}`" width="780px" append-to-body>
      <div class="log-box">
        <div class="log-bar">
          <el-button size="small" :loading="logLoading" @click="reloadLogs">刷新</el-button>
          <span class="ops-info">最近 200 行（docker logs）</span>
        </div>
        <pre class="log-content">{{ logContent || (logLoading ? '加载中…' : '暂无日志') }}</pre>
      </div>
    </el-dialog>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { ElMessage } from 'element-plus'
import { TerminalService } from '../utils/wails'
import type { DockerContainer } from '../utils/wails'
import { showConfirmDialog } from '../utils/dialog'
import { emit } from '../utils/bus'

const props = defineProps<{
  sessionId: string
  // 面板是否处于激活状态（控制自动刷新）
  active?: boolean
}>()

const AUTO_REFRESH_SECONDS = 5

const containers = ref<DockerContainer[]>([])
const loading = ref(false)
const loadError = ref('')
const keyword = ref('')
const auto = ref(true)
const selectedRow = ref<DockerContainer | null>(null)
const busy = ref(false)
let timer: ReturnType<typeof setInterval> | null = null

const filtered = computed(() => {
  const kw = keyword.value.trim().toLowerCase()
  if (!kw) return containers.value
  return containers.value.filter(
    (c) =>
      c.name.toLowerCase().includes(kw) ||
      c.image.toLowerCase().includes(kw) ||
      c.ports.toLowerCase().includes(kw) ||
      c.state.toLowerCase().includes(kw) ||
      c.id.toLowerCase().includes(kw),
  )
})

const selectedName = computed(() => {
  const c = selectedRow.value
  if (!c) return ''
  return c.name || c.id.slice(0, 12)
})

function stateClass(c: DockerContainer): string {
  if (c.state === 'running') return 'ok'
  if (c.state === 'exited' || c.state === 'dead') return 'bad'
  return 'dim'
}

function select(row: DockerContainer | null) {
  selectedRow.value = row
}

// 只有运行中的容器才能 exec 进终端
const canExec = computed(() => selectedRow.value?.state === 'running')

// 在运行中的容器里打开一个新终端标签（docker exec -it）
function execTerminal() {
  const c = selectedRow.value
  if (!c || c.state !== 'running') return
  // 优先用容器名，名字含特殊字符时退回完整容器 ID，避免拼出奇怪命令
  const ref = /^[A-Za-z0-9][A-Za-z0-9_.-]*$/.test(c.name) ? c.name : c.id
  const name = c.name || c.id.slice(0, 12)
  emit('terminal:docker-exec', {
    sessionId: props.sessionId,
    command: `docker exec -it ${ref} sh || docker exec -it ${ref} bash`,
    title: `docker:${name}`,
  })
}

async function refresh() {
  if (!props.sessionId) return
  loading.value = true
  loadError.value = ''
  try {
    containers.value = (await TerminalService.DockerContainers(props.sessionId)) ?? []
    if (selectedRow.value && !containers.value.some((c) => c.id === selectedRow.value!.id)) {
      selectedRow.value = null
    }
  } catch (e: any) {
    loadError.value = e?.message || String(e)
    containers.value = []
    selectedRow.value = null
  } finally {
    loading.value = false
  }
}

async function act(action: 'start' | 'stop' | 'restart' | 'remove') {
  const c = selectedRow.value
  if (!c) return
  const name = c.name || c.id.slice(0, 12)
  const labels: Record<string, string> = { start: '启动', stop: '停止', restart: '重启', remove: '删除' }
  if (action !== 'start') {
    const ok = await showConfirmDialog(
      `${labels[action]}容器`,
      action === 'remove' ? `确定强制删除容器 ${name}？容器内未持久化的数据会丢失。` : `确定${labels[action]}容器 ${name}？`,
      action !== 'restart',
      labels[action],
    )
    if (!ok) return
  }
  busy.value = true
  try {
    await TerminalService.DockerAction(props.sessionId, c.id, action)
    ElMessage.success(`已${labels[action]} ${name}`)
    if (action === 'remove') selectedRow.value = null
    await refresh()
  } catch (e: any) {
    ElMessage.error(`操作失败：${e?.message || e}`)
  } finally {
    busy.value = false
  }
}

// ---------- 日志 ----------
const logVisible = ref(false)
const logLoading = ref(false)
const logId = ref('')
const logName = ref('')
const logContent = ref('')

async function showLogs(row: DockerContainer | null) {
  if (!row) return
  logId.value = row.id
  logName.value = row.name || row.id.slice(0, 12)
  logContent.value = ''
  logVisible.value = true
  await reloadLogs()
}

async function reloadLogs() {
  if (!logId.value) return
  logLoading.value = true
  try {
    logContent.value = await TerminalService.DockerLogs(props.sessionId, logId.value, 200)
  } catch (e: any) {
    logContent.value = `读取日志失败：${e?.message || e}`
  } finally {
    logLoading.value = false
  }
}

function syncTimer() {
  if (timer) {
    clearInterval(timer)
    timer = null
  }
  if (props.active && props.sessionId && auto.value) {
    refresh()
    timer = setInterval(refresh, AUTO_REFRESH_SECONDS * 1000)
  }
}

watch(() => props.active, syncTimer)
watch(() => props.sessionId, () => {
  selectedRow.value = null
  syncTimer()
})
watch(auto, syncTimer)

onBeforeUnmount(() => {
  if (timer) clearInterval(timer)
})
</script>

<style scoped>
.ops-view {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 10px;
  height: 100%;
  min-height: 0;
}

.ops-toolbar {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-shrink: 0;
}

.ops-search {
  flex: 1;
}

.ops-error {
  font-size: 12px;
  color: #f56c6c;
  word-break: break-all;
  flex-shrink: 0;
}

.ops-table {
  flex: 1;
  min-height: 0;
}

.ops-table :deep(.el-table .cell) {
  padding: 0 6px;
  white-space: nowrap;
}

.ops-foot {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  flex-shrink: 0;
  flex-wrap: wrap;
}

.ops-info {
  font-size: 11.5px;
  color: var(--text-secondary);
}

.ops-actions {
  display: flex;
  gap: 6px;
  flex-wrap: wrap;
}

.mono {
  font-family: var(--term-font);
}

.state.ok {
  color: #34c759;
}

.state.bad {
  color: #f56c6c;
}

.state.dim {
  color: var(--text-secondary);
}

.log-box {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.log-bar {
  display: flex;
  align-items: center;
  gap: 10px;
}

.log-content {
  margin: 0;
  padding: 10px;
  max-height: 60vh;
  overflow: auto;
  background: var(--panel-bg);
  border: 1px solid var(--border-color);
  border-radius: 6px;
  font-family: var(--term-font);
  font-size: 12px;
  line-height: 1.5;
  white-space: pre-wrap;
  word-break: break-all;
}
</style>
