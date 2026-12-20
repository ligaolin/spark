import { defineStore } from 'pinia'
import { EVENTS, SFTPFileService, FTPFileService, TrayService } from '../utils/wails'
import { Events } from '@wailsio/runtime'
import type { TransferProgress } from '../types'
import { useSettingsStore } from './settings'

export type TransferKind = 'sftp' | 'ftp' | 'editor' | 'local'
export type TransferOp = 'upload' | 'download' | 'delete' | 'copy' | 'compress' | 'extract'

// 一次批量传输（上传一批文件 / 下载一批文件 / 批量删除）对应界面上的
// 一条进度条，不再按文件逐条刷屏。
export interface TransferTask {
  key: string
  kind: TransferKind
  // 来源页面标识：SFTP 终端面板 / FTP 页 / 独立 SFTP 页各自只看自己的任务
  scope: string
  sessionId: string
  op: TransferOp
  label: string
  status: 'running' | 'paused' | 'canceled' | 'done' | 'error'
  error?: string
  fileTotal: number
  fileDone: number
  fileFailed: number
  totalBytes: number
  doneBytes: number
  // 当前正在传输条目的完成比例（0~1）：多条目批次按 条目数+当前条目比例 计算，
  // 避免每开始一个新文件时总进度从 100% 掉回去
  curFraction: number
  percent: number
  startedAt: number
}

export interface StartTaskOptions {
  kind: TransferKind
  scope: string
  sessionId: string
  op: TransferOp
  label: string
  files?: string[]
  fileTotal?: number
  totalBytes?: number
}

let taskSeq = 1
// 文件级进度事件 → 任务：后端事件只带 sessionId/op/name，这里按前端登记的名字
// 归属到对应批次；未登记的名字（目录内部的子文件）回落到该会话最近的任务。
const expected = new Map<string, string>()
// 每个任务内按文件名累计字节数，用于合并成批次总进度。
const byteMap = new Map<string, Map<string, { done: number; total: number }>>()

function fileSig(sessionId: string, op: string, name: string): string {
  return `${sessionId}\u0000${op}\u0000${name}`
}

// 目录名前端习惯带结尾斜杠，后端事件用 path.Base 不带斜杠，登记时统一去掉
function normName(name: string): string {
  return name.replace(/\/+$/, '')
}

// 清理某个任务在本地登记表（进度归属与字节累计）里的记录
function dropTaskTracking(key: string) {
  byteMap.delete(key)
  for (const [sig, k] of expected) {
    if (k === key) expected.delete(sig)
  }
}

// 释放后端传输控制块（不依赖任务仍在列表中，供移除/清空/裁剪时调用）
function releaseTaskBackend(task: TransferTask) {
  const svc = task.kind === 'sftp' ? SFTPFileService : task.kind === 'ftp' ? FTPFileService : null
  if (!svc) return
  try {
    void Promise.resolve(svc.ReleaseTransfer(task.key)).catch(() => undefined)
  } catch {
    /* 忽略 */
  }
}

function opLabel(op: string): string {
  switch (op) {
    case 'upload':
      return '上传'
    case 'download':
      return '下载'
    case 'delete':
      return '删除'
    case 'copy':
      return '复制'
    case 'compress':
      return '压缩'
    case 'extract':
      return '解压'
    case 'rename':
      return '重命名'
    default:
      return op
  }
}

// 托盘进度同步节流（避免高频进度事件刷屏式跨进程调用）
let trayTimer: ReturnType<typeof setTimeout> | null = null
let trayLastAt = 0
let trayLastText = ''

export const useTransfersStore = defineStore('transfers', {
  state: () => ({
    tasks: [] as TransferTask[],
    _bound: false,
  }),

  actions: {
    bind() {
      if (this._bound) return
      this._bound = true
      Events.On(EVENTS.transferProgress, (evt: any) => {
        const p = evt.data as TransferProgress
        if (!p) return
        const taskKey =
          expected.get(fileSig(p.sessionId, p.op, p.name)) ??
          this.latestRunning(p.sessionId, p.op)
        if (!taskKey) return
        const task = this.tasks.find((t) => t.key === taskKey)
        if (!task) return

        let perTask = byteMap.get(taskKey)
        if (!perTask) {
          perTask = new Map()
          byteMap.set(taskKey, perTask)
        }
        perTask.set(p.name, { done: p.done, total: p.total })
        let done = 0
        let total = 0
        for (const b of perTask.values()) {
          done += b.done
          total += b.total
        }
        task.doneBytes = done
        task.totalBytes = Math.max(task.totalBytes, total)
        // 后端对单个文件/单个目录的上报是累计值，最后一次上报即当前条目进度
        task.curFraction = p.total > 0 ? Math.min(1, p.done / p.total) : 0
        task.percent = this.calcPercent(task)
        this.syncTrayProgress()
      })
    },

    // 把进行中的任务聚合进度同步到系统托盘悬停提示（无任务时清除）
    syncTrayProgress(force = false) {
      const active = this.tasks.filter((t) => t.status === 'running' || t.status === 'paused')
      if (active.length === 0) {
        if (trayTimer) {
          clearTimeout(trayTimer)
          trayTimer = null
        }
        if (trayLastText !== '') {
          trayLastText = ''
          trayLastAt = Date.now()
          TrayService.SetTransferProgress(-1, '').catch(() => undefined)
        }
        return
      }
      const now = Date.now()
      if (!force && now - trayLastAt < 300) {
        if (!trayTimer) {
          const self = this
          trayTimer = setTimeout(() => {
            trayTimer = null
            self.syncTrayProgress(true)
          }, 300)
        }
        return
      }
      const percent = Math.round(active.reduce((sum, t) => sum + t.percent, 0) / active.length)
      const label = active.length === 1 ? `${opLabel(active[0].op)} ${active[0].label}` : `${active.length} 项传输`
      const text = `${label}|${percent}`
      if (!force && text === trayLastText) return
      trayLastText = text
      trayLastAt = now
      TrayService.SetTransferProgress(percent, label.slice(0, 40)).catch(() => undefined)
    },

    // 传输任务结束时发送系统通知（可在设置中关闭）
    notifyTaskEnd(task: TransferTask) {
      if (task.status === 'canceled') return
      const settings = useSettingsStore()
      if (!settings.transferSystemNotify) return
      if (task.kind !== 'sftp' && task.kind !== 'ftp' && task.kind !== 'editor' && task.kind !== 'local') return
      const ok = task.status === 'done'
      const title = ok ? 'Spark 传输完成' : 'Spark 传输失败'
      let body = `${task.label}`
      if (task.fileTotal > 1) body += `（${task.fileDone}/${task.fileTotal} 项）`
      if (!ok && task.error) body += `：${task.error}`
      TrayService.Notify(title, body.slice(0, 300)).catch(() => undefined)
    },

    latestRunning(sessionId: string, op: string): string | undefined {
      for (let i = this.tasks.length - 1; i >= 0; i--) {
        const t = this.tasks[i]
        if (t.sessionId === sessionId && t.op === op && t.status === 'running') return t.key
      }
      return undefined
    },

    calcPercent(t: TransferTask): number {
      if (t.status === 'done') return 100
      // 多条目批次：已完成条目数 + 当前条目完成比例，进度只增不减
      if (t.fileTotal > 1) {
        const frac = Math.max(0, Math.min(1, t.curFraction))
        return Math.min(99, Math.round(((t.fileDone + frac) / t.fileTotal) * 100))
      }
      // 单条目（单个文件 / 单个目录）：按后端累计字节数计算
      if (t.totalBytes > 0) {
        return Math.min(99, Math.round((t.doneBytes / t.totalBytes) * 100))
      }
      if (t.fileTotal === 1) {
        return Math.min(99, Math.round(t.curFraction * 100))
      }
      return 0
    },

    start(opts: StartTaskOptions): string {
      const key = `tf-${taskSeq++}`
      const task: TransferTask = {
        key,
        kind: opts.kind,
        scope: opts.scope,
        sessionId: opts.sessionId,
        op: opts.op,
        label: opts.label,
        status: 'running',
        fileTotal: opts.fileTotal ?? opts.files?.length ?? 0,
        fileDone: 0,
        fileFailed: 0,
        totalBytes: opts.totalBytes ?? 0,
        doneBytes: 0,
        curFraction: 0,
        percent: 0,
        startedAt: Date.now(),
      }
      this.tasks.push(task)
      if (task.fileTotal === 0 && opts.files?.length) task.fileTotal = opts.files.length
      for (const name of opts.files ?? []) {
        expected.set(fileSig(opts.sessionId, opts.op, normName(name)), key)
      }
      // 只保留最近 40 条，避免长时间运行后无限增长
      if (this.tasks.length > 40) {
        const removed = this.tasks.splice(0, this.tasks.length - 40)
        for (const r of removed) {
          releaseTaskBackend(r)
          dropTaskTracking(r.key)
        }
      }
      this.syncTrayProgress()
      return key
    },

    // 登记批次内的一个文件名（上传前调用，保证进度事件能归到该批次）
    expectName(key: string, sessionId: string, op: string, name: string) {
      const task = this.tasks.find((t) => t.key === key)
      if (!task) return
      expected.set(fileSig(sessionId, op, normName(name)), key)
      if (task.fileTotal === 0) task.fileTotal = 1
    },

    // 单个条目完成（成功 / 失败都计入进度；失败会记录下来）
    tick(key: string, opts: { error?: string } = {}) {
      const task = this.tasks.find((t) => t.key === key)
      if (!task) return
      task.fileDone++
      task.curFraction = 0
      if (opts.error) {
        task.fileFailed++
        if (!task.error) task.error = opts.error
      }
      task.percent = this.calcPercent(task)
      this.syncTrayProgress()
    },

    // 暂停 / 继续 / 取消：SFTP / FTP 的上传下载任务由后端按 taskID 控制，
    // 暂停时传输阻塞在当前读写处（保留断点偏移），取消时立即中断。
    async pause(key: string) {
      const task = this.tasks.find((t) => t.key === key)
      if (!task || task.status !== 'running') return
      const svc = task.kind === 'sftp' ? SFTPFileService : task.kind === 'ftp' ? FTPFileService : null
      if (!svc) return
      task.status = 'paused'
      try {
        const ok = await svc.PauseTransfer(key)
        if (!ok && task.status === 'paused') task.status = 'running'
      } catch (e) {
        task.status = 'running'
        throw e
      }
    },

    async resume(key: string) {
      const task = this.tasks.find((t) => t.key === key)
      if (!task || task.status !== 'paused') return
      const svc = task.kind === 'sftp' ? SFTPFileService : task.kind === 'ftp' ? FTPFileService : null
      if (!svc) return
      const ok = await svc.ResumeTransfer(key)
      if (ok && task.status === 'paused') task.status = 'running'
    },

    async cancel(key: string) {
      const task = this.tasks.find((t) => t.key === key)
      if (!task || (task.status !== 'running' && task.status !== 'paused')) return
      const svc = task.kind === 'sftp' ? SFTPFileService : task.kind === 'ftp' ? FTPFileService : null
      if (!svc) return
      task.status = 'canceled'
      this.syncTrayProgress(true)
      try {
        await svc.CancelTransfer(key)
      } catch {
        /* 没有活动传输时忽略 */
      }
    },

    // 批次结束释放后端任务控制块（暂停/取消状态随之清除）
    async releaseBackend(key: string) {
      const task = this.tasks.find((t) => t.key === key)
      if (!task) return
      const svc = task.kind === 'sftp' ? SFTPFileService : task.kind === 'ftp' ? FTPFileService : null
      if (!svc) return
      try {
        await svc.ReleaseTransfer(key)
      } catch {
        /* 忽略 */
      }
    },

    finish(key: string) {
      const task = this.tasks.find((t) => t.key === key)
      if (!task || task.status === 'canceled') return
      task.status = task.fileFailed > 0 ? 'error' : 'done'
      task.percent = 100
      task.fileDone = Math.max(task.fileDone, task.fileTotal)
      task.curFraction = 1
      task.doneBytes = task.totalBytes || task.doneBytes
      // 完成后留在面板里方便查看结果，由用户点“清空”或关闭终端时清理
      this.syncTrayProgress(true)
      this.notifyTaskEnd(task)
    },

    fail(key: string, error: string) {
      const task = this.tasks.find((t) => t.key === key)
      if (!task || task.status === 'canceled') return
      task.status = 'error'
      task.error = error
      task.percent = 100
      this.syncTrayProgress(true)
      this.notifyTaskEnd(task)
    },

    remove(key: string) {
      const idx = this.tasks.findIndex((t) => t.key === key)
      if (idx >= 0) {
        const [task] = this.tasks.splice(idx, 1)
        releaseTaskBackend(task)
      }
      dropTaskTracking(key)
      this.syncTrayProgress(true)
    },

    clear(scope?: string) {
      if (!scope) {
        for (const t of this.tasks) releaseTaskBackend(t)
        this.tasks = []
        byteMap.clear()
        expected.clear()
        this.syncTrayProgress(true)
        return
      }
      const removedTasks = this.tasks.filter((t) => t.scope === scope)
      this.tasks = this.tasks.filter((t) => t.scope !== scope)
      for (const t of removedTasks) {
        releaseTaskBackend(t)
        dropTaskTracking(t.key)
      }
      this.syncTrayProgress(true)
    },
  },
})
