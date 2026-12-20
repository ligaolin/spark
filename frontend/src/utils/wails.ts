// Wails 绑定集中出口：前端所有对 Go 服务的调用都从这里导入。
// 绑定由 `wails3 generate bindings -ts -i` 生成（TS 接口版），勿手改。
import { AgentService } from '../../bindings/spark/app/service/agent'
import { AIService } from '../../bindings/spark/app/service/ai'
import { TerminalService } from '../../bindings/spark/app/service/terminal'
import { SFTPFileService } from '../../bindings/spark/app/service/sftp'
import { FTPFileService } from '../../bindings/spark/app/service/ftp'
import { ConnService } from '../../bindings/spark/app/service/connections'
import { BatchService } from '../../bindings/spark/app/service/batchexec'
import { CustomCommandService } from '../../bindings/spark/app/service/customcmd'
import { DocumentService } from '../../bindings/spark/app/service/documents'
import { FavoriteService } from '../../bindings/spark/app/service/favorites'
import { SettingsService } from '../../bindings/spark/app/service/settings'
import { SiteService } from '../../bindings/spark/app/service/sites'
import { DatabaseService } from '../../bindings/spark/app/service/databases'
import { LocalService } from '../../bindings/spark/app/service/local'
import { LocalTerminalService } from '../../bindings/spark/app/service/localterminal'
import { HostKeyService } from '../../bindings/spark/app/service/hostkeys'
import { SshConfigService } from '../../bindings/spark/app/service/sshconfig'
import { SSHKeyService } from '../../bindings/spark/app/service/sshkeys'
import { UpdateService } from '../../bindings/spark/app/service/update'
import { ShellMenuService } from '../../bindings/spark/app/service/shellmenu'
import { TrayService } from '../../bindings/spark/app/service/tray'
import { RestService } from '../../bindings/spark/app/service/rest'
import type { LaunchRequest } from '../../bindings/spark/app/service/shellmenu/models'
import type { ShellOption } from '../../bindings/spark/app/service/localterminal/models'

import type {
  AgentReply,
  AgentStep,
  AgentAsk,
  AgentOutput,
  AgentDone,
  AgentContextInfo,
  TokenUsage,
  AgentConversationInfo,
  AIConfig,
  AIProviderInfo,
  ChatMessage,
  AIChatDelta,
  ConnectOptions,
  ServerInfo,
  ProcessInfo,
  SessionClosed,
  NetworkInfo,
  NetInterface,
  NetListener,
  NetRoute,
  Tunnel,
  SystemForward,
  SystemForwardStatus,
  SystemForwardRequest,
  RestRequest,
  RestResponse,
  OSUser,
  FileOwner,
  BatchExecResult,
  MirrorItem,
  MirrorDiff,
  SystemdUnit,
  DockerContainer,
  CronJob,
  ShellIntegrationInfo,
} from '../../bindings/spark/app/service/types/models'
import type {
  SavedConnection,
  CustomCommand,
  Favorite,
  ConnectionGroup,
  DocNode,
  Site,
  SiteLink,
  SiteAccount,
  SiteFolder,
  SSHKey,
} from '../../bindings/spark/app/model/models'
import type { HostKeyInfo, HostKeyStatus } from '../../bindings/spark/app/service/hostkeys/models'
import type { DatabaseConfig } from '../../bindings/spark/app/service/databases/models'
import type { TunnelInfo } from '../../bindings/spark/app/service/sites/models'
import type { SshHost, ImportResult } from '../../bindings/spark/app/service/sshconfig/models'
import type { DedupResult } from '../../bindings/spark/app/service/connections/models'

export {
  AgentService,
  AIService,
  TerminalService,
  SFTPFileService,
  FTPFileService,
  ConnService,
  BatchService,
  CustomCommandService,
  DocumentService,
  FavoriteService,
  SettingsService,
  SiteService,
  DatabaseService,
  LocalService,
  LocalTerminalService,
  HostKeyService,
  SshConfigService,
  SSHKeyService,
  UpdateService,
  ShellMenuService,
  TrayService,
  RestService,
}
export type {
  AgentReply,
  AgentStep,
  AgentAsk,
  AgentOutput,
  AgentDone,
  AgentContextInfo,
  TokenUsage,
  AgentConversationInfo,
  AIConfig,
  AIProviderInfo,
  ChatMessage,
  AIChatDelta,
  ConnectOptions,
  SavedConnection,
  CustomCommand,
  Favorite,
  ConnectionGroup,
  DocNode,
  Site,
  SiteLink,
  SiteAccount,
  SiteFolder,
  SSHKey,
  HostKeyInfo,
  HostKeyStatus,
  ServerInfo,
  ProcessInfo,
  SessionClosed,
  NetworkInfo,
  NetInterface,
  NetListener,
  NetRoute,
  Tunnel,
  SystemForward,
  SystemForwardStatus,
  SystemForwardRequest,
  DatabaseConfig,
  SshHost,
  ImportResult,
  DedupResult,
  TunnelInfo,
  LaunchRequest,
  ShellOption,
  RestRequest,
  RestResponse,
  OSUser,
  FileOwner,
  BatchExecResult,
  MirrorItem,
  MirrorDiff,
  SystemdUnit,
  DockerContainer,
  CronJob,
  ShellIntegrationInfo,
}

// 绑定模型为接口且字段全必填，这里提供带默认值的工厂函数便于构造。
export function makeConnectOptions(partial: Partial<ConnectOptions> = {}): ConnectOptions {
  return {
    host: '',
    port: 22,
    username: '',
    password: '',
    useKey: false,
    privateKey: '',
    passphrase: '',
    keyId: 0,
    useAgent: false,
    agentSocket: '',
    certificate: '',
    forwardAgent: false,
    jumpId: 0,
    jump: [],
    proxyType: '',
    proxyHost: '',
    proxyPort: 0,
    proxyUser: '',
    proxyPass: '',
    rows: 24,
    cols: 80,
    shell: '',
    tls: false,
    insecure: false,
    defaultDir: '',
    sessionId: '',
    ...partial,
  }
}

export function makeSavedConnection(partial: Partial<SavedConnection> = {}): SavedConnection {
  return {
    id: 0,
    name: '',
    group: '',
    type: 'ssh',
    host: '',
    port: 22,
    username: '',
    password: '',
    useKey: false,
    privateKey: '',
    passphrase: '',
    keyId: 0,
    useAgent: false,
    agentSocket: '',
    certificate: '',
    forwardAgent: false,
    jumpId: 0,
    proxyType: '',
    proxyHost: '',
    proxyPort: 0,
    proxyUser: '',
    proxyPass: '',
    defaultDir: '',
    tls: false,
    createdAt: '',
    updatedAt: '',
    ...partial,
  }
}

export function makeCustomCommand(partial: Partial<CustomCommand> = {}): CustomCommand {
  return {
    id: 0,
    name: '',
    command: '',
    createdAt: '',
    updatedAt: '',
    ...partial,
  }
}

export function makeFavorite(partial: Partial<Favorite> = {}): Favorite {
  return {
    id: 0,
    kind: 'remote',
    connectionId: 0,
    path: '',
    createdAt: '',
    updatedAt: '',
    ...partial,
  }
}

export function makeDatabaseConfig(partial: Partial<DatabaseConfig> = {}): DatabaseConfig {
  return {
    dialect: 'sqlite',
    host: '',
    port: 0,
    username: '',
    password: '',
    database: '',
    params: '',
    syncKey: '',
    ...partial,
  }
}

export function makeAIConfig(partial: Partial<AIConfig> = {}): AIConfig {
  return {
    baseUrl: 'https://api.openai.com/v1',
    model: 'gpt-4o-mini',
    temperature: 0.7,
    maxTokens: 2048,
    systemPrompt: '你是一个乐于助人的助手。',
    hasKey: false,
    ...partial,
  }
}

export function makeChatMessage(role: string, content: string): ChatMessage {
  return { role, content }
}

// 后端事件名
// AgentReasoning 是推理模型单步思考过程事件（后端通过事件推送，不在绑定类型里）
export interface AgentReasoning {
  sessionId: string
  step: number
  text: string
  durationMs?: number
}

export const EVENTS = {
  aiDelta: 'ai:delta',
  agentReply: 'agent:reply',
  agentStep: 'agent:step',
  agentAsk: 'agent:ask',
  agentOutput: 'agent:output',
  agentReasoning: 'agent:reasoning',
  agentDone: 'agent:done',
  terminalOutput: 'terminal:output',
  terminalExit: 'terminal:exit',
  localTerminalOutput: 'localTerminal:output',
  localTerminalExit: 'localTerminal:exit',
  transferProgress: 'transfer:progress',
  sftpSearch: 'sftp:search',
  sessionClosed: 'session:closed',
  restWsMessage: 'rest:ws:message',
} as const