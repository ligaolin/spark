<template>
  <div class="ops-view">
    <div class="ops-toolbar">
      <el-input v-model="keyword" size="small" placeholder="搜索服务 / 描述" clearable class="ops-search" />
      <el-button size="small" :loading="loading" @click="refresh">刷新</el-button>
      <el-switch v-model="auto" size="small" active-text="自动" />
    </div>
    <div v-if="loadError" class="ops-error">{{ loadError }}</div>

    <div class="ops-table">
      <el-table
        :data="filtered"
        size="small"
        height="100%"
        :empty-text="loadError ? '加载失败' : '暂无 systemd 服务数据'"
        highlight-current-row
        @current-change="select"
        @row-dblclick="showLogs"
      >
        <el-table-column label="服务" min-width="128" prop="unit" show-overflow-tooltip>
          <template #default="{ row }">
            <span class="mono">{{ row.unit }}</span>
          </template>
        </el-table-column>
        <el-table-column label="状态" width="78">
          <template #default="{ row }">
            <span class="state" :class="stateClass(row)">{{ row.active }}</span>
          </template>
        </el-table-column>
        <el-table-column label="描述" min-width="120" prop="description" show-overflow-tooltip />
      </el-table>
    </div>

    <div class="ops-foot">
      <span class="ops-info">
        共 {{ filtered.length }} 个服务<template v-if="selectedRow"> · {{ selectedRow.unit }}</template>
      </span>
      <div class="ops-actions">
        <el-button size="small" :disabled="!selectedRow || busy" @click="act('start')">启动</el-button>
        <el-button size="small" :disabled="!selectedRow || busy" @click="act('restart')">重启</el-button>
        <el-button size="small" type="danger" plain :disabled="!selectedRow || busy" @click="act('stop')">停止</el-button>
        <el-button size="small" :disabled="!selectedRow" @click="showLogs(selectedRow)">日志</el-button>
      </div>
    </div>

    <el-dialog v-model="logVisible" :title="`日志 · ${logUnit}`" width="780px" append-to-body>
      <div class="log-box">
        <div class="log-bar">
          <el-button size="small" :loading="logLoading" @click="reloadLogs">刷新</el-button>
          <span class="ops-info">最近 200 行（journalctl）</span>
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
import type { SystemdUnit } from '../utils/wails'
import { showConfirmDialog } from '../utils/dialog'

const props = defineProps<{
  sessionId: string
  // 面板是否处于激活状态（控制自动刷新）
  active?: boolean
}>()

const AUTO_REFRESH_SECONDS = 5

const units = ref<SystemdUnit[]>([])
const loading = ref(false)
const loadError = ref('')
const keyword = ref('')
const auto = ref(true)
const selectedRow = ref<SystemdUnit | null>(null)
const busy = ref(false)
let timer: ReturnType<typeof setInterval> | null = null

const filtered = computed(() => {
  const kw = keyword.value.trim().toLowerCase()
  if (!kw) return units.value
  return units.value.filter(
    (u) =>
      u.unit.toLowerCase().includes(kw) ||
      (u.description || '').toLowerCase().includes(kw) ||
      u.active.toLowerCase().includes(kw),
  )
})

function stateClass(u: SystemdUnit): string {
  if (u.active === 'active') return 'ok'
  if (u.active === 'failed') return 'bad'
  return 'dim'
}

function select(row: SystemdUnit | null) {
  selectedRow.value = row
}

async function refresh() {
  if (!props.sessionId) return
  loading.value = true
  loadError.value = ''
  try {
    units.value = (await TerminalService.SystemdUnits(props.sessionId)) ?? []
    if (selectedRow.value && !units.value.some((u) => u.unit === selectedRow.value!.unit)) {
      selectedRow.value = null
    }
  } catch (e: any) {
    loadError.value = e?.message || String(e)
    units.value = []
    selectedRow.value = null
  } finally {
    loading.value = false
  }
}

async function act(action: 'start' | 'stop' | 'restart') {
  const u = selectedRow.value
  if (!u) return
  if (action !== 'start') {
    const label = action === 'stop' ? '停止' : '重启'
    const ok = await showConfirmDialog(
      `${label}服务`,
      `确定${label}服务 ${u.unit}？`,
      action === 'stop',
      label,
    )
    if (!ok) return
  }
  busy.value = true
  try {
    await TerminalService.SystemdAction(props.sessionId, u.unit, action)
    const label = action === 'start' ? '启动' : action === 'stop' ? '停止' : '重启'
    ElMessage.success(`已${label} ${u.unit}`)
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
const logUnit = ref('')
const logContent = ref('')

async function showLogs(row: SystemdUnit | null) {
  if (!row) return
  logUnit.value = row.unit
  logContent.value = ''
  logVisible.value = true
  await reloadLogs()
}

async function reloadLogs() {
  if (!logUnit.value) return
  logLoading.value = true
  try {
    logContent.value = await TerminalService.SystemdLogs(props.sessionId, logUnit.value, 200)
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
}

.ops-info {
  font-size: 11.5px;
  color: var(--text-secondary);
}

.ops-actions {
  display: flex;
  gap: 6px;
}

.mono {
  font-family: var(--term-font);
}

.state.ok {
  color: #34c759;
}

.state.bad {
  color: #f56c6c;
  font-weight: 600;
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
