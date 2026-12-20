// Package types contains DTOs shared between the Wails backend services
// and the frontend (they are reflected into TypeScript bindings).
package types

import (
	"crypto/rand"
	"encoding/hex"
	"time"
)

// ConnectOptions describes a connection request for SSH terminal, SFTP or FTP sessions.
type ConnectOptions struct {
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Username string `json:"username"`
	Password string `json:"password"`

	// UseKey enables public-key authentication; PrivateKey holds the PEM content
	// (RSA / EC / OPENSSH). Passphrase unlocks encrypted keys.
	UseKey     bool   `json:"useKey"`
	PrivateKey string `json:"privateKey"`
	Passphrase string `json:"passphrase"`

	// KeyID references a managed key (ssh_keys table). When set with UseKey and
	// an empty PrivateKey, the backend fills PrivateKey/Passphrase before dialing.
	KeyID uint `json:"keyId"`

	// UseAgent authenticates with keys provided by the local SSH agent instead
	// of an inline private key / password.
	UseAgent bool `json:"useAgent"`
	// AgentSocket optionally overrides the local agent socket / named pipe path.
	AgentSocket string `json:"agentSocket"`
	// Certificate holds an OpenSSH user certificate (public cert content, usually
	// id_xxx-cert.pub) combined with the matching private key or agent key.
	Certificate string `json:"certificate"`

	// ForwardAgent enables SSH agent forwarding: the remote session can use the
	// local machine's SSH agent identities (SSH-only).
	ForwardAgent bool `json:"forwardAgent"`

	// JumpID references a saved connection used as a jump host (ProxyJump).
	// The backend expands it into Jump before dialing.
	JumpID uint `json:"jumpId"`

	// Jump lists SSH jump hosts, outermost first. Each hop is a full
	// ConnectOptions with its own credentials and host key verification.
	Jump []ConnectOptions `json:"jump"`

	// Optional outbound proxy for the first TCP connection (SSH only):
	// ProxyType is "" (direct), "socks5" or "http" (HTTP CONNECT).
	ProxyType string `json:"proxyType"`
	ProxyHost string `json:"proxyHost"`
	ProxyPort int    `json:"proxyPort"`
	ProxyUser string `json:"proxyUser"`
	ProxyPass string `json:"proxyPass"`

	// Terminal options (SSH only)
	Rows  int    `json:"rows"`
	Cols  int    `json:"cols"`
	Shell string `json:"shell"` // remote shell to start, e.g. "/bin/bash"; empty = login shell

	// FTP options
	TLS      bool `json:"tls"`      // explicit FTPS
	Insecure bool `json:"insecure"` // skip TLS certificate verification

	// Optional initial remote directory for SFTP/FTP sessions
	DefaultDir string `json:"defaultDir"`

	// Optional pre-assigned session id (used to reuse an existing session)
	SessionID string `json:"sessionId"`

	// RestoreCwd asks the SSH terminal to start in the last known working
	// directory of this server (tracked from OSC 7 reports / previous defaultDir).
	RestoreCwd bool `json:"restoreCwd,omitempty"`

	// InitCommand is an optional command line typed into the shell right after
	// it starts (used e.g. by "docker exec" to enter a container in a new tab).
	InitCommand string `json:"initCommand,omitempty"`
}

// FileEntry describes one file system entry (local, SFTP or FTP).
type FileEntry struct {
	Name       string    `json:"name"`
	Path       string    `json:"path"`
	Size       int64     `json:"size"`
	Mode       string    `json:"mode"`
	ModTime    time.Time `json:"modTime"`
	IsDir      bool      `json:"isDir"`
	Symlink    bool      `json:"symlink"`
	LinkTarget string    `json:"linkTarget,omitempty"`
}

// DirSizeInfo is the recursively computed size of a directory.
// Files 为 -1 表示服务端快速路径（du）未统计文件数。
type DirSizeInfo struct {
	Size  int64 `json:"size"`
	Files int64 `json:"files"`
}

// MirrorItem 是本地目录与远程目录镜像比较得到的一处文件差异。
type MirrorItem struct {
	Rel    string `json:"rel"`    // 相对路径（/ 分隔）
	Action string `json:"action"` // upload | download | delete-remote | delete-local
	Reason string `json:"reason"` // new | changed | extra
	Size   int64  `json:"size"`   // 传输方向上的源文件大小
}

// MirrorDiff 是镜像比较的完整结果。
type MirrorDiff struct {
	Items    []MirrorItem `json:"items"`
	Bytes    int64        `json:"bytes"`              // 待传输文件总大小
	Warnings []string     `json:"warnings,omitempty"` // 遍历告警（如子目录不可读已跳过）
}

// OSUser describes a system account read from /etc/passwd, used by the
// "owner" picker of the permission dialog.
type OSUser struct {
	Name  string `json:"name"`
	UID   int    `json:"uid"`
	GID   int    `json:"gid"`
	Group string `json:"group"` // 主用户组名称
}

// FileOwner describes the owner and group of a remote path.
type FileOwner struct {
	UID   int    `json:"uid"`
	GID   int    `json:"gid"`
	User  string `json:"user"`
	Group string `json:"group"`
}

// SearchResult describes one search hit: either a filename match or a
// content match (content matches also carry the line number and text).
type SearchResult struct {
	Path    string    `json:"path"`
	Name    string    `json:"name"`
	Size    int64     `json:"size"`
	ModTime time.Time `json:"modTime"`
	IsDir   bool      `json:"isDir"`
	ID      uint      `json:"id"`
	Kind    string    `json:"kind"`

	// Content search only
	LineNo int    `json:"lineNo,omitempty"`
	Line   string `json:"line,omitempty"`
}

// SearchOptions controls how search/replace matches text: case sensitivity,
// whether the pattern is a regular expression (content mode only), and glob
// patterns to exclude from the search (comma/newline separated).
type SearchOptions struct {
	CaseSensitive bool   `json:"caseSensitive"`
	UseRegex      bool   `json:"useRegex"`
	Exclude       string `json:"exclude"`
}

// ReplaceResult reports the outcome of a replace-all operation.
type ReplaceResult struct {
	Files       int `json:"files"`       // 被修改的文件数
	Occurrences int `json:"occurrences"` // 被替换的匹配总数
}

// SearchProgress 是流式搜索（SFTP）过程中推送的进度事件。Results 为本次新增的
// 命中批次，前端据此增量展示；Done 为 true 时表示搜索结束（Cancelled 表示被取消）。
type SearchProgress struct {
	SearchID  string         `json:"searchId"`
	SessionID string         `json:"sessionId"`
	Dirs      int            `json:"dirs"`
	Files     int            `json:"files"`
	Matches   int            `json:"matches"`
	Results   []SearchResult `json:"results,omitempty"`
	Done      bool           `json:"done,omitempty"`
	Cancelled bool           `json:"cancelled,omitempty"`
}

// TerminalOutput is emitted to the frontend with chunks of SSH terminal output.
type TerminalOutput struct {
	SessionID string `json:"sessionId"`
	Data      string `json:"data"`
}

// TerminalExit is emitted when an SSH terminal session ends.
type TerminalExit struct {
	SessionID string `json:"sessionId"`
	Code      int    `json:"code"`
	Error     string `json:"error,omitempty"`
	// Unexpected 为 true 表示连接异常断开（网络中断 / 保活超时等），而非用户
	// 主动退出 shell 或主动断开；前端据此决定是否自动重连。
	Unexpected bool `json:"unexpected,omitempty"`
}

// SessionLogFile describes one persisted terminal session log file.
type SessionLogFile struct {
	Name    string    `json:"name"`
	Size    int64     `json:"size"`
	ModTime time.Time `json:"modTime"`
}

// SessionClosed is emitted when a connection dies (detected by keep-alive)
// so the frontend can clear its session state.
type SessionClosed struct {
	SessionID string `json:"sessionId"`
	Type      string `json:"type"` // sftp | ftp
	Reason    string `json:"reason,omitempty"`
}

// ShellIntegrationInfo 描述当前 SSH 会话的 Shell 集成状态。
type ShellIntegrationInfo struct {
	Shell     string `json:"shell"`     // bash | zsh | fish
	RcFile    string `json:"rcFile"`    // 远端 rc 文件绝对路径
	Installed bool   `json:"installed"` // 是否已写入带标记的片段
	Snippet   string `json:"snippet"`   // 片段内容（供预览 / 复制）
}

// TransferProgress is emitted while files are uploaded/downloaded.
type TransferProgress struct {
	SessionID string `json:"sessionId"`
	Op        string `json:"op"` // upload | download
	Name      string `json:"name"`
	Done      int64  `json:"done"`
	Total     int64  `json:"total"`
}

// SessionInfo describes an active session.
type SessionInfo struct {
	SessionID string `json:"sessionId"`
	Type      string `json:"type"` // terminal | sftp | ftp
	Host      string `json:"host"`
	Port      int    `json:"port"`
	Username  string `json:"username"`
	Connected bool   `json:"connected"`
}

// ProcessInfo describes one remote process (from ps).
type ProcessInfo struct {
	PID     int     `json:"pid"`
	PPID    int     `json:"ppid"`
	User    string  `json:"user"`
	CPU     float64 `json:"cpu"`
	Mem     float64 `json:"mem"`
	RSS     int64   `json:"rss"` // KB
	Stat    string  `json:"stat"`
	Command string  `json:"command"`
}

// DiskInfo describes one mounted filesystem (bytes).
type DiskInfo struct {
	Mount      string `json:"mount"`
	Size       int64  `json:"size"`
	Used       int64  `json:"used"`
	Avail      int64  `json:"avail"`
	UsePercent int    `json:"usePercent"`
}

// ServerInfo describes basic facts about a remote server (Linux first).
type ServerInfo struct {
	Hostname    string     `json:"hostname"`
	OS          string     `json:"os"`
	Kernel      string     `json:"kernel"`
	Arch        string     `json:"arch"`
	Uptime      string     `json:"uptime"`
	CPUModel    string     `json:"cpuModel"`
	CPUCores    int        `json:"cpuCores"`
	Load1       float64    `json:"load1"`
	Load5       float64    `json:"load5"`
	Load15      float64    `json:"load15"`
	MemoryTotal int64      `json:"memoryTotal"` // bytes
	MemoryUsed  int64      `json:"memoryUsed"`  // bytes
	MemoryAvail int64      `json:"memoryAvail"` // bytes
	Disks       []DiskInfo `json:"disks"`
	Error       string     `json:"error,omitempty"` // 非 Linux 等提示
}

// NetInterface describes one remote network interface.
type NetInterface struct {
	Name      string   `json:"name"`
	State     string   `json:"state"` // up | down | unknown
	Mac       string   `json:"mac"`
	MTU       int      `json:"mtu"`
	Addresses []string `json:"addresses"`
	RxBytes   int64    `json:"rxBytes"`
	TxBytes   int64    `json:"txBytes"`
	RxPackets int64    `json:"rxPackets"`
	TxPackets int64    `json:"txPackets"`
}

// NetListener describes one listening socket on the remote host.
type NetListener struct {
	Proto   string `json:"proto"`   // tcp | tcp6 | udp | udp6
	Address string `json:"address"` // local address:port
	PID     int    `json:"pid"`
	Process string `json:"process"`
}

// NetRoute describes one routing table entry.
type NetRoute struct {
	Destination string `json:"destination"`
	Gateway     string `json:"gateway"`
	Interface   string `json:"interface"`
}

// NetworkInfo aggregates network facts about a remote server.
// 监听端口已拆分为 NetworkListeners，避免较慢的 ss/netstat 拖累快速信息。
type NetworkInfo struct {
	Interfaces []NetInterface `json:"interfaces"`
	Routes     []NetRoute     `json:"routes"`
	DNS        []string       `json:"dns"`
	Error      string         `json:"error,omitempty"` // 非 Linux 等提示
}

// IpStatus reports the remote host's IPs for the terminal status bar.
type IpStatus struct {
	IPs []string `json:"ips"` // 服务器网卡上的全部 IPv4（去重，不含回环/链路本地）
}

// Tunnel describes one active SSH tunnel on a terminal session.
type Tunnel struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"`     // local | remote | socks
	BindAddr string `json:"bindAddr"` // 监听地址：local/socks=本机，remote=远端
	Target   string `json:"target"`   // 目标：local=远端目标，remote=本机目标，socks=空
	Status   string `json:"status"`   // running | stopped | error
	Error    string `json:"error,omitempty"`
}

// SystemForward describes one system-level (firewall NAT) port forwarding rule
// on the remote host. 与会话转发（ssh -L/-R/-D）不同，这类规则由远端服务器的
// 防火墙持久化，SSH 会话断开后依然生效。
type SystemForward struct {
	ID        string `json:"id"`                  // 规则标识（本应用创建=spark-fwd-xxx，其余为 sys-哈希）
	Proto     string `json:"proto"`               // tcp | udp
	SrcPort   int    `json:"srcPort"`             // 服务器对外监听端口
	DestIP    string `json:"destIp"`              // 转发目标地址（IPv4）
	DestPort  int    `json:"destPort"`            // 转发目标端口
	Note      string `json:"note,omitempty"`      // 备注（记录在本应用的远端清单里）
	Backend   string `json:"backend"`             // firewalld | iptables | nftables
	Zone      string `json:"zone,omitempty"`      // firewalld 区域
	Managed   bool   `json:"managed"`             // 由本应用创建（可整体撤销）
	CreatedAt string `json:"createdAt,omitempty"` // 创建时间（本应用创建的规则）
	Raw       string `json:"raw,omitempty"`       // 原始规则文本，便于核对
}

// SystemForwardStatus is the remote firewall state shown in the 系统转发 panel.
type SystemForwardStatus struct {
	Backend     string          `json:"backend"`     // firewalld | iptables | nftables | none
	BackendName string          `json:"backendName"` // 展示用名称
	Available   bool            `json:"available"`   // 后端可用且具备权限
	Privilege   string          `json:"privilege"`   // root | sudo | none
	IPForward   bool            `json:"ipForward"`   // net.ipv4.ip_forward
	Persist     string          `json:"persist"`     // 持久化方式说明
	Zone        string          `json:"zone,omitempty"`
	Managed     int             `json:"managed"` // 本应用创建的规则数
	Total       int             `json:"total"`   // 全部转发规则数
	Rules       []SystemForward `json:"rules"`
	Message     string          `json:"message,omitempty"` // 不可用原因 / 提示
}

// SystemForwardRequest is the payload for creating one system forwarding rule.
type SystemForwardRequest struct {
	Proto    string `json:"proto"`    // tcp | udp
	SrcPort  int    `json:"srcPort"`  // 服务器对外端口
	DestIP   string `json:"destIp"`   // 目标 IPv4
	DestPort int    `json:"destPort"` // 目标端口
	Note     string `json:"note,omitempty"`
	Zone     string `json:"zone,omitempty"` // 仅 firewalld：区域，留空=默认区域
}

// AIConfig holds the user's AI provider settings. The API key is never
// returned to the frontend; HasKey reports whether a key is stored.
type AIConfig struct {
	BaseURL      string  `json:"baseUrl"`
	Model        string  `json:"model"`
	Temperature  float64 `json:"temperature"`
	MaxTokens    int     `json:"maxTokens"`
	SystemPrompt string  `json:"systemPrompt"`
	HasKey       bool    `json:"hasKey"`
}

// AIProviderInfo is one saved AI endpoint shown in the settings list. The key
// itself is never exposed; HasKey reports whether one is stored.
type AIProviderInfo struct {
	ID           uint    `json:"id"`
	Name         string  `json:"name"`
	BaseURL      string  `json:"baseUrl"`
	Model        string  `json:"model"`
	Temperature  float64 `json:"temperature"`
	MaxTokens    int     `json:"maxTokens"`
	SystemPrompt string  `json:"systemPrompt"`
	HasKey       bool    `json:"hasKey"`
	Active       bool    `json:"active"`
}

// ChatMessage is one turn in a chat conversation.
type ChatMessage struct {
	Role    string `json:"role"` // system | user | assistant
	Content string `json:"content"`
}

// AIChatDelta is emitted for each streamed chunk of a chat completion.
type AIChatDelta struct {
	RequestID string `json:"requestId"`
	Delta     string `json:"delta"`
	Done      bool   `json:"done"`
	Error     string `json:"error,omitempty"`
}

// AgentReply is a streamed AI text bubble in the terminal agent chat.
type AgentReply struct {
	SessionID string `json:"sessionId"`
	Content   string `json:"content"` // 增量文本（Done 时为空）
	Done      bool   `json:"done"`
	Error     string `json:"error,omitempty"`
}

// AgentStep reports the agent's lifecycle progress (proposed command,
// execution started, rejected, or informational messages).
type AgentStep struct {
	SessionID     string `json:"sessionId"`
	Step          int    `json:"step"`
	Status        string `json:"status"` // thinking | propose | running | rejected | blocked | info
	Command       string `json:"command,omitempty"`
	Reason        string `json:"reason,omitempty"`
	NeedsApproval bool   `json:"needsApproval"`
	Why           string `json:"why,omitempty"`
}

// AgentAsk asks the frontend to approve (or reject/edit) a proposed command.
type AgentAsk struct {
	SessionID string `json:"sessionId"`
	Step      int    `json:"step"`
	Command   string `json:"command"`
	Reason    string `json:"reason"`
	Why       string `json:"why"`
}

// AgentOutput reports the result of an executed command.
type AgentOutput struct {
	SessionID string `json:"sessionId"`
	Step      int    `json:"step"`
	Command   string `json:"command"`
	Output    string `json:"output"`
	ExitCode  int    `json:"exitCode"`
}

// AgentDone reports the agent turn completion.
type AgentDone struct {
	SessionID string      `json:"sessionId"`
	Summary   string      `json:"summary,omitempty"`
	Error     string      `json:"error,omitempty"`
	Usage     *TokenUsage `json:"usage,omitempty"`
}

// AgentConversationInfo is one persisted AI conversation of a server.
// Transcript carries the UI entries (JSON) only when a specific conversation
// is selected, to keep the list payload lean.
type AgentConversationInfo struct {
	ID         uint      `json:"id"`
	Title      string    `json:"title"`
	ServerKey  string    `json:"serverKey"`
	Transcript string    `json:"transcript,omitempty"`
	UpdatedAt  time.Time `json:"updatedAt"`
}

// FormFile represents a single file in a multipart upload.
type FormFile struct {
	FieldName string `json:"fieldName"`
	FileName  string `json:"fileName"`
	FilePath  string `json:"filePath"` // absolute path on disk
}

// RestRequest describes an HTTP request issued from the REST client tab.
type RestRequest struct {
	Method    string            `json:"method"` // GET | POST | PUT | DELETE | PATCH | HEAD | OPTIONS
	URL       string            `json:"url"`
	Headers   map[string]string `json:"headers"`
	Body      string            `json:"body"`
	Timeout   int               `json:"timeout"`             // seconds, 0 = default 30s
	FormFiles []FormFile        `json:"formFiles,omitempty"` // multipart files
	FormData  map[string]string `json:"formData,omitempty"`  // multipart form fields
	Insecure  bool              `json:"insecure,omitempty"`  // skip TLS certificate verification
}

// RestResponse is the result of a REST client request, returned synchronously.
type RestResponse struct {
	Status     int               `json:"status"`
	StatusText string            `json:"statusText"`
	Headers    map[string]string `json:"headers"`
	Body       string            `json:"body"`
	Duration   int64             `json:"duration"` // milliseconds
	Error      string            `json:"error,omitempty"`
	Streaming  bool              `json:"streaming,omitempty"` // SSE/chunked
	StreamID   string            `json:"streamId,omitempty"`  // polling key
}

// StreamChunk is returned by ReadStreamChunks for SSE polling.
type StreamChunk struct {
	Data  string `json:"data"`
	Done  bool   `json:"done"`
	Error string `json:"error,omitempty"`
}

// WSConnectRequest is the input for WebSocket client connect.
type WSConnectRequest struct {
	URL      string            `json:"url"`
	Headers  map[string]string `json:"headers"`
	Insecure bool              `json:"insecure,omitempty"` // skip TLS certificate verification
}

// WSConnectResult is the result of WSConnect.
type WSConnectResult struct {
	ConnID  string            `json:"connId"`
	Headers map[string]string `json:"headers,omitempty"`
	Error   string            `json:"error,omitempty"`
}

// WSMessage represents a single WebSocket message in the log.
type WSMessage struct {
	Type string `json:"type"` // "text" | "binary" | "error" | "close"
	Data string `json:"data"`
	Time int64  `json:"time"` // unix millis
	Sent bool   `json:"sent"` // true = we sent, false = received
}

// WSReadResult is returned by WSReadMessages (polling model).
type WSReadResult struct {
	Messages []WSMessage `json:"messages"`
}

// KV 表示一个键值对（Headers / Query Params / 公共请求头等）。
type KV struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// FormKV 表示一个带启用状态的键值对（form-fields / urlencoded-fields）。
type FormKV struct {
	Key     string `json:"key"`
	Value   string `json:"value"`
	Enabled bool   `json:"enabled"`
}

// FormFileItem 表示一个表单文件上传项。
type FormFileItem struct {
	FieldName string `json:"fieldName"`
	FileName  string `json:"fileName"`
	FilePath  string `json:"filePath"`
}

// RestNode is a node in the REST tree returned to the frontend.
// Folders and requests are mixed; the frontend distinguishes them by Type.
type RestNode struct {
	ID            uint   `json:"id"`
	ParentID      uint   `json:"parentId"`
	Name          string `json:"name"`
	Type          string `json:"type"` // "folder" | "request"
	Method        string `json:"method,omitempty"`
	URL           string `json:"url,omitempty"`
	BaseURL       string `json:"baseUrl,omitempty"`
	ActiveBaseURL string `json:"activeBaseUrl,omitempty"` // 文件夹当前激活的基础链接（仅在 type=folder 时有效）
	CommonHeaders string `json:"commonHeaders,omitempty"` // JSON: 文件夹的公共请求头（仅在 type=folder 时有效）
	Leaf          bool   `json:"leaf"`
	Sort          int    `json:"sort"`
}

// RestItem is the full content of a saved REST request returned to the frontend
// for editing / sending.
type RestItem struct {
	ID                  uint           `json:"id"`
	FolderID            uint           `json:"folderId"`
	Name                string         `json:"name"`
	Method              string         `json:"method"`
	URL                 string         `json:"url"`
	BaseURL             string         `json:"baseUrl"`             // 该请求专属的基础链接（为空则继承上级）
	EffectiveBaseURL    string         `json:"effectiveBaseUrl"`    // 最终生效的基础链接（遍历文件夹层级取最近的非空值）
	FolderCommonHeaders []KV           `json:"folderCommonHeaders"` // 文件夹层级合并的公共请求头
	Headers             []KV           `json:"headers"`
	Params              []KV           `json:"params"`
	Body                string         `json:"body"`             // JSON body
	RawBody             string         `json:"rawBody"`          // raw text body
	FormFields          []FormKV       `json:"formFields"`       // form-data fields
	UrlencodedFields    []FormKV       `json:"urlencodedFields"` // urlencoded fields
	FormFiles           []FormFileItem `json:"formFiles"`        // form-data file uploads
	BinaryFilePath      string         `json:"binaryFilePath"`   // binary file path
}

// RestFolderEnvItem is a named base URL entry for a folder.
type RestFolderEnvItem struct {
	ID       uint   `json:"id"`
	FolderID uint   `json:"folderId"`
	Name     string `json:"name"`
	BaseURL  string `json:"baseUrl"`
	IsActive bool   `json:"isActive"`
	Sort     int    `json:"sort"`
}

// RestSaveFolderEnv is used to save/update a folder environment entry.
type RestSaveFolderEnv struct {
	ID       uint   `json:"id"`
	FolderID uint   `json:"folderId"`
	Name     string `json:"name"`
	BaseURL  string `json:"baseUrl"`
	IsActive bool   `json:"isActive"`
}

// RestSaveRequest is used to save/update a request from the frontend.
type RestSaveRequest struct {
	ID               uint           `json:"id"`
	FolderID         uint           `json:"folderId"`
	Name             string         `json:"name"`
	Method           string         `json:"method"`
	URL              string         `json:"url"`
	BaseURL          string         `json:"baseUrl"`
	Headers          []KV           `json:"headers"`
	Params           []KV           `json:"params"`
	Body             string         `json:"body"`
	RawBody          string         `json:"rawBody"`
	FormFields       []FormKV       `json:"formFields"`
	UrlencodedFields []FormKV       `json:"urlencodedFields"`
	FormFiles        []FormFileItem `json:"formFiles"`
	BinaryFilePath   string         `json:"binaryFilePath"`
}

// StressTestRequest is the input for the stress-test runner.
type StressTestRequest struct {
	Method      string            `json:"method"`
	URL         string            `json:"url"`
	Headers     map[string]string `json:"headers"`
	Body        string            `json:"body"`
	Timeout     int               `json:"timeout"`            // seconds per request
	Concurrency int               `json:"concurrency"`        // concurrent goroutines
	Total       int               `json:"total"`              // total requests to send
	Insecure    bool              `json:"insecure,omitempty"` // skip TLS certificate verification
}

// StressTestLatency holds statistical latency values (in milliseconds).
type StressTestLatency struct {
	Min int64 `json:"min"`
	Max int64 `json:"max"`
	Avg int64 `json:"avg"`
	P50 int64 `json:"p50"`
	P95 int64 `json:"p95"`
	P99 int64 `json:"p99"`
}

// StressTestResult is the summary returned from a stress-test run.
type StressTestResult struct {
	Total    int64             `json:"total"`
	Success  int64             `json:"success"`
	Failure  int64             `json:"failure"`
	Duration int64             `json:"duration"` // wall-clock ms
	QPS      float64           `json:"qps"`
	Latency  StressTestLatency `json:"latency"`
	Statuses map[string]int64  `json:"statuses"`           // e.g. {"200": 150, "500": 2}
	Canceled bool              `json:"canceled,omitempty"` // 用户主动停止
	Error    string            `json:"error,omitempty"`    // 参数错误等
}

// BatchExecResult is the per-server outcome of a batch command run.
type BatchExecResult struct {
	ConnID   uint   `json:"connId"`
	Name     string `json:"name"`
	Host     string `json:"host"`
	Output   string `json:"output"`
	Error    string `json:"error"`
	ExitCode int    `json:"exitCode"`
	Duration int64  `json:"duration"` // milliseconds
}

// TokenUsage 是一次模型请求的 token 用量统计。
type TokenUsage struct {
	PromptTokens     int `json:"promptTokens"`
	CompletionTokens int `json:"completionTokens"`
	TotalTokens      int `json:"totalTokens"`
}

// AgentReasoning 是推理模型在一步中输出的思考过程（前端折叠展示）。
type AgentReasoning struct {
	SessionID  string `json:"sessionId"`
	Step       int    `json:"step"`
	Text       string `json:"text"`
	DurationMs int64  `json:"durationMs,omitempty"`
}

// AgentContextInfo 是「引用上下文」一键附加所需的终端信息。
type AgentContextInfo struct {
	Cwd          string `json:"cwd"`
	RecentOutput string `json:"recentOutput"`
}

// SystemdUnit 描述 systemd 的一个服务单元（运维面板使用）。
type SystemdUnit struct {
	Unit        string `json:"unit"`
	Load        string `json:"load"`
	Active      string `json:"active"`
	Sub         string `json:"sub"`
	Description string `json:"description"`
}

// DockerContainer 描述 Docker 的一个容器（运维面板使用）。
type DockerContainer struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Image   string `json:"image"`
	State   string `json:"state"`
	Status  string `json:"status"`
	Ports   string `json:"ports"`
	Created string `json:"created"`
}

// CronJob describes one entry in the current user's crontab.
// LineNo is the 1-based line number in the raw crontab, used as its stable ID.
type CronJob struct {
	LineNo   int    `json:"lineNo"`
	Schedule string `json:"schedule"`
	Command  string `json:"command"`
	Enabled  bool   `json:"enabled"`
}

// NewID returns a random hexadecimal session id.
func NewID() string {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		return hex.EncodeToString([]byte(time.Now().Format("20060102150405.000000000")))
	}
	return hex.EncodeToString(b)
}
