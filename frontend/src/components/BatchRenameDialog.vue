<template>
    <el-dialog :model-value="modelValue" title="批量重命名" width="640px" append-to-body
        @update:model-value="(v: boolean) => emit('update:modelValue', v)">
        <div class="br-tools">
            <el-input v-model="findText" size="small" placeholder="查找" style="width: 130px" clearable />
            <el-input v-model="replaceText" size="small" placeholder="替换为" style="width: 130px" clearable />
            <el-button size="small" @click="doReplace">全部替换</el-button>
            <el-input v-model="prefix" size="small" placeholder="前缀" style="width: 100px" clearable />
            <el-button size="small" @click="doPrefix">加前缀</el-button>
            <el-input v-model="suffix" size="small" placeholder="后缀" style="width: 100px" clearable />
            <el-button size="small" @click="doSuffix">加后缀</el-button>
            <el-button size="small" text @click="resetDrafts">恢复原名</el-button>
        </div>
        <div class="br-list">
            <div v-for="(name, i) in names" :key="i" class="br-row">
                <span class="br-old" :title="name">{{ name }}</span>
                <span class="br-arrow">→</span>
                <el-input v-model="drafts[i]" size="small" class="br-input"
                    @keyup.enter="confirm" />
            </div>
        </div>
        <div v-if="errorText" class="br-err">{{ errorText }}</div>
        <template #footer>
            <div class="br-foot">
                <span class="br-count">将重命名 {{ changedCount }} / {{ names.length }} 项</span>
                <el-button size="small" @click="emit('update:modelValue', false)">取消</el-button>
                <el-button size="small" type="primary" :disabled="changedCount === 0" @click="confirm">确定</el-button>
            </div>
        </template>
    </el-dialog>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'

const props = defineProps<{
    modelValue: boolean
    names: string[]
    // 当前目录下全部条目名（用于校验与未选中条目重名）
    existingNames?: string[]
}>()

const emit = defineEmits<{
    (e: 'update:modelValue', v: boolean): void
    (e: 'apply', newNames: string[]): void
}>()

const drafts = ref<string[]>([])
const findText = ref('')
const replaceText = ref('')
const prefix = ref('')
const suffix = ref('')

watch(
    () => props.modelValue,
    (open) => {
        if (open) {
            drafts.value = props.names.map((n) => n)
            findText.value = ''
            replaceText.value = ''
            prefix.value = ''
            suffix.value = ''
        }
    },
    { immediate: true },
)

const changedCount = computed(() =>
    props.names.reduce((n, oldName, i) => n + ((drafts.value[i] ?? '').trim() !== oldName ? 1 : 0), 0),
)

const errorText = computed(() => {
    const selectedOld = new Set(props.names)
    const existing = new Set(props.existingNames ?? props.names)
    const seen = new Set<string>()
    for (let i = 0; i < drafts.value.length; i++) {
        const raw = drafts.value[i] ?? ''
        const name = raw.trim()
        if (!name) return `第 ${i + 1} 项名称不能为空`
        if (name.includes('/') || name.includes('\\') || name.includes('\u0000')) {
            return `「${name}」包含非法字符（不能包含斜杠）`
        }
        if (name === '.' || name === '..') return `「${name}」不是有效名称`
        if (seen.has(name)) return `名称「${name}」重复`
        seen.add(name)
        if (existing.has(name) && !selectedOld.has(name)) return `名称「${name}」已存在`
    }
    return ''
})

function doReplace() {
    if (!findText.value) return
    drafts.value = drafts.value.map((n) => n.split(findText.value).join(replaceText.value))
}

function doPrefix() {
    if (!prefix.value) return
    drafts.value = drafts.value.map((n) => `${prefix.value}${n}`)
}

function doSuffix() {
    if (!suffix.value) return
    drafts.value = drafts.value.map((n) => `${n}${suffix.value}`)
}

function resetDrafts() {
    drafts.value = props.names.map((n) => n)
}

function confirm() {
    if (errorText.value) return
    emit('apply', drafts.value.map((n) => n.trim()))
    emit('update:modelValue', false)
}
</script>

<style scoped>
.br-tools {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 6px;
    margin-bottom: 10px;
}

.br-list {
    max-height: 340px;
    overflow-y: auto;
    border: 1px solid var(--border-color);
    border-radius: 6px;
    padding: 6px 8px;
    display: flex;
    flex-direction: column;
    gap: 6px;
}

.br-row {
    display: flex;
    align-items: center;
    gap: 8px;
}

.br-old {
    width: 220px;
    flex-shrink: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    font-size: 12px;
    color: var(--text-secondary);
    font-family: var(--term-font, monospace);
}

.br-arrow {
    color: var(--text-muted);
    flex-shrink: 0;
}

.br-input {
    flex: 1;
    min-width: 0;
}

.br-err {
    margin-top: 8px;
    font-size: 12px;
    color: #f56c6c;
}

.br-foot {
    display: flex;
    align-items: center;
    justify-content: flex-end;
    gap: 8px;
}

.br-count {
    margin-right: auto;
    font-size: 12px;
    color: var(--text-secondary);
}
</style>
