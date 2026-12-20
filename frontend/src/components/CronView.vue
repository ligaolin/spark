<template>
  <div class="ops-view">
    <div class="ops-toolbar">
      <el-input v-model="keyword" size="small" placeholder="搜索定时表达式 / 命令" clearable class="ops-search" />
      <el-button size="small" type="primary" @click="openAdd">新建任务</el-button>
      <el-button size="small" :loading="loading" @click="refresh">刷新</el-button>
    </div>
    <div v-if="loadError" class="ops-error">{{ loadError }}</div>

    <div class="ops-table">
      <el-table
        :data="filtered"
        size="small"
        height="100%"
        :empty-text="loadError ? '加载失败' : '暂无定时任务'"
        highlight-current-row
        @current-change="select"
        @row-dblclick="openEdit"
      >
        <el-table-column label="启用" width="56" align="center">
          <template #default="{ row }">
            <el-switch :model-value="row.enabled" size="small" :disabled="busy" @change="toggle(row, $event)" />
          </template>
        </el-table-column>
        <el-table-column label="定时" min-width="100" prop="schedule" show-overflow-tooltip>
          <template #default="{ row }">
            <span class="mono">{{ row.schedule }}</span>
          </template>
        </el-table-column>
        <el-table-column label="命令" min-width="150" prop="command" show-overflow-tooltip>
          <template #default="{ row }">
            <span class="mono" :class="{ dim: !row.enabled }">{{ row.command }}</span>
          </template>
        </el-table-column>
      </el-table>
    </div>

    <div class="ops-foot">
      <span class="ops-info">
        共 {{ jobs.length }} 个任务，已启用 {{ enabledCount }} 个（当前用户 crontab）
      </span>
      <div class="ops-actions">
        <el-button size="small" :disabled="!selectedRow || busy" @click="openEdit(selectedRow)">编辑</el-button>
        <el-button size="small" type="danger" plain :disabled="!selectedRow || busy" @click="remove(selectedRow)">
          删除
        </el-button>
      </div>
    </div>

    <el-dialog v-model="dialogVisible" :title="editingLine ? '编辑定时任务' : '新建定时任务'" width="520px" append-to-body>
      <div class="cron-form">
        <div class="cron-field">
          <label>定时表达式</label>
          <el-input v-model="form.schedule" size="small" placeholder="*/5 * * * *（分 时 日 月 周）或 @daily"
            class="mono-input" />
          <div class="cron-presets">
            <el-button v-for="p in presets" :key="p.expr" size="small" text @click="form.schedule = p.expr">
              {{ p.label }}
            </el-button>
          </div>
        </div>
        <div class="cron-field">
          <label>执行命令</label>
          <el-input v-model="form.command" type="textarea" :rows="3"
            placeholder="例如：/usr/local/bin/backup.sh --full" class="mono-input" />
          <div class="cron-hint">命令按当前用户权限执行，不支持多行；支持 5 段表达式或 @reboot / @daily 等关键字。</div>
        </div>
      </div>
      <template #footer>
        <el-button size="small" @click="dialogVisible = false">取消</el-button>
        <el-button size="small" type="primary" :loading="saving" @click="save">保存</el-button>
      </template>
    </el-dialog>
  </div>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { ElMessage } from 'element-plus'
import { TerminalService } from '../utils/wails'
import type { CronJob } from '../utils/wails'
import { showConfirmDialog } from '../utils/dialog'

const props = defineProps<{
  sessionId: string
  // 面板是否处于激活状态（用于切换回面板时刷新）
  active?: boolean
}>()

const jobs = ref<CronJob[]>([])
const loading = ref(false)
const loadError = ref('')
const keyword = ref('')
const selectedRow = ref<CronJob | null>(null)
const busy = ref(false)

const presets = [
  { label: '每分钟', expr: '* * * * *' },
  { label: '每小时', expr: '0 * * * *' },
  { label: '每天 3 点', expr: '0 3 * * *' },
  { label: '每周一 4 点', expr: '0 4 * * 1' },
  { label: '开机', expr: '@reboot' },
]

const filtered = computed(() => {
  const kw = keyword.value.trim().toLowerCase()
  if (!kw) return jobs.value
  return jobs.value.filter(
    (j) => j.schedule.toLowerCase().includes(kw) || j.command.toLowerCase().includes(kw),
  )
})

const enabledCount = computed(() => jobs.value.filter((j) => j.enabled).length)

function select(row: CronJob | null) {
  selectedRow.value = row
}

async function refresh() {
  if (!props.sessionId) return
  loading.value = true
  loadError.value = ''
  try {
    jobs.value = (await TerminalService.CronList(props.sessionId)) ?? []
    if (selectedRow.value) {
      selectedRow.value = jobs.value.find((j) => j.lineNo === selectedRow.value!.lineNo) ?? null
    }
  } catch (e: any) {
    loadError.value = e?.message || String(e)
    jobs.value = []
    selectedRow.value = null
  } finally {
    loading.value = false
  }
}

async function toggle(row: CronJob, val: any) {
  busy.value = true
  try {
    await TerminalService.CronToggle(props.sessionId, row.lineNo, !!val)
    ElMessage.success(val ? '已启用任务' : '已禁用任务')
    await refresh()
  } catch (e: any) {
    ElMessage.error(`操作失败：${e?.message || e}`)
    await refresh() // 失败时恢复开关状态
  } finally {
    busy.value = false
  }
}

async function remove(row: CronJob | null) {
  if (!row) return
  const ok = await showConfirmDialog('删除定时任务', `确定删除任务「${row.schedule} ${row.command}」？`, true, '删除')
  if (!ok) return
  busy.value = true
  try {
    await TerminalService.CronRemove(props.sessionId, row.lineNo)
    ElMessage.success('已删除任务')
    selectedRow.value = null
    await refresh()
  } catch (e: any) {
    ElMessage.error(`删除失败：${e?.message || e}`)
  } finally {
    busy.value = false
  }
}

// ---------- 新建 / 编辑 ----------
const dialogVisible = ref(false)
const saving = ref(false)
const editingLine = ref(0)
const form = ref({ schedule: '', command: '' })

function openAdd() {
  editingLine.value = 0
  form.value = { schedule: '', command: '' }
  dialogVisible.value = true
}

function openEdit(row: CronJob | null) {
  if (!row) return
  editingLine.value = row.lineNo
  form.value = { schedule: row.schedule, command: row.command }
  dialogVisible.value = true
}

async function save() {
  const schedule = form.value.schedule.trim()
  const command = form.value.command.trim()
  if (!schedule) {
    ElMessage.warning('请输入定时表达式')
    return
  }
  if (!command) {
    ElMessage.warning('请输入执行命令')
    return
  }
  saving.value = true
  try {
    if (editingLine.value) {
      await TerminalService.CronUpdate(props.sessionId, editingLine.value, schedule, command)
      ElMessage.success('已保存修改')
    } else {
      await TerminalService.CronAdd(props.sessionId, schedule, command)
      ElMessage.success('已新建任务')
    }
    dialogVisible.value = false
    await refresh()
  } catch (e: any) {
    ElMessage.error(`保存失败：${e?.message || e}`)
  } finally {
    saving.value = false
  }
}

watch(
  () => props.sessionId,
  () => {
    selectedRow.value = null
    refresh()
  },
  { immediate: true },
)
watch(
  () => props.active,
  (v) => {
    if (v) refresh()
  },
)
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

.dim {
  color: var(--text-secondary);
}

.cron-form {
  display: flex;
  flex-direction: column;
  gap: 14px;
}

.cron-field {
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.cron-field label {
  font-size: 12.5px;
  color: var(--text-secondary);
}

.cron-presets {
  display: flex;
  flex-wrap: wrap;
  gap: 2px;
}

.cron-hint {
  font-size: 11.5px;
  color: var(--text-secondary);
}

.mono-input :deep(input),
.mono-input :deep(textarea) {
  font-family: var(--term-font);
}
</style>
