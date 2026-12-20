<template>
  <div class="cfg-list">
    <div class="cfg-row">
      <div class="cfg-info">
        <div class="cfg-label">连接保活间隔（秒）</div>
        <div class="cfg-desc">SSH / SFTP 发 keepalive、FTP 发 NOOP 的间隔；填 0 表示关闭保活。修改后对之后建立的连接生效</div>
      </div>
      <div class="cfg-ctrl">
        <el-input-number v-model="keepaliveVal" :min="0" :max="300" :step="5" size="small" />
        <el-button size="small" type="primary" :loading="savingKeepalive" @click="saveKeepalive">
          保存
        </el-button>
      </div>
    </div>

    <div class="cfg-row">
      <div class="cfg-info">
        <div class="cfg-label">兼容旧版 SSH 算法</div>
        <div class="cfg-desc">
          允许连接使用已被现代 SSH 默认移除的旧算法（ssh-rsa、diffie-hellman-group14-sha1、aes*-cbc 等），
          用于老式交换机 / 路由器 / 嵌入式设备；开启会降低握手强度，仅在对端确实连不上时打开。对之后建立的连接生效
        </div>
      </div>
      <div class="cfg-ctrl">
        <el-switch v-model="legacySshVal" />
        <el-button size="small" type="primary" :loading="savingLegacySsh" @click="saveLegacySsh">
          保存
        </el-button>
      </div>
    </div>

    <div class="cfg-row">
      <div class="cfg-info">
        <div class="cfg-label">传输限速（KB/s）</div>
        <div class="cfg-desc">
          SFTP / FTP 上传、下载与远端复制共享的总带宽上限；填 0 表示不限速。
          保存后对之后开始的传输生效
        </div>
      </div>
      <div class="cfg-ctrl">
        <el-input-number v-model="transferLimitVal" :min="0" :max="1048576" :step="128" size="small" />
        <el-button size="small" type="primary" :loading="savingTransferLimit" @click="saveTransferLimit">
          保存
        </el-button>
      </div>
    </div>

    <div class="cfg-row">
      <div class="cfg-info">
        <div class="cfg-label">传输完成系统通知</div>
        <div class="cfg-desc">
          上传、下载、复制、压缩解压等传输任务结束（完成或失败）时发送系统通知；
          并在系统托盘图标的悬停提示中显示当前传输进度。关闭后不再弹出系统通知
        </div>
      </div>
      <div class="cfg-ctrl">
        <el-switch v-model="systemNotifyVal" @change="saveSystemNotify" />
      </div>
    </div>

    <div class="cfg-row">
      <div class="cfg-info">
        <div class="cfg-label">传输完成后校验 SHA-256</div>
        <div class="cfg-desc">
          每次上传 / 下载完成后比对本地与远端文件的 SHA-256，发现内容不一致时报错并终止该文件；
          默认关闭（校验大文件会额外读取一遍远端，开启后速度会变慢）。保存后对之后开始的传输生效
        </div>
      </div>
      <div class="cfg-ctrl">
        <el-switch v-model="verifyShaVal" />
        <el-button size="small" type="primary" :loading="savingVerifySha" @click="saveVerifySha">
          保存
        </el-button>
      </div>
    </div>

    <div class="cfg-row">
      <div class="cfg-info">
        <div class="cfg-label">进程管理自动刷新间隔（秒）</div>
        <div class="cfg-desc">进程列表定时刷新的频率，设置后立即生效</div>
      </div>
      <div class="cfg-ctrl">
        <el-input-number v-model="processVal" :min="1" :max="300" :step="1" size="small" />
        <el-button size="small" type="primary" :loading="savingProcess" @click="saveProcess">
          保存
        </el-button>
      </div>
    </div>

    <div class="cfg-row">
      <div class="cfg-info">
        <div class="cfg-label">网络面板自动刷新间隔（秒）</div>
        <div class="cfg-desc">网络信息（接口 / 端口 / 路由 / DNS）定时刷新的频率，设置后立即生效</div>
      </div>
      <div class="cfg-ctrl">
        <el-input-number v-model="networkVal" :min="1" :max="300" :step="1" size="small" />
        <el-button size="small" type="primary" :loading="savingNetwork" @click="saveNetwork">
          保存
        </el-button>
      </div>
    </div>

    <div class="cfg-row">
      <div class="cfg-info">
        <div class="cfg-label">终端字号</div>
        <div class="cfg-desc">SSH 终端字体大小，保存后立即对已打开的终端生效</div>
      </div>
      <div class="cfg-ctrl">
        <el-input-number v-model="fontVal" :min="8" :max="32" :step="1" size="small" />
        <el-button size="small" type="primary" :loading="savingFont" @click="saveFont">
          保存
        </el-button>
      </div>
    </div>

    <div class="cfg-row cfg-row-col">
      <div class="cfg-info">
        <div class="cfg-label">终端外观</div>
        <div class="cfg-desc">
          SSH 终端与本地终端共用的字体、行高、光标样式与配色主题；保存后立即对已打开的终端生效。
          字体留空使用默认等宽字体栈（Cascadia Code / JetBrains Mono / Consolas）
        </div>
      </div>
      <div class="cfg-ctrl" style="flex-wrap: wrap">
        <el-input v-model="termFontFamilyVal" size="small" style="width: 220px"
          placeholder="默认字体栈" clearable />
        <span class="cfg-unit">行高</span>
        <el-input-number v-model="termLineHeightVal" :min="1" :max="2" :step="0.1" :precision="1"
          size="small" style="width: 100px" />
        <el-select v-model="termCursorStyleVal" size="small" style="width: 110px">
          <el-option label="块状光标" value="block" />
          <el-option label="下划线光标" value="underline" />
          <el-option label="竖线光标" value="bar" />
        </el-select>
        <el-select v-model="termColorThemeVal" size="small" style="width: 150px">
          <el-option v-for="p in terminalColorPresets" :key="p.id" :label="p.label" :value="p.id" />
        </el-select>
        <el-button size="small" type="primary" :loading="savingTermAppearance" @click="saveTermAppearance">
          保存
        </el-button>
      </div>
    </div>

    <div class="cfg-row">
      <div class="cfg-info">
        <div class="cfg-label">终端回滚缓冲行数</div>
        <div class="cfg-desc">终端保留的历史输出行数（100 - 200000，默认 8000）；调大能回看更多日志但占用更多内存。保存后立即对已打开的终端生效</div>
      </div>
      <div class="cfg-ctrl">
        <el-input-number v-model="termScrollbackVal" :min="100" :max="200000" :step="1000" size="small" />
        <el-button size="small" type="primary" :loading="savingScrollback" @click="saveScrollback">
          保存
        </el-button>
      </div>
    </div>

    <div class="cfg-row">
      <div class="cfg-info">
        <div class="cfg-label">终端断线自动重连</div>
        <div class="cfg-desc">
          SSH 连接意外断开时自动重连并恢复断开前的工作目录（最多重试 5 次，逐次拉长间隔）；
          手动断开或主动关闭的会话不会重连。对之后断开的会话生效
        </div>
      </div>
      <div class="cfg-ctrl">
        <el-switch v-model="autoReconnectVal" />
        <el-button size="small" type="primary" :loading="savingAutoReconnect" @click="saveAutoReconnect">
          保存
        </el-button>
      </div>
    </div>

    <div class="cfg-row">
      <div class="cfg-info">
        <div class="cfg-label">终端多行粘贴确认</div>
        <div class="cfg-desc">
          粘贴内容包含多行时先弹窗确认，避免误粘贴导致多行命令被直接执行；关闭后直接粘贴。保存后立即生效
        </div>
      </div>
      <div class="cfg-ctrl">
        <el-switch v-model="pasteConfirmVal" />
        <el-button size="small" type="primary" :loading="savingPasteConfirm" @click="savePasteConfirm">
          保存
        </el-button>
      </div>
    </div>

    <div class="cfg-row">
      <div class="cfg-info">
        <div class="cfg-label">启动时自动恢复终端布局</div>
        <div class="cfg-desc">
          上次退出时打开的 SSH 标签、分屏与右侧面板会在启动后自动恢复并自动重连；
          关闭后启动时不会自动创建/连接上次的标签。对下次启动生效
        </div>
      </div>
      <div class="cfg-ctrl">
        <el-switch v-model="restoreLayoutVal" />
        <el-button size="small" type="primary" :loading="savingRestoreLayout" @click="saveRestoreLayout">
          保存
        </el-button>
      </div>
    </div>

    <div class="cfg-row">
      <div class="cfg-info">
        <div class="cfg-label">终端会话日志</div>
        <div class="cfg-desc">
          把每个 SSH 会话的输出自动写入文本日志（去除终端控制序列），按文件大小自动轮转；
          默认关闭（日志为明文，可能包含服务器输出中的敏感信息），开启后对之后建立的会话生效
        </div>
      </div>
      <div class="cfg-ctrl">
        <el-switch v-model="logEnabledVal" />
        <el-button size="small" type="primary" :loading="savingLogEnabled" @click="saveLogEnabled">
          保存
        </el-button>
      </div>
    </div>

    <div class="cfg-row cfg-row-col">
      <div class="cfg-info">
        <div class="cfg-label">会话日志目录与轮转</div>
        <div class="cfg-desc">
          日志目录留空 = 默认目录（当前生效：<span class="mono-inline">{{ defaultLogDir || '…' }}</span>）；
          单个日志超过上限（MB）后轮转，最多保留指定份数，更早的自动删除。
          保存后对之后建立的会话生效
        </div>
      </div>
      <div class="cfg-ctrl">
        <el-input v-model="logDirVal" size="small" style="width: 240px"
          placeholder="留空=默认目录" clearable />
        <el-input-number v-model="logMaxMBVal" :min="1" :max="1024" :step="1" size="small"
          style="width: 120px" />
        <span class="cfg-unit">MB / 份，保留</span>
        <el-input-number v-model="logKeepVal" :min="1" :max="50" :step="1" size="small" style="width: 90px" />
        <span class="cfg-unit">份</span>
        <el-button size="small" type="primary" :loading="savingLogCfg" @click="saveLogCfg">
          保存
        </el-button>
        <el-button size="small" @click="openLogViewer">查看日志</el-button>
      </div>
    </div>

    <el-dialog v-model="logViewerVisible" title="SSH 会话日志" width="860px" append-to-body>
      <div class="log-viewer">
        <div class="log-list">
          <div class="log-list-head">
            <span>日志文件（{{ logFiles.length }}）</span>
            <el-button size="small" text @click="refreshLogs">刷新</el-button>
          </div>
          <div v-if="logFiles.length === 0" class="log-empty">暂无日志文件</div>
          <div v-for="f in logFiles" :key="f.name" class="log-item"
            :class="{ active: f.name === activeLogName }" @click="viewLog(f.name)">
            <span class="log-item-name" :title="f.name">{{ f.name }}</span>
            <span class="log-item-meta">{{ formatSize(f.size) }}</span>
            <el-button size="small" text type="danger" @click.stop="deleteLog(f.name)">删除</el-button>
          </div>
        </div>
        <div class="log-content">
          <div class="log-path mono-inline">{{ defaultLogDir }}</div>
          <pre v-if="activeLogContent" class="log-pre">{{ activeLogContent }}</pre>
          <div v-else class="log-empty">点击左侧日志文件查看内容</div>
        </div>
      </div>
    </el-dialog>

    <div class="cfg-row">
      <div class="cfg-info">
        <div class="cfg-label">编辑器自动换行</div>
        <div class="cfg-desc">代码 / 文本编辑器（文档管理、远程文件编辑）中长行是否折行显示；关闭时出现横向滚动条。保存后立即对已打开的编辑器生效</div>
      </div>
      <div class="cfg-ctrl">
        <el-switch v-model="wordWrapVal" />
        <el-button size="small" type="primary" :loading="savingWordWrap" @click="saveWordWrap">
          保存
        </el-button>
      </div>
    </div>

    <div class="cfg-row">
      <div class="cfg-info">
        <div class="cfg-label">编辑器选中分隔符</div>
        <div class="cfg-desc">
          双击选中单词时的截断字符。<b>留空 = 连选</b>：除空格、回车（换行）外全部可连选，
          如 <span class="mono-inline">user_name</span>、<span class="mono-inline">user.name</span> 都能整体选中。
          填写分隔符（如 <span class="mono-inline">_</span> 或 <span class="mono-inline">._-</span>）后，
          只有列出的字符处截断，空格、换行始终截断无需配置。保存后立即对已打开的编辑器生效
        </div>
      </div>
      <div class="cfg-ctrl">
        <el-input v-model="wordSepVal" size="small" style="width: 120px" maxlength="32"
          placeholder="留空=默认" clearable />
        <el-button size="small" type="primary" :loading="savingWordSep" @click="saveWordSep">
          保存
        </el-button>
      </div>
    </div>

    <div class="cfg-row">
      <div class="cfg-info">
        <div class="cfg-label">编辑器切换标签自动定位文件</div>
        <div class="cfg-desc">
          在编辑器（本地文件夹 / SFTP / FTP 用编辑器打开目录）里切换已打开文件的标签时，
          左侧文件树自动展开所在目录、选中并滚动到该文件；关闭后仅切换标签不移动树。
          保存后立即生效
        </div>
      </div>
      <div class="cfg-ctrl">
        <el-switch v-model="treeFollowVal" />
        <el-button size="small" type="primary" :loading="savingTreeFollow" @click="saveTreeFollow">
          保存
        </el-button>
      </div>
    </div>

    <div class="cfg-row">
      <div class="cfg-info">
        <div class="cfg-label">搜索排除</div>
        <div class="cfg-desc">
          文件搜索（本地 / SFTP / FTP）默认排除的 glob 模式，逗号或换行分隔，如
          <span class="mono-inline">node_modules, dist, *.log</span>。
          搜索面板里填写的排除项会与这里叠加生效；排除目录会跳过整个子树。保存后立即生效
        </div>
      </div>
      <div class="cfg-ctrl">
        <el-input v-model="searchExcludeVal" size="small" style="width: 260px"
          placeholder="node_modules, dist, *.log" clearable type="textarea" autosize />
        <el-button size="small" type="primary" :loading="savingSearchExclude" @click="saveSearchExclude">
          保存
        </el-button>
      </div>
    </div>

    <div class="cfg-row">
      <div class="cfg-info">
        <div class="cfg-label">编辑器链接打开方式</div>
        <div class="cfg-desc">
          代码编辑器（文档管理 / 本地文件 / SFTP / FTP 的编辑器）里
          <b>Ctrl+点击</b> <span class="mono-inline">http(s)://</span> 链接时的打开方式：
          <b>默认</b>=沿用编辑器自带行为（弹出窗口）；<b>系统浏览器</b>=交给系统默认浏览器打开；
          <b>应用窗口</b>=在应用内独立窗口打开（顶层窗口、经本地代理访问、同名去重）。
          保存后立即生效，只对之后点击的链接生效
        </div>
      </div>
      <div class="cfg-ctrl">
        <el-select v-model="linkOpenModeVal" size="small" style="width: 132px">
          <el-option label="默认（弹出窗口）" value="popup" />
          <el-option label="系统浏览器" value="browser" />
          <el-option label="应用窗口" value="window" />
        </el-select>
        <el-button size="small" type="primary" :loading="savingLinkOpenMode" @click="saveLinkOpenMode">
          保存
        </el-button>
      </div>
    </div>

    <div class="cfg-row">
      <div class="cfg-info">
        <div class="cfg-label">点击窗口关闭按钮时</div>
        <div class="cfg-desc">
          「缩小到托盘」会把窗口隐藏到任务栏右下角的托盘区，程序继续在后台运行（连接保持不断）；
          左键点击托盘图标可重新显示窗口，右键点击可选择退出。保存后立即生效
        </div>
      </div>
      <div class="cfg-ctrl">
        <el-select v-model="closeActionVal" size="small" style="width: 132px">
          <el-option label="缩小到托盘" value="minimize" />
          <el-option label="直接退出" value="exit" />
        </el-select>
        <el-button size="small" type="primary" :loading="savingCloseAction" @click="saveCloseAction">
          保存
        </el-button>
      </div>
    </div>

    <div class="cfg-row">
      <div class="cfg-info">
        <div class="cfg-label">资源管理器右键菜单</div>
        <div class="cfg-desc">在 Windows 资源管理器的文件/文件夹右键菜单中添加「Spark终端打开」「Spark编辑器打开」；关闭后立即移除</div>
      </div>
      <div class="cfg-ctrl">
        <el-switch v-model="shellMenuVal" />
        <el-button size="small" type="primary" :loading="savingShellMenu" @click="saveShellMenu">
          保存
        </el-button>
      </div>
    </div>

    <div class="cfg-row">
      <div class="cfg-info">
        <div class="cfg-label">开机启动</div>
        <!-- <div class="cfg-desc">登录系统后自动启动 Spark（Windows 写入注册表启动项，macOS 写入 LaunchAgent，Linux 写入 autostart）</div> -->
      </div>
      <div class="cfg-ctrl">
        <el-switch v-model="autoStartVal" :loading="savingAutoStart" @change="saveAutoStart" />
      </div>
    </div>

    <div class="cfg-row">
      <div class="cfg-info">
        <div class="cfg-label">检查更新</div>
        <div class="cfg-desc">点击手动检查是否有新版本；如有新版本将弹出更新提示窗口</div>
      </div>
      <div class="cfg-ctrl">
        <el-button size="small" type="primary" :loading="checking" @click="checkUpdate">检查更新</el-button>
      </div>
    </div>

    <div class="cfg-row">
      <div class="cfg-info">
        <div class="cfg-label">不再提示更新</div>
        <div class="cfg-desc">开启后启动时不再自动弹出新版本提示；关闭后恢复自动检查更新</div>
      </div>
      <div class="cfg-ctrl">
        <el-switch v-model="suppressVal" @change="saveSuppress" />
      </div>
    </div>

    <div class="cfg-row cfg-row-col">
      <div class="cfg-info">
        <div class="cfg-label">侧边栏菜单</div>
        <div class="cfg-desc">拖动行或点击箭头调整顺序，勾选控制是否显示；点击保存后侧边栏立即刷新</div>
      </div>
      <div class="cfg-ctrl menu-order">
        <div class="menu-order-list">
          <div v-for="(path, i) in menuOrder" :key="path" class="menu-order-item"
            :class="{ dragging: dragIndex === i, 'drop-target': dropIndex === i }" draggable="true"
            @dragstart="onDragStart(i, $event)" @dragover.prevent="onDragOver(i)" @dragleave="onDragLeave(i)"
            @drop.prevent="onDrop(i)" @dragend="onDragEnd">
            <el-icon class="drag-handle" title="拖动排序"><Rank /></el-icon>
            <el-checkbox :model-value="!hiddenSet.has(path)" @change="(v) => toggleMenu(path, !!v)">
              {{ menuLabel(path) }}
            </el-checkbox>
            <span class="order-btns">
              <el-button size="small" text :disabled="i === 0" title="上移" @click="moveMenu(i, -1)">
                <el-icon><ArrowUp /></el-icon>
              </el-button>
              <el-button size="small" text :disabled="i === menuOrder.length - 1" title="下移"
                @click="moveMenu(i, 1)">
                <el-icon><ArrowDown /></el-icon>
              </el-button>
            </span>
          </div>
        </div>
        <div class="menu-order-actions">
          <el-button size="small" text @click="resetMenuOrder">恢复默认顺序</el-button>
          <el-button size="small" type="primary" :loading="savingMenu" @click="saveMenu">保存</el-button>
        </div>
      </div>
    </div>

    <div class="cfg-note">更多配置项会陆续加到这里（配置存于本地数据库 settings 表）。</div>
  </div>
</template>

<script setup lang="ts">
import { ref, onMounted } from 'vue'
import { ElMessage } from 'element-plus'
import { Rank, ArrowUp, ArrowDown } from '@element-plus/icons-vue'
import { useSettingsStore } from '../stores/settings'
import { SettingsService, ShellMenuService, TerminalService } from '../utils/wails'
import { checkForUpdatesManual, setUpdateSuppress } from '../utils/updateCheck'
import { terminalColorPresets } from '../utils/terminalAppearance'

const settings = useSettingsStore()

const keepaliveVal = ref(20)
const legacySshVal = ref(false)
const savingLegacySsh = ref(false)
const transferLimitVal = ref(0)
const savingTransferLimit = ref(false)
const systemNotifyVal = ref(true)
const verifyShaVal = ref(false)
const savingVerifySha = ref(false)
const processVal = ref(5)
const networkVal = ref(5)
const fontVal = ref(13)
const termScrollbackVal = ref(8000)
const termFontFamilyVal = ref('')
const termLineHeightVal = ref(1)
const termCursorStyleVal = ref<'block' | 'underline' | 'bar'>('block')
const termColorThemeVal = ref('auto')
const savingTermAppearance = ref(false)
const savingScrollback = ref(false)
const restoreLayoutVal = ref(true)
const savingRestoreLayout = ref(false)
const shellMenuVal = ref(true)
const savingShellMenu = ref(false)
const autoReconnectVal = ref(true)
const pasteConfirmVal = ref(true)
const savingPasteConfirm = ref(false)
const logEnabledVal = ref(false)
const logDirVal = ref('')
const logMaxMBVal = ref(8)
const logKeepVal = ref(5)
const defaultLogDir = ref('')
const logViewerVisible = ref(false)
const logFiles = ref<{ name: string; size: number; modTime: string }[]>([])
const activeLogName = ref('')
const activeLogContent = ref('')
const savingAutoReconnect = ref(false)
const savingLogEnabled = ref(false)
const savingLogCfg = ref(false)
const wordWrapVal = ref(true)
const wordSepVal = ref('')
const treeFollowVal = ref(true)
const searchExcludeVal = ref('')
const linkOpenModeVal = ref<'popup' | 'browser' | 'window'>('popup')
const closeActionVal = ref<'minimize' | 'exit'>('minimize')
const autoStartVal = ref(false)
const savingKeepalive = ref(false)
const savingProcess = ref(false)
const savingNetwork = ref(false)
const savingFont = ref(false)
const savingWordWrap = ref(false)
const savingWordSep = ref(false)
const savingTreeFollow = ref(false)
const savingSearchExclude = ref(false)
const savingLinkOpenMode = ref(false)
const savingCloseAction = ref(false)
const savingAutoStart = ref(false)
const suppressVal = ref(false)
const checking = ref(false)

// 侧边栏菜单可见性与排序
const allMenuItems = [
    { path: '/local-terminal', label: '本地终端' },
    { path: '/connections', label: '连接管理' },
    { path: '/terminal', label: 'SSH 终端' },
    { path: '/ftp', label: 'FTP 文件' },
    { path: '/rest', label: 'REST 请求' },
    { path: '/documents', label: '文档管理' },
    { path: '/sites', label: '站点管理' },
    { path: '/remote-editor', label: '编辑器' },
]
const defaultMenuOrder = allMenuItems.map((m) => m.path)
const hiddenSet = ref(new Set<string>())
const menuOrder = ref<string[]>([...defaultMenuOrder])
const savingMenu = ref(false)
const dragIndex = ref(-1)
const dropIndex = ref(-1)

function menuLabel(path: string): string {
    return allMenuItems.find((m) => m.path === path)?.label ?? path
}

// 已保存顺序可能缺少新版本新增的菜单项：去掉未知/重复项，缺失项按默认顺序补在末尾
function normalizeOrder(order: string[]): string[] {
    const known = new Set(defaultMenuOrder)
    const seen = new Set<string>()
    const out: string[] = []
    for (const p of order) {
        if (!known.has(p) || seen.has(p)) continue
        seen.add(p)
        out.push(p)
    }
    for (const p of defaultMenuOrder) {
        if (!seen.has(p)) out.push(p)
    }
    return out
}

function moveMenu(i: number, delta: number) {
    const j = i + delta
    if (j < 0 || j >= menuOrder.value.length) return
    const next = [...menuOrder.value]
    ;[next[i], next[j]] = [next[j], next[i]]
    menuOrder.value = next
}

function resetMenuOrder() {
    menuOrder.value = [...defaultMenuOrder]
}

function onDragStart(i: number, e: DragEvent) {
    dragIndex.value = i
    if (e.dataTransfer) {
        e.dataTransfer.effectAllowed = 'move'
        e.dataTransfer.setData('text/plain', String(i))
    }
}

function onDragOver(i: number) {
    if (dragIndex.value >= 0 && i !== dragIndex.value) dropIndex.value = i
}

function onDragLeave(i: number) {
    if (dropIndex.value === i) dropIndex.value = -1
}

function onDrop(i: number) {
    const from = dragIndex.value
    dragIndex.value = -1
    dropIndex.value = -1
    if (from < 0 || from === i) return
    const next = [...menuOrder.value]
    const [moved] = next.splice(from, 1)
    next.splice(i, 0, moved)
    menuOrder.value = next
}

function onDragEnd() {
    dragIndex.value = -1
    dropIndex.value = -1
}

onMounted(async () => {
  await settings.load()
  keepaliveVal.value = settings.keepaliveInterval
  legacySshVal.value = settings.values['ssh.legacyAlgorithms'] === '1'
  {
    const limit = parseInt(settings.values['transfer.speedLimitKB'] ?? '', 10)
    transferLimitVal.value = Number.isFinite(limit) && limit > 0 ? limit : 0
  }
  systemNotifyVal.value = settings.transferSystemNotify
  verifyShaVal.value = settings.transferVerifySHA256
  processVal.value = settings.processRefreshInterval
  networkVal.value = settings.networkRefreshInterval
  fontVal.value = settings.terminalFontSize
  termScrollbackVal.value = settings.terminalScrollback
  termFontFamilyVal.value = settings.terminalFontFamily
  termLineHeightVal.value = settings.terminalLineHeight
  termCursorStyleVal.value = settings.terminalCursorStyle
  termColorThemeVal.value = settings.terminalColorTheme
  restoreLayoutVal.value = settings.terminalRestoreLayout
  shellMenuVal.value = settings.shellMenuEnabled
  autoReconnectVal.value = settings.terminalAutoReconnect
  pasteConfirmVal.value = settings.terminalPasteConfirm
  logEnabledVal.value = settings.terminalLogEnabled
  logDirVal.value = settings.values['terminal.logDir'] ?? ''
  {
    const mb = parseInt(settings.values['terminal.logMaxMB'] ?? '', 10)
    logMaxMBVal.value = Number.isFinite(mb) && mb >= 1 ? mb : 8
    const keep = parseInt(settings.values['terminal.logKeep'] ?? '', 10)
    logKeepVal.value = Number.isFinite(keep) && keep >= 1 ? keep : 5
  }
  TerminalService.LogDirectory()
    .then((d) => {
      defaultLogDir.value = d || ''
    })
    .catch(() => {})
  wordWrapVal.value = settings.editorWordWrap
  wordSepVal.value = settings.editorWordSeparators
  treeFollowVal.value = settings.editorTreeFollow
  searchExcludeVal.value = settings.searchExclude
  linkOpenModeVal.value = settings.editorLinkOpenMode
  closeActionVal.value = settings.windowCloseAction
  autoStartVal.value = await SettingsService.IsAutoStart()
  suppressVal.value = settings.updateSuppress
  hiddenSet.value = new Set(settings.hiddenMenuPaths)
  menuOrder.value = normalizeOrder(settings.menuOrderPaths)
})

async function saveTransferLimit() {
  savingTransferLimit.value = true
  try {
    await settings.set('transfer.speedLimitKB', String(Math.max(0, Math.round(transferLimitVal.value || 0))))
    ElMessage.success('已保存（对之后开始的传输生效）')
  } catch (e: any) {
    ElMessage.error(`保存失败：${e?.message || e}`)
  } finally {
    savingTransferLimit.value = false
  }
}

async function saveSystemNotify(v: boolean) {
  try {
    await settings.set('transfer.systemNotify', v ? '1' : '0')
    ElMessage.success(v ? '已开启传输完成系统通知' : '已关闭传输完成系统通知')
  } catch (e: any) {
    systemNotifyVal.value = !v
    ElMessage.error(`保存失败：${e?.message || e}`)
  }
}

async function saveVerifySha() {
  savingVerifySha.value = true
  try {
    await settings.set('transfer.verifySha256', verifyShaVal.value ? '1' : '0')
    ElMessage.success(
      verifyShaVal.value ? '已开启传输 SHA-256 校验（对之后开始的传输生效）' : '已关闭传输 SHA-256 校验',
    )
  } catch (e: any) {
    ElMessage.error(`保存失败：${e?.message || e}`)
  } finally {
    savingVerifySha.value = false
  }
}

async function saveLegacySsh() {
  savingLegacySsh.value = true
  try {
    await settings.set('ssh.legacyAlgorithms', legacySshVal.value ? '1' : '0')
    ElMessage.success(legacySshVal.value ? '已开启旧版 SSH 算法兼容（对之后的连接生效）' : '已关闭旧版 SSH 算法兼容')
  } catch (e: any) {
    ElMessage.error(`保存失败：${e?.message || e}`)
  } finally {
    savingLegacySsh.value = false
  }
}

async function saveKeepalive() {
  savingKeepalive.value = true
  try {
    await settings.set('keepalive.interval', String(keepaliveVal.value))
    ElMessage.success('已保存（对之后的连接生效）')
  } catch (e: any) {
    ElMessage.error(`保存失败：${e?.message || e}`)
  } finally {
    savingKeepalive.value = false
  }
}

async function saveProcess() {
  savingProcess.value = true
  try {
    await settings.set('process.refresh', String(processVal.value))
    ElMessage.success('已保存')
  } catch (e: any) {
    ElMessage.error(`保存失败：${e?.message || e}`)
  } finally {
    savingProcess.value = false
  }
}

async function saveNetwork() {
  savingNetwork.value = true
  try {
    await settings.set('network.refresh', String(networkVal.value))
    ElMessage.success('已保存')
  } catch (e: any) {
    ElMessage.error(`保存失败：${e?.message || e}`)
  } finally {
    savingNetwork.value = false
  }
}

async function saveTermAppearance() {
  savingTermAppearance.value = true
  try {
    const lh = Math.min(2, Math.max(1, Number(termLineHeightVal.value) || 1))
    await settings.set('terminal.fontFamily', termFontFamilyVal.value.trim())
    await settings.set('terminal.lineHeight', String(lh))
    await settings.set('terminal.cursorStyle', termCursorStyleVal.value)
    await settings.set('terminal.colorTheme', termColorThemeVal.value)
    ElMessage.success('已保存（终端外观立即生效）')
  } catch (e: any) {
    ElMessage.error(`保存失败：${e?.message || e}`)
  } finally {
    savingTermAppearance.value = false
  }
}

async function saveScrollback() {
  savingScrollback.value = true
  try {
    const n = Math.min(200000, Math.max(100, Math.round(termScrollbackVal.value || 8000)))
    await settings.set('terminal.scrollback', String(n))
    ElMessage.success('已保存（终端回滚行数立即生效）')
  } catch (e: any) {
    ElMessage.error(`保存失败：${e?.message || e}`)
  } finally {
    savingScrollback.value = false
  }
}

async function saveRestoreLayout() {
  savingRestoreLayout.value = true
  try {
    await settings.set('terminal.restoreLayout', restoreLayoutVal.value ? '1' : '0')
    ElMessage.success(
      restoreLayoutVal.value ? '已开启：下次启动自动恢复并连接终端标签' : '已关闭：下次启动不再自动恢复终端标签',
    )
  } catch (e: any) {
    ElMessage.error(`保存失败：${e?.message || e}`)
  } finally {
    savingRestoreLayout.value = false
  }
}

async function saveShellMenu() {
  savingShellMenu.value = true
  try {
    await ShellMenuService.SetEnabled(shellMenuVal.value)
    ElMessage.success(shellMenuVal.value ? '已注册资源管理器右键菜单' : '已移除资源管理器右键菜单')
  } catch (e: any) {
    shellMenuVal.value = !shellMenuVal.value
    ElMessage.error(`操作失败：${e?.message || e}`)
  } finally {
    savingShellMenu.value = false
  }
}

async function saveAutoReconnect() {
  savingAutoReconnect.value = true
  try {
    await settings.set('terminal.autoReconnect', autoReconnectVal.value ? '1' : '0')
    ElMessage.success(autoReconnectVal.value ? '已开启断线自动重连' : '已关闭断线自动重连')
  } catch (e: any) {
    ElMessage.error(`保存失败：${e?.message || e}`)
  } finally {
    savingAutoReconnect.value = false
  }
}

async function savePasteConfirm() {
  savingPasteConfirm.value = true
  try {
    await settings.set('terminal.pasteConfirm', pasteConfirmVal.value ? '1' : '0')
    ElMessage.success(pasteConfirmVal.value ? '已开启多行粘贴确认' : '已关闭多行粘贴确认')
  } catch (e: any) {
    ElMessage.error(`保存失败：${e?.message || e}`)
  } finally {
    savingPasteConfirm.value = false
  }
}

async function saveLogEnabled() {
  savingLogEnabled.value = true
  try {
    await settings.set('terminal.logEnabled', logEnabledVal.value ? '1' : '0')
    ElMessage.success(
      logEnabledVal.value ? '已开启会话日志（对之后建立的会话生效）' : '已关闭会话日志（对之后建立的会话生效）',
    )
  } catch (e: any) {
    ElMessage.error(`保存失败：${e?.message || e}`)
  } finally {
    savingLogEnabled.value = false
  }
}

function formatSize(n: number): string {
  if (n < 1024) return `${n} B`
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`
  return `${(n / 1024 / 1024).toFixed(1)} MB`
}

async function refreshLogs() {
  try {
    logFiles.value = (await TerminalService.ListLogs()) ?? []
    if (activeLogName.value && !logFiles.value.some((f) => f.name === activeLogName.value)) {
      activeLogName.value = ''
      activeLogContent.value = ''
    }
  } catch (e: any) {
    ElMessage.error(`读取日志列表失败：${e?.message || e}`)
  }
}

async function openLogViewer() {
  logViewerVisible.value = true
  try {
    defaultLogDir.value = (await TerminalService.LogDirectory()) || defaultLogDir.value
  } catch {
    /* 忽略 */
  }
  await refreshLogs()
}

async function viewLog(name: string) {
  activeLogName.value = name
  try {
    activeLogContent.value = await TerminalService.ReadLog(name)
  } catch (e: any) {
    activeLogContent.value = ''
    ElMessage.error(`读取日志失败：${e?.message || e}`)
  }
}

async function deleteLog(name: string) {
  try {
    await TerminalService.DeleteLog(name)
    await refreshLogs()
    ElMessage.success('已删除')
  } catch (e: any) {
    ElMessage.error(`删除失败：${e?.message || e}`)
  }
}

async function saveLogCfg() {
  savingLogCfg.value = true
  try {
    await settings.set('terminal.logDir', logDirVal.value.trim())
    await settings.set('terminal.logMaxMB', String(logMaxMBVal.value || 8))
    await settings.set('terminal.logKeep', String(logKeepVal.value || 5))
    ElMessage.success('已保存（对之后建立的会话生效）')
  } catch (e: any) {
    ElMessage.error(`保存失败：${e?.message || e}`)
  } finally {
    savingLogCfg.value = false
  }
}

async function saveFont() {
  savingFont.value = true
  try {
    await settings.set('terminal.fontSize', String(fontVal.value))
    ElMessage.success('已保存')
  } catch (e: any) {
    ElMessage.error(`保存失败：${e?.message || e}`)
  } finally {
    savingFont.value = false
  }
}

async function saveCloseAction() {
  savingCloseAction.value = true
  try {
    await settings.set('window.closeAction', closeActionVal.value)
    ElMessage.success(
      closeActionVal.value === 'exit' ? '已保存：关闭按钮将直接退出程序' : '已保存：关闭按钮将缩小到托盘',
    )
  } catch (e: any) {
    ElMessage.error(`保存失败：${e?.message || e}`)
  } finally {
    savingCloseAction.value = false
  }
}

async function saveWordWrap() {
  savingWordWrap.value = true
  try {
    await settings.set('editor.wordWrap', wordWrapVal.value ? '1' : '0')
    ElMessage.success('已保存（已打开的编辑器立即生效）')
  } catch (e: any) {
    ElMessage.error(`保存失败：${e?.message || e}`)
  } finally {
    savingWordWrap.value = false
  }
}

async function saveWordSep() {
  savingWordSep.value = true
  try {
    await settings.set('editor.wordSeparators', wordSepVal.value)
    ElMessage.success('已保存（已打开的编辑器立即生效）')
  } catch (e: any) {
    ElMessage.error(`保存失败：${e?.message || e}`)
  } finally {
    savingWordSep.value = false
  }
}

async function saveTreeFollow() {
  savingTreeFollow.value = true
  try {
    await settings.set('editor.treeFollow', treeFollowVal.value ? '1' : '0')
    ElMessage.success(treeFollowVal.value ? '已保存：切换标签将自动定位文件' : '已保存：切换标签不再定位文件')
  } catch (e: any) {
    ElMessage.error(`保存失败：${e?.message || e}`)
  } finally {
    savingTreeFollow.value = false
  }
}

async function saveSearchExclude() {
  savingSearchExclude.value = true
  try {
    await settings.set('search.exclude', searchExcludeVal.value.trim())
    ElMessage.success('已保存（搜索立即生效）')
  } catch (e: any) {
    ElMessage.error(`保存失败：${e?.message || e}`)
  } finally {
    savingSearchExclude.value = false
  }
}

async function saveLinkOpenMode() {
  savingLinkOpenMode.value = true
  try {
    await settings.set('editor.linkOpenMode', linkOpenModeVal.value)
    const label =
      linkOpenModeVal.value === 'browser'
        ? '系统浏览器'
        : linkOpenModeVal.value === 'window'
          ? '应用窗口'
          : '默认（弹出窗口）'
    ElMessage.success(`已保存：编辑器里 Ctrl+点击链接将用「${label}」打开`)
  } catch (e: any) {
    ElMessage.error(`保存失败：${e?.message || e}`)
  } finally {
    savingLinkOpenMode.value = false
  }
}

async function saveAutoStart(v: boolean) {
  savingAutoStart.value = true
  try {
    await SettingsService.SetAutoStart(v)
    ElMessage.success(v ? '已开启开机启动' : '已关闭开机启动')
  } catch (e: any) {
    autoStartVal.value = !v
    ElMessage.error(`设置失败：${e?.message || e}`)
  } finally {
    savingAutoStart.value = false
  }
}

async function checkUpdate() {
  checking.value = true
  try {
    await checkForUpdatesManual()
  } finally {
    checking.value = false
  }
}

async function saveSuppress(v: boolean) {
  try {
    await setUpdateSuppress(v)
    ElMessage.success(v ? '已开启不再提示更新，启动时不再自动弹出新版本提示' : '已关闭不再提示更新，启动时将恢复自动检查更新')
  } catch (e: any) {
    suppressVal.value = !v
    ElMessage.error(`保存失败：${e?.message || e}`)
  }
}

function toggleMenu(path: string, visible: boolean) {
  const next = new Set(hiddenSet.value)
  if (visible) {
    next.delete(path)
  } else {
    next.add(path)
  }
  hiddenSet.value = next
}

async function saveMenu() {
  savingMenu.value = true
  try {
    await settings.set('menu.order', menuOrder.value.join(','))
    await settings.set('menu.hidden', [...hiddenSet.value].join(','))
    ElMessage.success('已保存，菜单立即刷新')
  } catch (e: any) {
    ElMessage.error(`保存失败：${e?.message || e}`)
  } finally {
    savingMenu.value = false
  }
}
</script>

<style scoped>
.cfg-list {
  display: flex;
  flex-direction: column;
  gap: 10px;
  max-width: 720px;
}

.cfg-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 16px;
  background: var(--panel-bg);
  border: 1px solid var(--border-color);
  border-radius: 8px;
  padding: 12px 14px;
}

.cfg-info {
  min-width: 0;
}

.cfg-label {
  font-size: 13.5px;
  font-weight: 600;
}

.cfg-desc {
  font-size: 12px;
  color: var(--text-secondary);
  margin-top: 3px;
}

.cfg-ctrl {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-shrink: 0;
}

.cfg-row-col {
  flex-direction: column;
  align-items: flex-start;
}

.cfg-row-col .cfg-ctrl {
  width: 100%;
  flex-shrink: 1;
}

.cfg-unit {
  font-size: 12px;
  color: var(--text-secondary);
  flex-shrink: 0;
}

.log-viewer {
  display: flex;
  gap: 12px;
  height: 520px;
}

.log-list {
  width: 280px;
  flex-shrink: 0;
  display: flex;
  flex-direction: column;
  border: 1px solid var(--border-color);
  border-radius: 6px;
  overflow: auto;
}

.log-list-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 6px 10px;
  font-size: 12px;
  color: var(--text-secondary);
  border-bottom: 1px solid var(--border-color);
}

.log-item {
  display: flex;
  align-items: center;
  gap: 6px;
  padding: 6px 10px;
  font-size: 12px;
  cursor: pointer;
  border-bottom: 1px solid var(--border-color);
}

.log-item:hover {
  background: var(--tab-hover);
}

.log-item.active {
  background: var(--tab-hover);
  color: var(--accent);
}

.log-item-name {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.log-item-meta {
  color: var(--text-secondary);
  flex-shrink: 0;
}

.log-content {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  border: 1px solid var(--border-color);
  border-radius: 6px;
  overflow: hidden;
}

.log-path {
  padding: 6px 10px;
  font-size: 11.5px;
  color: var(--text-secondary);
  border-bottom: 1px solid var(--border-color);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.log-pre {
  flex: 1;
  margin: 0;
  padding: 10px;
  overflow: auto;
  font-size: 12px;
  line-height: 1.5;
  white-space: pre-wrap;
  word-break: break-all;
}

.log-empty {
  padding: 16px;
  font-size: 12px;
  color: var(--text-secondary);
  text-align: center;
}

.cfg-note {
  font-size: 12px;
  color: var(--text-muted);
}

.mono-inline {
  font-family: var(--term-font);
  background: var(--hover-bg);
  border-radius: 3px;
  padding: 0 3px;
}

.menu-order {
  flex-direction: column;
  align-items: stretch;
  gap: 8px;
  width: 100%;
  max-width: 440px;
}

.menu-order-list {
  display: flex;
  flex-direction: column;
  gap: 4px;
}

.menu-order-item {
  display: flex;
  align-items: center;
  gap: 6px;
  padding: 2px 8px;
  border: 1px solid var(--border-color);
  border-radius: 6px;
  background: var(--hover-bg);
}

.menu-order-item.dragging {
  opacity: 0.45;
}

.menu-order-item.drop-target {
  border-color: var(--accent);
}

.drag-handle {
  cursor: grab;
  color: var(--text-secondary);
  flex-shrink: 0;
}

.menu-order-item :deep(.el-checkbox) {
  flex: 1;
  min-width: 0;
  margin-right: 0;
}

.order-btns {
  display: inline-flex;
  flex-shrink: 0;
}

.order-btns .el-button + .el-button {
  margin-left: 0;
}

.menu-order-actions {
  display: flex;
  align-items: center;
  gap: 8px;
}
</style>