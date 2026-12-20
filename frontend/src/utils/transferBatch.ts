// 批量传输辅助：把一批文件的上传 / 下载 / 复制聚合成一条进度任务，
// 结束后只在发起页面弹一次提示（scope 隔离）。
import { useTransfersStore, type TransferKind, type TransferOp } from '../stores/transfers'
import { notifyScope } from './transferNotify'

export interface BatchTransferItem {
  // 展示名（同时用于把后端进度事件归到本批次）
  name: string
  // 实际要执行的操作；taskID 传给后端用于暂停/继续/取消
  run: (taskID: string) => Promise<void>
}

export interface BatchTransferOptions {
  kind: TransferKind
  scope: string
  sessionId: string
  op: TransferOp
  label: string
  items: BatchTransferItem[]
  success?: string
}

const OP_LABEL: Record<string, string> = {
  upload: '上传',
  download: '下载',
  delete: '删除',
  copy: '复制',
  compress: '压缩',
  extract: '解压',
}

export async function runBatchTransfer(opts: BatchTransferOptions): Promise<{ ok: number; failed: string[] }> {
  const transfers = useTransfersStore()
  const key = transfers.start({
    kind: opts.kind,
    scope: opts.scope,
    sessionId: opts.sessionId,
    op: opts.op,
    label: opts.label,
    files: opts.items.map((it) => it.name),
  })

  const state = () => transfers.tasks.find((t) => t.key === key)
  const isCanceled = () => state()?.status === 'canceled'
  let ok = 0
  let canceled = false
  const failed: string[] = []
  for (const it of opts.items) {
    if (isCanceled()) {
      canceled = true
      break
    }
    transfers.expectName(key, opts.sessionId, opts.op, it.name)
    try {
      await it.run(key)
      if (isCanceled()) {
        canceled = true
        break
      }
      ok++
      transfers.tick(key)
    } catch (e: any) {
      const msg = e?.message || String(e)
      if (isCanceled() || msg.includes('传输已取消')) {
        canceled = true
        break
      }
      failed.push(it.name)
      transfers.tick(key, { error: `${it.name}: ${msg}` })
    }
  }
  await transfers.releaseBackend(key)

  const opLabel = OP_LABEL[opts.op] ?? opts.op
  if (canceled) {
    notifyScope(opts.scope, 'info', `${opLabel}已取消（已完成 ${ok} 项）`)
    return { ok, failed }
  }
  if (failed.length === 0) {
    transfers.finish(key)
    notifyScope(opts.scope, 'success', opts.success ?? `${opLabel}完成（${ok} 项）`)
  } else {
    const msg = `${opLabel}完成：成功 ${ok} 项，失败 ${failed.length} 项（${failed.slice(0, 3).join('、')}${failed.length > 3 ? '…' : ''}）`
    transfers.fail(key, msg)
    notifyScope(opts.scope, 'error', msg)
  }
  return { ok, failed }
}
