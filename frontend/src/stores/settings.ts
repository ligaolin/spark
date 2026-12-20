import { defineStore } from 'pinia'
import { SettingsService } from '../utils/wails'
import { applyTheme, cacheTheme, type Theme } from '../utils/theme'

// 全局配置（存数据库 settings 表，key-value，可随时扩展）
export const useSettingsStore = defineStore('settings', {
  state: () => ({
    values: {} as Record<string, string>,
    loaded: false,
  }),

  getters: {
    // 保活间隔（秒，0=关闭）
    keepaliveInterval(state): number {
      const v = parseInt(state.values['keepalive.interval'] ?? '', 10)
      return Number.isFinite(v) ? v : 20
    },
    // 进程管理自动刷新间隔（秒）
    processRefreshInterval(state): number {
      const v = parseInt(state.values['process.refresh'] ?? '', 10)
      return Number.isFinite(v) && v > 0 ? v : 5
    },
    // 网络面板自动刷新间隔（秒）
    networkRefreshInterval(state): number {
      const v = parseInt(state.values['network.refresh'] ?? '', 10)
      return Number.isFinite(v) && v > 0 ? v : 5
    },
    // 断线自动重连（默认开启）
    terminalAutoReconnect(state): boolean {
      return state.values['terminal.autoReconnect'] !== '0'
    },
    // 会话日志自动落盘（默认关闭，需在设置中显式开启）
    terminalLogEnabled(state): boolean {
      return state.values['terminal.logEnabled'] === '1'
    },
    // 终端多行粘贴前弹确认（默认开启，可在设置中关闭）
    terminalPasteConfirm(state): boolean {
      return state.values['terminal.pasteConfirm'] !== '0'
    },
    // 终端字号
    terminalFontSize(state): number {
      const v = parseInt(state.values['terminal.fontSize'] ?? '', 10)
      return Number.isFinite(v) && v >= 8 && v <= 32 ? v : 13
    },
    // 终端回滚缓冲行数
    terminalScrollback(state): number {
      const v = parseInt(state.values['terminal.scrollback'] ?? '', 10)
      return Number.isFinite(v) && v >= 100 && v <= 200000 ? v : 8000
    },
    // 终端字体（留空 = 默认等宽字体栈）
    terminalFontFamily(state): string {
      return (state.values['terminal.fontFamily'] ?? '').trim()
    },
    // 终端行高（1.0 - 2.0）
    terminalLineHeight(state): number {
      const v = parseFloat(state.values['terminal.lineHeight'] ?? '')
      return Number.isFinite(v) && v >= 1 && v <= 2 ? v : 1
    },
    // 终端光标样式：block / underline / bar
    terminalCursorStyle(state): 'block' | 'underline' | 'bar' {
      const v = state.values['terminal.cursorStyle']
      return v === 'underline' || v === 'bar' ? v : 'block'
    },
    // 终端配色主题（auto = 跟随应用明暗主题）
    terminalColorTheme(state): string {
      return state.values['terminal.colorTheme'] || 'auto'
    },
    // 启动时自动恢复上次的 SSH 终端布局（默认开启）
    terminalRestoreLayout(state): boolean {
      return state.values['terminal.restoreLayout'] !== '0'
    },
    // 传输完成后发送系统通知（默认开启，可在设置中关闭）
    transferSystemNotify(state): boolean {
      return state.values['transfer.systemNotify'] !== '0'
    },
    // 传输完成后比对本地与远端文件的 SHA-256（默认关闭，避免大文件多读一遍远端）
    transferVerifySHA256(state): boolean {
      return state.values['transfer.verifySha256'] === '1'
    },
    // 资源管理器右键菜单（默认开启）
    shellMenuEnabled(state): boolean {
      return state.values['shellMenu.enabled'] !== '0'
    },
    // 点窗口关闭按钮的行为：minimize=缩小到托盘，exit=直接退出
    windowCloseAction(state): 'minimize' | 'exit' {
      return state.values['window.closeAction'] === 'exit' ? 'exit' : 'minimize'
    },
    // REST 请求跳过 TLS 证书验证
    restInsecureSkipVerify(state): boolean {
      return state.values['rest.insecureSkipVerify'] === '1'
    },
    // 编辑器是否自动换行（长行折行显示）
    editorWordWrap(state): boolean {
      return state.values['editor.wordWrap'] !== '0'
    },
    // 编辑器双击选中单词时的分隔符（留空 = 默认：字母数字为单词，其余符号都截断）
    editorWordSeparators(state): string {
      return state.values['editor.wordSeparators'] ?? ''
    },
    // 编辑器切换标签时，是否在左侧文件树自动展开并选中、滚动到对应文件（默认开启）
    editorTreeFollow(state): boolean {
      return state.values['editor.treeFollow'] !== '0'
    },
    // 文件搜索默认排除的 glob（逗号/换行分隔，与搜索面板内填写的排除项叠加）
    searchExclude(state): string {
      return state.values['search.exclude'] ?? ''
    },
    // 明暗主题（默认暗色，保持现有行为）
    theme(state): Theme {
      return state.values['app.theme'] === 'light' ? 'light' : 'dark'
    },
    // 代码编辑器里 Ctrl+点击链接的打开方式：popup=保持 Monaco 默认（弹出窗口），
    // browser=系统默认浏览器，window=应用内独立窗口
    editorLinkOpenMode(state): 'popup' | 'browser' | 'window' {
      const v = state.values['editor.linkOpenMode']
      return v === 'browser' || v === 'window' ? v : 'popup'
    },
    // 更新：是否不再提示更新
    updateSuppress(state): boolean {
      return state.values['update.suppress'] === '1'
    },
    // 更新：跳过的版本号（跳过该版本后不再弹出）
    updateSkippedVersion(state): string {
      return state.values['update.skippedVersion'] ?? ''
    },
    // 侧边栏菜单可见性：逗号分隔的隐藏路径
    hiddenMenuPaths(state): Set<string> {
      const raw = (state.values['menu.hidden'] ?? '').trim()
      if (!raw) return new Set()
      return new Set(raw.split(',').map((s) => s.trim()).filter(Boolean))
    },
    // 侧边栏菜单顺序：逗号分隔的路径（为空沿用代码内默认顺序）
    menuOrderPaths(state): string[] {
      const raw = (state.values['menu.order'] ?? '').trim()
      if (!raw) return []
      return raw.split(',').map((s) => s.trim()).filter(Boolean)
    },
  },

  actions: {
    async load() {
      try {
        this.values = ((await SettingsService.GetAll()) ?? {}) as Record<string, string>
      } catch {
        this.values = {}
      }
      this.loaded = true
    },

    async set(key: string, value: string) {
      await SettingsService.Set(key, value)
      this.values[key] = value
    },

    // 切换明暗主题：持久化到数据库设置，并同步应用 + 写启动缓存
    async setTheme(theme: Theme) {
      await this.set('app.theme', theme)
      applyTheme(theme)
      cacheTheme(theme)
      SettingsService.SetTitleBarTheme(theme).catch(() => {})
    },
  },
})