import { defineStore } from 'pinia'
import { TerminalService } from '../utils/wails'
import type { ConnectOptions } from '../utils/wails'

export interface TerminalTab {
  key: string // 自增唯一 key（前端标识）
  sessionId: string
  title: string
  status: 'connecting' | 'connected' | 'closed' | 'error'
  error?: string
  opts: ConnectOptions
  // 来源已保存连接的 id（从连接管理打开时有值）：用于 SFTP 面板的目录收藏
  connId?: number
  exitCode?: number
  // 用户主动关闭 / 断开：退出事件不再触发自动重连
  closing?: boolean
  // 自动重连进行中时的尝试次数（0 / 未定义 = 非重连状态）
  reconnectAttempt?: number
}

let tabSeq = 1

export const useTerminalStore = defineStore('terminal', {
  state: () => ({
    tabs: [] as TerminalTab[],
    activeKey: '',
    // 分屏：第二块窗格显示的标签 key（空 = 未分屏，最多左右/上下两个窗格）
    splitKey: '',
    splitDir: 'row' as 'row' | 'column',
    // 同步输入：开启后当前窗格的键盘输入广播到所有已连接标签
    broadcastInput: false,
    // 每个标签当前在终端里选中的文本（供 AI 面板「引用选中文本」使用）
    selectionByTab: {} as Record<string, string>,
  }),

  getters: {
    activeTab(state): TerminalTab | undefined {
      return state.tabs.find((t) => t.key === state.activeKey)
    },
  },

  actions: {
    addTab(opts: ConnectOptions, connId?: number, connName?: string): TerminalTab {
      const tab: TerminalTab = {
        key: `tab-${tabSeq++}`,
        sessionId: '',
        title: connName || (opts.host ? `${opts.username}@${opts.host}:${opts.port || 22}` : '新会话'),
        status: 'connecting',
        opts: { ...opts },
        ...(connId ? { connId } : {}),
      }
      this.tabs.push(tab)
      this.activeKey = tab.key
      return tab
    },

    removeTab(key: string) {
      const idx = this.tabs.findIndex((t) => t.key === key)
      if (idx < 0) return
      const tab = this.tabs[idx]
      tab.closing = true
      // 先从界面移除标签并修正活动/分屏状态，再异步通知后端断开；
      // 即使后端调用同步抛错或卡住，标签也一定能关掉。
      this.tabs.splice(idx, 1)
      if (this.splitKey === key) {
        this.splitKey = ''
      }
      if (this.activeKey === key) {
        if (this.splitKey) {
          // 主窗格关闭后把分屏窗格提升为主窗格
          this.activeKey = this.splitKey
          this.splitKey = ''
        } else {
          this.activeKey = this.tabs.length ? this.tabs[Math.max(0, idx - 1)].key : ''
        }
      }
      if (tab.sessionId) {
        try {
          TerminalService.Disconnect(tab.sessionId).catch(() => undefined)
        } catch {
          // 忽略断开调用异常
        }
      }
    },

    renameTab(key: string, title: string) {
      const tab = this.tabs.find((t) => t.key === key)
      if (tab && title.trim()) tab.title = title.trim()
    },

    // 拖拽重排标签：把 fromKey 移动到 toKey 所在位置
    moveTab(fromKey: string, toKey: string) {
      if (fromKey === toKey) return
      const from = this.tabs.findIndex((t) => t.key === fromKey)
      const to = this.tabs.findIndex((t) => t.key === toKey)
      if (from < 0 || to < 0) return
      const [tab] = this.tabs.splice(from, 1)
      this.tabs.splice(to, 0, tab)
    },

    setActive(key: string) {
      if (!key) return
      // 分屏时点击第二窗格：把两个窗格位置互换，使被点击的标签成为活动标签
      // （活动标签始终在主窗格，右侧面板随活动标签切换）
      if (this.splitKey && key === this.splitKey && this.activeKey && this.activeKey !== key) {
        const prev = this.activeKey
        this.activeKey = key
        this.splitKey = prev
        return
      }
      this.activeKey = key
    },

    // 设置分屏窗格显示的标签与方向（其它标签仍是有效标签页，只是不可见）
    setSplitTab(key: string, dir: 'row' | 'column' = 'row') {
      if (!key) return
      if (key === this.activeKey) {
        // 自己不能和自己分屏：若有其它标签则换一个
        const other = this.tabs.find((t) => t.key !== key)
        if (!other) return
        key = other.key
      }
      this.splitKey = key
      this.splitDir = dir
    },

    setSplitDir(dir: 'row' | 'column') {
      this.splitDir = dir
    },

    closeSplit() {
      this.splitKey = ''
    },

    toggleBroadcast() {
      this.broadcastInput = !this.broadcastInput
    },

    setSelection(key: string, text: string) {
      if (text) this.selectionByTab[key] = text
      else delete this.selectionByTab[key]
    },

    markConnecting(key: string) {
      const tab = this.tabs.find((t) => t.key === key)
      if (tab) {
        tab.status = 'connecting'
        tab.error = undefined
        tab.exitCode = undefined
      }
    },

    markConnected(key: string, sessionId: string) {
      const tab = this.tabs.find((t) => t.key === key)
      if (tab) {
        tab.sessionId = sessionId
        tab.status = 'connected'
        tab.error = undefined
        tab.reconnectAttempt = undefined
      }
    },

    // 异常断线后自动重连：状态保持 connecting 并记录第几次尝试（显示在遮罩上）
    markReconnecting(key: string, attempt: number) {
      const tab = this.tabs.find((t) => t.key === key)
      if (tab) {
        tab.status = 'connecting'
        tab.sessionId = ''
        tab.error = undefined
        tab.exitCode = undefined
        tab.reconnectAttempt = attempt
      }
    },

    markClosed(key: string, code: number, error?: string) {
      const tab = this.tabs.find((t) => t.key === key)
      if (tab && tab.status !== 'closed') {
        tab.status = 'closed'
        tab.exitCode = code
        tab.error = error
      }
    },

    markError(key: string, error: string) {
      const tab = this.tabs.find((t) => t.key === key)
      if (tab) {
        tab.status = 'error'
        tab.error = error
      }
    },
  },
})