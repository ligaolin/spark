<template>
  <div class="pm-view">
    <div class="pm-toolbar">
      <el-input
        v-model="keyword"
        size="small"
        placeholder="搜索 PID / 用户 / 命令"
        clearable
        class="pm-search"
      />
      <el-radio-group v-model="treeMode" size="small">
        <el-radio-button :value="false">列表</el-radio-button>
        <el-radio-button :value="true">树形</el-radio-button>
      </el-radio-group>
      <el-button size="small" :loading="loading" @click="refresh">刷新</el-button>
      <el-switch v-model="auto" size="small" active-text="自动" />
    </div>

    <div class="pm-table">
      <el-table :key="treeMode ? 'tree' : 'flat'" :data="displayRows" :row-key="rowKey" size="small"
        height="100%" empty-text="暂无进程数据" :default-sort="{ prop: 'cpu', order: 'descending' }"
        :tree-props="{ children: 'children' }" :default-expand-all="treeMode" :indent="12"
        @sort-change="onSortChange" @row-click="select">
        <el-table-column label="PID" width="62" prop="pid" sortable="custom">
          <template #default="{ row }">
            <span class="mono">{{ row.pid }}</span>
          </template>
        </el-table-column>
        <el-table-column label="用户" min-width="58" prop="user" sortable="custom" show-overflow-tooltip />
        <el-table-column label="CPU%" width="78" align="right" prop="cpu" sortable="custom">
          <template #default="{ row }">
            <span class="mono" :class="{ hot: row.cpu > 50 }">{{ row.cpu.toFixed(1) }}</span>
          </template>
        </el-table-column>
        <el-table-column label="MEM%" width="80" align="right" prop="mem" sortable="custom">
          <template #default="{ row }">
            <span class="mono">{{ row.mem.toFixed(1) }}</span>
          </template>
        </el-table-column>
        <el-table-column label="内存" width="76" align="right" prop="rss" sortable="custom">
          <template #default="{ row }">
            <span class="mono dim">{{ formatSize((row.rss || 0) * 1024) }}</span>
          </template>
        </el-table-column>
        <el-table-column label="状态" width="56" prop="stat" sortable="custom">
          <template #default="{ row }">
            <span class="mono dim">{{ row.stat }}</span>
          </template>
        </el-table-column>
        <el-table-column label="命令" min-width="88" prop="command" sortable="custom" show-overflow-tooltip />
      </el-table>
    </div>

    <div class="pm-foot">
      <span class="pm-info">共 {{ totalCount }} 个进程（每 {{ settings.processRefreshInterval }} 秒自动刷新）</span>
      <div class="pm-actions">
        <el-select v-model="signal" size="small" class="pm-signal" :disabled="!selectedRow">
          <el-option label="TERM（优雅终止）" value="TERM" />
          <el-option label="KILL（强制终止）" value="KILL" />
          <el-option label="HUP（重载配置）" value="HUP" />
          <el-option label="INT（中断）" value="INT" />
          <el-option label="QUIT（退出）" value="QUIT" />
          <el-option label="USR1" value="USR1" />
          <el-option label="USR2" value="USR2" />
          <el-option label="STOP（暂停）" value="STOP" />
          <el-option label="CONT（继续）" value="CONT" />
        </el-select>
        <el-button size="small" type="warning" plain :disabled="!selectedRow" @click="sendSignal">
          发送信号
        </el-button>
        <el-button
          size="small"
          type="danger"
          plain
          :disabled="!selectedRow"
          @click="kill"
        >
          终止 PID {{ selectedRow?.pid || '' }}
        </el-button>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { ElMessage } from 'element-plus'
import { TerminalService } from '../utils/wails'
import type { ProcessInfo } from '../utils/wails'
import { useSettingsStore } from '../stores/settings'
import { showConfirmDialog } from '../utils/dialog'
import { formatSize } from '../types'

const props = defineProps<{
  sessionId: string
  // 面板是否处于激活状态（用于控制自动刷新）
  active?: boolean
}>()

const settings = useSettingsStore()

const processes = ref<ProcessInfo[]>([])
const loading = ref(false)
const keyword = ref('')
const auto = ref(true)
const selectedRow = ref<ProcessInfo | null>(null)
const signal = ref('TERM')
let timer: ReturnType<typeof setInterval> | null = null

// 点击表头排序：默认按 CPU 降序
type SortKey = 'pid' | 'user' | 'cpu' | 'mem' | 'rss' | 'stat' | 'command'
const sortKey = ref<SortKey>('cpu')
const sortOrder = ref<'ascending' | 'descending'>('descending')

function onSortChange({ prop, order }: { prop: string | null; order: 'ascending' | 'descending' | null }) {
  if (!prop || !order) {
    sortKey.value = 'cpu'
    sortOrder.value = 'descending'
    return
  }
  sortKey.value = prop as SortKey
  sortOrder.value = order
}

// 列表 / 树形视图切换
const treeMode = ref(false)
type ProcessNode = ProcessInfo & { children?: ProcessNode[] }
const rowKey = (row: ProcessInfo) => row.pid

function matchesKeyword(p: ProcessInfo, kw: string): boolean {
  return (
    String(p.pid).includes(kw) ||
    (p.user || '').toLowerCase().includes(kw) ||
    (p.command || '').toLowerCase().includes(kw)
  )
}

function compareProc(a: ProcessInfo, b: ProcessInfo): number {
  const dir = sortOrder.value === 'ascending' ? 1 : -1
  switch (sortKey.value) {
    case 'pid':
      return (a.pid - b.pid) * dir
    case 'cpu':
      return (a.cpu - b.cpu) * dir
    case 'mem':
      return (a.mem - b.mem) * dir
    case 'rss':
      return ((a.rss || 0) - (b.rss || 0)) * dir
    case 'user':
      return String(a.user || '').localeCompare(String(b.user || '')) * dir
    case 'stat':
      return String(a.stat || '').localeCompare(String(b.stat || '')) * dir
    case 'command':
      return String(a.command || '').localeCompare(String(b.command || '')) * dir
    default:
      return 0
  }
}

// 平铺列表（带关键字过滤与排序）
const flatRows = computed(() => {
  const kw = keyword.value.trim().toLowerCase()
  const list = kw ? processes.value.filter((p) => matchesKeyword(p, kw)) : processes.value
  return [...list].sort(compareProc)
})

// 树形结构：按 PPID 挂到父进程下，同级按当前排序字段排序
function buildTree(list: ProcessInfo[], kw: string): ProcessNode[] {
  const map = new Map<number, ProcessNode>()
  for (const p of list) map.set(p.pid, { ...p })
  const roots: ProcessNode[] = []
  for (const p of list) {
    const node = map.get(p.pid)!
    const parent = p.ppid && p.ppid !== p.pid ? map.get(p.ppid) : undefined
    if (parent) (parent.children ||= []).push(node)
    else roots.push(node)
  }
  const sortTree = (nodes: ProcessNode[]): ProcessNode[] => {
    nodes.sort(compareProc)
    for (const n of nodes) {
      if (n.children?.length) sortTree(n.children)
    }
    return nodes
  }
  sortTree(roots)
  if (!kw) return roots
  // 关键字过滤：保留命中的节点；子节点命中时同时保留其祖先链
  const filterTree = (nodes: ProcessNode[]): ProcessNode[] => {
    const out: ProcessNode[] = []
    for (const n of nodes) {
      const kids = n.children?.length ? filterTree(n.children) : []
      if (matchesKeyword(n, kw)) {
        // 自身命中：保留其完整子树，方便查看上下文
        out.push(n)
      } else if (kids.length) {
        out.push({ ...n, children: kids })
      }
    }
    return out
  }
  return filterTree(roots)
}

const treeRows = computed(() => buildTree(processes.value, keyword.value.trim().toLowerCase()))

const displayRows = computed<ProcessNode[]>(() => (treeMode.value ? treeRows.value : flatRows.value))

const totalCount = computed(() => {
  if (!treeMode.value) return flatRows.value.length
  let n = 0
  const walk = (nodes: ProcessNode[]) => {
    for (const node of nodes) {
      n++
      if (node.children?.length) walk(node.children)
    }
  }
  walk(treeRows.value)
  return n
})

async function refresh() {
  if (!props.sessionId) return
  loading.value = true
  try {
    processes.value = (await TerminalService.ProcessList(props.sessionId)) ?? []
    // 选中行若已消失则清空（排序由 displayRows 统一处理）
    if (selectedRow.value && !processes.value.some((p) => p.pid === selectedRow.value!.pid)) {
      selectedRow.value = null
    }
  } catch (e: any) {
    ElMessage.error(`获取进程列表失败：${e?.message || e}`)
  } finally {
    loading.value = false
  }
}

function select(row: ProcessInfo) {
  selectedRow.value = row
}

async function sendSignal() {
  const p = selectedRow.value
  if (!p) return
  const sig = signal.value
  const ok = await showConfirmDialog(
    '发送信号',
    `确定向进程 ${p.pid}（${p.command || '未知'}）发送 SIG${sig}？`,
    sig === 'KILL' || sig === 'TERM',
    '发送',
  )
  if (!ok) return
  try {
    await TerminalService.SignalProcess(props.sessionId, p.pid, sig)
    ElMessage.success(`已向进程 ${p.pid} 发送 SIG${sig}`)
    if (sig === 'KILL' || sig === 'TERM') selectedRow.value = null
    await refresh()
  } catch (e: any) {
    ElMessage.error(`发送信号失败：${e?.message || e}`)
  }
}

async function kill() {
  const p = selectedRow.value
  if (!p) return
  const ok = await showConfirmDialog(
    '终止进程',
    `确定强制终止进程 ${p.pid}（${p.command || '未知'}）？`,
    true,
    '终止',
  )
  if (!ok) return
  try {
    await TerminalService.KillProcess(props.sessionId, p.pid)
    ElMessage.success(`已终止进程 ${p.pid}`)
    selectedRow.value = null
    await refresh()
  } catch (e: any) {
    ElMessage.error(`终止失败：${e?.message || e}`)
  }
}

// 激活时按设置的间隔自动刷新
function syncTimer() {
  if (timer) {
    clearInterval(timer)
    timer = null
  }
  if (props.active && props.sessionId && auto.value) {
    refresh()
    timer = setInterval(refresh, settings.processRefreshInterval * 1000)
  }
}

watch(() => props.active, syncTimer)
watch(() => props.sessionId, syncTimer)
watch(auto, syncTimer)
watch(() => settings.processRefreshInterval, syncTimer)

onBeforeUnmount(() => {
  if (timer) clearInterval(timer)
})
</script>

<style scoped>
.pm-view {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 10px;
  height: 100%;
  min-height: 0;
}

.pm-toolbar {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-shrink: 0;
}

.pm-search {
  flex: 1;
}

.pm-table {
  flex: 1;
  min-height: 0;
}

/* 窄面板下压缩内边距和排序箭头，保证所有列都能放下、不出现横向滚动 */
.pm-table :deep(.el-table .cell) {
  padding: 0 6px;
  /* 数值不允许换行，宁可省略也不能把 "1023.9 MB" 折成两行 */
  white-space: nowrap;
}

.pm-table :deep(.el-table th .cell) {
  white-space: nowrap;
}

.pm-table :deep(.el-table .caret-wrapper) {
  width: 20px;
}

.pm-foot {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  flex-shrink: 0;
  flex-wrap: wrap;
}

.pm-actions {
  display: flex;
  align-items: center;
  gap: 6px;
  margin-left: auto;
}

.pm-signal {
  width: 150px;
}

.pm-info {
  font-size: 11.5px;
  color: var(--text-secondary);
}

.hot {
  color: #f56c6c;
  font-weight: 600;
}

.mono {
  font-family: var(--term-font);
}

.dim {
  color: var(--text-secondary);
}
</style>
