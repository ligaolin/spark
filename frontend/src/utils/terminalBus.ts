// 终端输出 / 退出事件的集中分发中心。
//
// 以前每个 TerminalPane / LocalTerminalPane 各自监听全局的 terminal:output
// 事件再按 sessionId 过滤：N 个标签就有 N 个全局回调、每个事件都要遍历所有
// 标签比对一遍。这里只绑定一次全局事件，按 sessionId 用 Map 直接定位到对应
// 终端；同时支持「尚未拿到 sessionId」阶段的兜底订阅（本地终端创建期间）。
import { Events } from '@wailsio/runtime'
import { EVENTS } from './wails'

type DataCb = (data: string) => void
type ExitCb = (code: number, error: string | undefined, unexpected: boolean) => void
type OrphanDataCb = (sessionId: string, data: string) => void
type OrphanExitCb = (sessionId: string, code: number, error: string | undefined, unexpected: boolean) => void

export interface TerminalHub {
  onData(sessionId: string, cb: DataCb): () => void
  onExit(sessionId: string, cb: ExitCb): () => void
  // 没有任何按 sessionId 注册的监听时，事件交给兜底回调（本地终端创建中）
  onOrphan(cb: OrphanDataCb, exitCb: OrphanExitCb): () => void
}

function createHub(outputEvent: string, exitEvent: string): TerminalHub {
  const dataMap = new Map<string, Set<DataCb>>()
  const exitMap = new Map<string, Set<ExitCb>>()
  const orphans = new Set<OrphanDataCb>()
  const orphanExits = new Set<OrphanExitCb>()
  let bound = false

  function bind() {
    if (bound) return
    bound = true
    Events.On(outputEvent, (evt: any) => {
      const out = evt?.data
      if (!out || !out.sessionId) return
      const set = dataMap.get(out.sessionId)
      if (set && set.size > 0) {
        for (const cb of set) cb(out.data)
      } else if (orphans.size > 0) {
        for (const cb of orphans) cb(out.sessionId, out.data)
      }
    })
    Events.On(exitEvent, (evt: any) => {
      const ex = evt?.data
      if (!ex || !ex.sessionId) return
      const set = exitMap.get(ex.sessionId)
      if (set && set.size > 0) {
        for (const cb of set) cb(ex.code, ex.error, !!ex.unexpected)
      } else if (orphanExits.size > 0) {
        for (const cb of orphanExits) cb(ex.sessionId, ex.code, ex.error, !!ex.unexpected)
      }
    })
  }

  return {
    onData(sessionId, cb) {
      bind()
      let set = dataMap.get(sessionId)
      if (!set) {
        set = new Set()
        dataMap.set(sessionId, set)
      }
      set.add(cb)
      return () => {
        const cur = dataMap.get(sessionId)
        if (!cur) return
        cur.delete(cb)
        if (cur.size === 0) dataMap.delete(sessionId)
      }
    },
    onExit(sessionId, cb) {
      bind()
      let set = exitMap.get(sessionId)
      if (!set) {
        set = new Set()
        exitMap.set(sessionId, set)
      }
      set.add(cb)
      return () => {
        const cur = exitMap.get(sessionId)
        if (!cur) return
        cur.delete(cb)
        if (cur.size === 0) exitMap.delete(sessionId)
      }
    },
    onOrphan(cb, exitCb) {
      bind()
      orphans.add(cb)
      orphanExits.add(exitCb)
      return () => {
        orphans.delete(cb)
        orphanExits.delete(exitCb)
      }
    },
  }
}

// SSH 终端（TerminalService）
export const terminalHub = createHub(EVENTS.terminalOutput, EVENTS.terminalExit)

// 本地终端（LocalTerminalService）
export const localTerminalHub = createHub(
  EVENTS.localTerminalOutput,
  EVENTS.localTerminalExit,
)
