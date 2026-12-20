// Package rest provides a built-in HTTP client (like curl or Postman) that
// executes requests through the Go backend, bypassing browser CORS restrictions.
// It also manages a persisted request tree (multi-level folders) and named
// environments (base URL + common headers).
package rest

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"spark/app/model"
	"spark/app/service/db"
	"spark/app/service/secure"
	"spark/app/service/types"

	"github.com/coder/websocket"
	"github.com/wailsapp/wails/v3/pkg/application"
	"gorm.io/gorm"
)

// RestService exposes an HTTP request proxy and REST request management to the frontend.
type RestService struct {
	stressMu     sync.Mutex
	stressCancel context.CancelFunc
}

// ServiceName implements application.ServiceName.
func (s *RestService) ServiceName() string { return "RestService" }

// ---------------------------------------------------------------------------
// Shared HTTP clients (connection pooling)
// ---------------------------------------------------------------------------

func restCheckRedirect(_ *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return fmt.Errorf("重定向次数过多")
	}
	return nil
}

func newRestTransport(insecure bool) *http.Transport {
	t := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          100,
		MaxIdleConnsPerHost:   10,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
	if insecure {
		t.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	}
	return t
}

// 复用底层连接池：每次请求新建 Transport 会让 TCP/TLS 连接无法复用，
// 高频调用会堆积大量 TIME_WAIT 和文件句柄。证书校验与跳过校验分开用
// 两个客户端，避免 InsecureSkipVerify 相互影响。超时交给每次请求的
// context 控制（流式响应需要保持连接，不能设 Client.Timeout）。
var (
	restClientSecure   = &http.Client{Transport: newRestTransport(false), CheckRedirect: restCheckRedirect}
	restClientInsecure = &http.Client{Transport: newRestTransport(true), CheckRedirect: restCheckRedirect}
)

func restClientFor(insecure bool) *http.Client {
	if insecure {
		return restClientInsecure
	}
	return restClientSecure
}

// ---------------------------------------------------------------------------
// HTTP send
// ---------------------------------------------------------------------------

// Send makes an HTTP request and returns the response synchronously.
func (s *RestService) Send(req types.RestRequest) types.RestResponse {
	start := time.Now()

	method := strings.ToUpper(strings.TrimSpace(req.Method))
	if method == "" {
		method = "GET"
	}
	url := strings.TrimSpace(req.URL)
	if url == "" {
		return types.RestResponse{
			Duration: time.Since(start).Milliseconds(),
			Error:    "URL 不能为空",
		}
	}

	timeout := req.Timeout
	if timeout <= 0 {
		timeout = 30
	}

	client := restClientFor(req.Insecure)

	// 每次请求用 context 控制取消，共享客户端本身不设 Timeout。
	// 超时只覆盖“等待响应头”阶段：拿到响应头后如果判定为流式响应，
	// 需要一直读到流自然结束，不能被总时长掐断；非流式响应则继续用
	// 剩余的超时控制响应体读取。
	ctx, cancel := context.WithCancel(context.Background())
	timer := time.AfterFunc(time.Duration(timeout)*time.Second, cancel)
	ctxHandedOff := false
	timerStopped := false
	defer func() {
		if !ctxHandedOff {
			cancel()
		}
		if !timerStopped {
			timer.Stop()
		}
	}()

	var bodyReader io.Reader
	var pipeReader *io.PipeReader
	var contentType string

	if len(req.FormFiles) > 0 {
		pr, pw := io.Pipe()
		writer := multipart.NewWriter(pw)

		go func() {
			defer pw.Close()
			defer writer.Close()
			for k, v := range req.FormData {
				if err := writer.WriteField(k, v); err != nil {
					pw.CloseWithError(err)
					return
				}
			}
			for _, f := range req.FormFiles {
				part, err := writer.CreateFormFile(f.FieldName, f.FileName)
				if err != nil {
					pw.CloseWithError(err)
					return
				}
				file, err := os.Open(f.FilePath)
				if err != nil {
					pw.CloseWithError(err)
					return
				}
				if _, err := io.Copy(part, file); err != nil {
					file.Close()
					pw.CloseWithError(err)
					return
				}
				file.Close()
			}
		}()
		pipeReader = pr
		bodyReader = pr
		contentType = writer.FormDataContentType()
	} else if req.Body != "" {
		bodyReader = bytes.NewReader([]byte(req.Body))
	}

	httpReq, err := http.NewRequestWithContext(ctx, method, url, bodyReader)
	if err != nil {
		if pipeReader != nil {
			_ = pipeReader.CloseWithError(err)
		}
		return types.RestResponse{
			Duration: time.Since(start).Milliseconds(),
			Error:    fmt.Sprintf("构造请求失败: %v", err),
		}
	}

	for k, v := range req.Headers {
		// Go 的 net/http 会忽略 Header 里的 Host，必须写 Request.Host 才生效
		if strings.EqualFold(strings.TrimSpace(k), "Host") {
			httpReq.Host = strings.TrimSpace(v)
			continue
		}
		httpReq.Header.Set(k, v)
	}
	if contentType != "" {
		httpReq.Header.Set("Content-Type", contentType)
	}
	if httpReq.Header.Get("User-Agent") == "" {
		httpReq.Header.Set("User-Agent", "Spark/1.0")
	}

	resp, err := client.Do(httpReq)
	if err != nil {
		if pipeReader != nil {
			_ = pipeReader.CloseWithError(err)
		}
		return types.RestResponse{
			Duration: time.Since(start).Milliseconds(),
			Error:    fmt.Sprintf("请求失败: %v", err),
		}
	}

	// 检测是否为流式响应：只认 Content-Type 明确声明的流式类型。
	// chunked 只是 HTTP/1.1 的传输分帧方式，Nginx 后面的普通 JSON/文本接口
	// 也普遍是 chunked，按它判定会把正常的一次性响应误当成流式。
	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	isStreaming := strings.Contains(ct, "text/event-stream") ||
		strings.Contains(ct, "application/x-ndjson") ||
		strings.Contains(ct, "application/json-seq") ||
		strings.Contains(ct, "multipart/x-mixed-replace")

	headers := make(map[string]string, len(resp.Header))
	for k := range resp.Header {
		headers[k] = resp.Header.Get(k)
	}

	if isStreaming {
		// 流式响应不设整体超时：停掉等待响应头的计时器，把取消权移交给
		// 流读取协程，读完/断开时再释放请求 context。
		timer.Stop()
		timerStopped = true
		ctxHandedOff = true
		streamID := startStream(resp.Body, cancel)
		return types.RestResponse{
			Status:     resp.StatusCode,
			StatusText: http.StatusText(resp.StatusCode),
			Headers:    headers,
			Duration:   time.Since(start).Milliseconds(),
			Streaming:  true,
			StreamID:   streamID,
		}
	}

	const maxResponseBody = 10 << 20
	bodyBytes, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBody+1))
	resp.Body.Close()
	if err != nil {
		return types.RestResponse{
			Status:     resp.StatusCode,
			StatusText: http.StatusText(resp.StatusCode),
			Duration:   time.Since(start).Milliseconds(),
			Error:      fmt.Sprintf("读取响应体失败: %v", err),
		}
	}
	truncated := len(bodyBytes) > maxResponseBody
	if truncated {
		bodyBytes = bodyBytes[:maxResponseBody]
	}
	body := string(bodyBytes)
	if truncated {
		body += "\n\n…（响应体超过 10MB，已截断）"
	}

	return types.RestResponse{
		Status:     resp.StatusCode,
		StatusText: http.StatusText(resp.StatusCode),
		Headers:    headers,
		Body:       body,
		Duration:   time.Since(start).Milliseconds(),
	}
}

// ---------------------------------------------------------------------------
// Streaming helpers (SSE / event-stream)
// ---------------------------------------------------------------------------

var (
	streams   = map[string]*streamState{}
	streamsMu sync.Mutex
)

const maxStreamBuffer = 8 << 20 // 8MB

var errStreamTruncated = errors.New("流式响应超过 8MB 缓冲上限，已截断")

type streamState struct {
	body   io.ReadCloser
	buffer strings.Builder
	mu     sync.Mutex
	done   bool
	err    error
}

func startStream(body io.ReadCloser, cancel context.CancelFunc) string {
	id := fmt.Sprintf("stream_%d", time.Now().UnixNano())
	st := &streamState{body: body}
	streamsMu.Lock()
	streams[id] = st
	streamsMu.Unlock()

	go func() {
		defer func() {
			st.mu.Lock()
			st.done = true
			st.mu.Unlock()
			body.Close()
			if cancel != nil {
				cancel()
			}
			time.AfterFunc(30*time.Second, func() {
				streamsMu.Lock()
				delete(streams, id)
				streamsMu.Unlock()
			})
		}()

		// 使用固定缓冲区读取，而非按行扫描，确保对各种流式响应（SSE、NDJSON、
		// chunked JSON 等）都能及时将数据交付给前端
		reader := bufio.NewReader(body)
		buf := make([]byte, 4096)
		for {
			n, err := reader.Read(buf)
			if n > 0 {
				st.mu.Lock()
				remaining := maxStreamBuffer - st.buffer.Len()
				switch {
				case remaining <= 0:
					// 已达到上限：继续读并丢弃，让连接正常结束，同时上报截断
					if st.err == nil {
						st.err = errStreamTruncated
					}
				case n > remaining:
					st.buffer.Write(buf[:remaining])
					st.err = errStreamTruncated
				default:
					st.buffer.Write(buf[:n])
				}
				st.mu.Unlock()
			}
			if err != nil {
				if err != io.EOF {
					st.mu.Lock()
					if st.err == nil {
						st.err = err
					}
					st.mu.Unlock()
				}
				break
			}
		}
	}()

	return id
}

// ReadStreamChunks polls accumulated stream data. Call repeatedly until Done.
func (s *RestService) ReadStreamChunks(streamID string) types.StreamChunk {
	streamsMu.Lock()
	st, ok := streams[streamID]
	streamsMu.Unlock()
	if !ok {
		return types.StreamChunk{Done: true}
	}

	st.mu.Lock()
	data := st.buffer.String()
	st.buffer.Reset()
	done := st.done
	err := st.err
	st.mu.Unlock()

	var errStr string
	if err != nil {
		errStr = err.Error()
	}

	return types.StreamChunk{
		Data:  data,
		Done:  done,
		Error: errStr,
	}
}

// ---------------------------------------------------------------------------
// Tree: ListChildren (lazy-load one level)
// ---------------------------------------------------------------------------

// ListChildren returns direct children of parentID (0 = root).
// It returns a flat list of mixed folder + request nodes.
func (s *RestService) ListChildren(parentID uint) ([]types.RestNode, error) {
	var result []types.RestNode

	// Folders
	var folders []model.RestFolder
	if err := db.GetDB().Where("parent_id = ?", parentID).Order("sort asc, name asc").Find(&folders).Error; err != nil {
		return nil, err
	}
	for _, f := range folders {
		result = append(result, types.RestNode{
			ID:            f.ID,
			ParentID:      f.ParentID,
			Name:          f.Name,
			Type:          "folder",
			ActiveBaseURL: getActiveFolderBaseURL(f.ID),
			CommonHeaders: f.CommonHeaders,
			Leaf:          false,
			Sort:          f.Sort,
		})
	}

	// Requests
	var reqs []model.RestRequestModel
	if err := db.GetDB().Where("folder_id = ?", parentID).Order("sort asc, name asc").Find(&reqs).Error; err != nil {
		return nil, err
	}
	for _, r := range reqs {
		result = append(result, types.RestNode{
			ID:       r.ID,
			ParentID: r.FolderID,
			Name:     r.Name,
			Type:     "request",
			Method:   r.Method,
			URL:      r.URL,
			BaseURL:  r.BaseURL,
			Leaf:     true,
			Sort:     r.Sort,
		})
	}

	if result == nil {
		result = []types.RestNode{}
	}
	return result, nil
}

// ---------------------------------------------------------------------------
// Folder CRUD
// ---------------------------------------------------------------------------

// CreateFolder creates a new folder under parentID (0 = root).
func (s *RestService) CreateFolder(parentID uint, name string) (model.RestFolder, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return model.RestFolder{}, errors.New("文件夹名称不能为空")
	}
	if err := checkFolderNameConflict(parentID, name); err != nil {
		return model.RestFolder{}, err
	}
	// next sort
	var maxSort int
	db.GetDB().Model(&model.RestFolder{}).Where("parent_id = ?", parentID).
		Select("COALESCE(MAX(sort), -1)").Scan(&maxSort)
	n := model.RestFolder{
		ParentID: parentID,
		Name:     name,
		Sort:     maxSort + 1,
	}
	if err := db.GetDB().Create(&n).Error; err != nil {
		return n, err
	}
	return n, nil
}

// RenameFolder renames a folder.
func (s *RestService) RenameFolder(id uint, name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return errors.New("名称不能为空")
	}
	var f model.RestFolder
	if err := db.GetDB().First(&f, id).Error; err != nil {
		return err
	}
	if name != f.Name {
		if err := checkFolderNameConflict(f.ParentID, name); err != nil {
			return err
		}
	}
	return db.GetDB().Model(&model.RestFolder{}).Where("id = ?", id).Update("name", name).Error
}

// ---------------------------------------------------------------------------
// Request CRUD
// ---------------------------------------------------------------------------

// CreateRequest creates a new request under a folder (folderID 0 = root level).
func (s *RestService) CreateRequest(folderID uint, name string) (model.RestRequestModel, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return model.RestRequestModel{}, errors.New("请求名称不能为空")
	}
	if err := checkRequestNameConflict(folderID, name); err != nil {
		return model.RestRequestModel{}, err
	}
	var maxSort int
	db.GetDB().Model(&model.RestRequestModel{}).Where("folder_id = ?", folderID).
		Select("COALESCE(MAX(sort), -1)").Scan(&maxSort)
	n := model.RestRequestModel{
		FolderID: folderID,
		Name:     name,
		Method:   "GET",
		Headers:  "[]",
		Params:   "[]",
		Sort:     maxSort + 1,
	}
	if err := db.GetDB().Create(&n).Error; err != nil {
		return n, err
	}
	return n, nil
}

// GetRequest returns the full content of a saved request.
func (s *RestService) GetRequest(id uint) (types.RestItem, error) {
	var r model.RestRequestModel
	if err := db.GetDB().First(&r, id).Error; err != nil {
		return types.RestItem{}, err
	}
	return modelToItem(&r), nil
}

// SaveRequest creates or updates a request.
func (s *RestService) SaveRequest(req types.RestSaveRequest) (types.RestItem, error) {
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" {
		return types.RestItem{}, errors.New("请求名称不能为空")
	}
	headersJSON, err := json.Marshal(req.Headers)
	if err != nil {
		return types.RestItem{}, fmt.Errorf("序列化请求头失败: %w", err)
	}
	paramsJSON, err := json.Marshal(req.Params)
	if err != nil {
		return types.RestItem{}, fmt.Errorf("序列化查询参数失败: %w", err)
	}

	if req.ID == 0 {
		// Create new
		if err := checkRequestNameConflict(req.FolderID, req.Name); err != nil {
			return types.RestItem{}, err
		}
		var maxSort int
		db.GetDB().Model(&model.RestRequestModel{}).Where("folder_id = ?", req.FolderID).
			Select("COALESCE(MAX(sort), -1)").Scan(&maxSort)
		m := model.RestRequestModel{
			FolderID:         req.FolderID,
			Name:             req.Name,
			Method:           req.Method,
			URL:              req.URL,
			BaseURL:          req.BaseURL,
			Headers:          string(headersJSON),
			Params:           string(paramsJSON),
			Body:             req.Body,
			RawBody:          req.RawBody,
			FormFields:       string(marshalFormFields(req.FormFields)),
			UrlencodedFields: string(marshalFormFields(req.UrlencodedFields)),
			FormFiles:        string(marshalFormFiles(req.FormFiles)),
			BinaryFilePath:   req.BinaryFilePath,
			Sort:             maxSort + 1,
		}
		if err := db.GetDB().Create(&m).Error; err != nil {
			return types.RestItem{}, err
		}
		return modelToItem(&m), nil
	}

	// Update existing
	var m model.RestRequestModel
	if err := db.GetDB().First(&m, req.ID).Error; err != nil {
		return types.RestItem{}, err
	}
	if req.Name != m.Name {
		if err := checkRequestNameConflict(m.FolderID, req.Name); err != nil {
			return types.RestItem{}, err
		}
	}
	m.FolderID = req.FolderID
	m.Name = req.Name
	m.Method = req.Method
	m.URL = req.URL
	m.BaseURL = req.BaseURL
	m.Headers = string(headersJSON)
	m.Params = string(paramsJSON)
	m.Body = req.Body
	m.RawBody = req.RawBody
	m.FormFields = string(marshalFormFields(req.FormFields))
	m.UrlencodedFields = string(marshalFormFields(req.UrlencodedFields))
	m.FormFiles = string(marshalFormFiles(req.FormFiles))
	m.BinaryFilePath = req.BinaryFilePath
	if err := db.GetDB().Save(&m).Error; err != nil {
		return types.RestItem{}, err
	}
	return modelToItem(&m), nil
}

func marshalFormFields(fields []types.FormKV) []byte {
	if fields == nil {
		return []byte("[]")
	}
	b, err := json.Marshal(fields)
	if err != nil {
		return []byte("[]")
	}
	return b
}

func marshalFormFiles(files []types.FormFileItem) []byte {
	if files == nil {
		return []byte("[]")
	}
	b, err := json.Marshal(files)
	if err != nil {
		return []byte("[]")
	}
	return b
}

// RenameRequest renames a request.
func (s *RestService) RenameRequest(id uint, name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return errors.New("名称不能为空")
	}
	var r model.RestRequestModel
	if err := db.GetDB().First(&r, id).Error; err != nil {
		return err
	}
	if name != r.Name {
		if err := checkRequestNameConflict(r.FolderID, name); err != nil {
			return err
		}
	}
	return db.GetDB().Model(&model.RestRequestModel{}).Where("id = ?", id).Update("name", name).Error
}

// ---------------------------------------------------------------------------
// Delete (recursive for folders)
// ---------------------------------------------------------------------------

// DeleteNode deletes a folder (recursively) or a request.
func (s *RestService) DeleteNode(id uint, nodeType string) error {
	if id == 0 {
		return errors.New("节点 ID 不能为空")
	}
	if nodeType == "folder" {
		return deleteFolderTree(id)
	}
	return db.GetDB().Delete(&model.RestRequestModel{}, id).Error
}

func deleteFolderTree(folderID uint) error {
	// Collect all descendant folder IDs
	var folderIDs []uint
	var queue []uint
	queue = append(queue, folderID)
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		folderIDs = append(folderIDs, id)
		var children []model.RestFolder
		if err := db.GetDB().Where("parent_id = ?", id).Find(&children).Error; err != nil {
			return err
		}
		for _, c := range children {
			queue = append(queue, c.ID)
		}
	}
	// Delete requests in all these folders
	if err := db.GetDB().Where("folder_id IN ?", folderIDs).Delete(&model.RestRequestModel{}).Error; err != nil {
		return err
	}
	// Delete folders
	return db.GetDB().Where("id IN ?", folderIDs).Delete(&model.RestFolder{}).Error
}

// ---------------------------------------------------------------------------
// Move / Reorder
// ---------------------------------------------------------------------------

// CopyNode deep-copies a folder or request to a new parent.
// Returns the new folder/request model. For folders, copies recursively.
func (s *RestService) CopyNode(id uint, nodeType string, newParentID uint) (model.RestFolder, error) {
	if id == 0 {
		return model.RestFolder{}, errors.New("节点 ID 不能为空")
	}
	if nodeType == "folder" {
		// 不能粘贴到自己的下级
		if newParentID == id {
			return model.RestFolder{}, errors.New("不能粘贴到自身")
		}
		if isFolderDescendant(id, newParentID) {
			return model.RestFolder{}, errors.New("不能粘贴到自己的子目录中")
		}
		return copyFolderTree(id, newParentID, true)
	}
	return copyRequest(id, newParentID, true)
}

func copyFolderTree(folderID uint, newParentID uint, rename bool) (model.RestFolder, error) {
	var src model.RestFolder
	if err := db.GetDB().First(&src, folderID).Error; err != nil {
		return model.RestFolder{}, err
	}
	copyName := src.Name
	if rename {
		copyName = src.Name + " (副本)"
		// 如果名称已存在，自动追加编号
		for {
			var count int64
			db.GetDB().Model(&model.RestFolder{}).Where("parent_id = ? AND name = ?", newParentID, copyName).Count(&count)
			if count == 0 {
				break
			}
			copyName = src.Name + " (副本" + fmt.Sprintf(" %d", count+1) + ")"
		}
	}

	var maxSort int
	db.GetDB().Model(&model.RestFolder{}).Where("parent_id = ?", newParentID).
		Select("COALESCE(MAX(sort), -1)").Scan(&maxSort)
	newFolder := model.RestFolder{
		ParentID:      newParentID,
		Name:          copyName,
		CommonHeaders: src.CommonHeaders,
		Sort:          maxSort + 1,
	}
	if err := db.GetDB().Create(&newFolder).Error; err != nil {
		return model.RestFolder{}, err
	}

	// 复制环境配置
	var envs []model.RestFolderEnv
	if err := db.GetDB().Where("folder_id = ?", folderID).Find(&envs).Error; err == nil {
		for _, e := range envs {
			ne := model.RestFolderEnv{
				FolderID: newFolder.ID,
				Name:     e.Name,
				BaseURL:  e.BaseURL,
				IsActive: e.IsActive,
				Sort:     e.Sort,
			}
			db.GetDB().Create(&ne)
		}
	}

	// 递归复制子文件夹
	var subFolders []model.RestFolder
	if err := db.GetDB().Where("parent_id = ?", folderID).Find(&subFolders).Error; err == nil {
		for _, sub := range subFolders {
			if _, err := copyFolderTree(sub.ID, newFolder.ID, false); err != nil {
				return model.RestFolder{}, err
			}
		}
	}

	// 复制请求
	var reqs []model.RestRequestModel
	if err := db.GetDB().Where("folder_id = ?", folderID).Find(&reqs).Error; err == nil {
		for _, r := range reqs {
			_, err := copyRequest(r.ID, newFolder.ID, false)
			if err != nil {
				return model.RestFolder{}, err
			}
		}
	}

	return newFolder, nil
}

func copyRequest(id uint, newParentID uint, rename bool) (model.RestFolder, error) {
	var src model.RestRequestModel
	if err := db.GetDB().First(&src, id).Error; err != nil {
		return model.RestFolder{}, errors.New("请求不存在")
	}
	copyName := src.Name
	if rename {
		copyName = src.Name + " (副本)"
		for {
			var count int64
			db.GetDB().Model(&model.RestRequestModel{}).Where("folder_id = ? AND name = ?", newParentID, copyName).Count(&count)
			if count == 0 {
				break
			}
			copyName = src.Name + " (副本" + fmt.Sprintf(" %d", count+1) + ")"
		}
	}

	var maxSort int
	db.GetDB().Model(&model.RestRequestModel{}).Where("folder_id = ?", newParentID).
		Select("COALESCE(MAX(sort), -1)").Scan(&maxSort)
	newReq := model.RestRequestModel{
		FolderID:         newParentID,
		Name:             copyName,
		Method:           src.Method,
		URL:              src.URL,
		BaseURL:          src.BaseURL,
		Headers:          src.Headers,
		Params:           src.Params,
		Body:             src.Body,
		RawBody:          src.RawBody,
		FormFields:       src.FormFields,
		UrlencodedFields: src.UrlencodedFields,
		FormFiles:        src.FormFiles,
		BinaryFilePath:   src.BinaryFilePath,
		Sort:             maxSort + 1,
	}
	if err := db.GetDB().Create(&newReq).Error; err != nil {
		return model.RestFolder{}, err
	}
	// 返回包含新请求信息的 folder（用于前端获取 id/name）
	return model.RestFolder{
		ID:       newReq.ID,
		ParentID: newReq.FolderID,
		Name:     newReq.Name,
	}, nil
}

// MoveNode moves a folder or request to a new parent (newParentID = 0 for root).
// Node type: "folder" for RestFolder, "request" for RestRequestModel.
func (s *RestService) MoveNode(id uint, nodeType string, newParentID uint, targetID uint, position string) error {
	if id == 0 {
		return errors.New("节点 ID 不能为空")
	}
	if nodeType == "folder" {
		return moveFolder(id, newParentID, targetID, position)
	}
	return moveRequest(id, newParentID, targetID, position)
}

func moveFolder(id uint, newParentID uint, targetID uint, position string) error {
	var f model.RestFolder
	if err := db.GetDB().First(&f, id).Error; err != nil {
		return err
	}
	if f.ParentID != newParentID {
		if id == newParentID {
			return errors.New("不能移动到自身")
		}
		if isFolderDescendant(id, newParentID) {
			return errors.New("不能移动到自己的子目录中")
		}
		if err := db.GetDB().Model(&model.RestFolder{}).Where("id = ?", id).Update("parent_id", newParentID).Error; err != nil {
			return err
		}
	}
	return reorderFolders(newParentID, id, targetID, position)
}

func moveRequest(id uint, newParentID uint, targetID uint, position string) error {
	var r model.RestRequestModel
	if err := db.GetDB().First(&r, id).Error; err != nil {
		return err
	}
	if r.FolderID != newParentID {
		if err := db.GetDB().Model(&model.RestRequestModel{}).Where("id = ?", id).Update("folder_id", newParentID).Error; err != nil {
			return err
		}
	}
	return reorderRequests(newParentID, id, targetID, position)
}

func reorderFolders(parentID uint, selfID uint, targetID uint, position string) error {
	return db.GetDB().Transaction(func(tx *gorm.DB) error {
		var siblings []model.RestFolder
		if err := tx.Where("parent_id = ?", parentID).Order("sort asc, id asc").Find(&siblings).Error; err != nil {
			return err
		}
		ids := make([]uint, 0, len(siblings))
		for _, sib := range siblings {
			if sib.ID == selfID {
				continue
			}
			ids = append(ids, sib.ID)
		}
		pos := len(ids)
		if targetID != 0 {
			for i, sid := range ids {
				if sid == targetID {
					pos = i
					if position == "after" {
						pos = i + 1
					}
					break
				}
			}
		}
		ids = append(ids, 0)
		copy(ids[pos+1:], ids[pos:])
		ids[pos] = selfID
		for i, sid := range ids {
			if err := tx.Model(&model.RestFolder{}).Where("id = ?", sid).Update("sort", i).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

func reorderRequests(parentID uint, selfID uint, targetID uint, position string) error {
	return db.GetDB().Transaction(func(tx *gorm.DB) error {
		var siblings []model.RestRequestModel
		if err := tx.Where("folder_id = ?", parentID).Order("sort asc, id asc").Find(&siblings).Error; err != nil {
			return err
		}
		ids := make([]uint, 0, len(siblings))
		for _, sib := range siblings {
			if sib.ID == selfID {
				continue
			}
			ids = append(ids, sib.ID)
		}
		pos := len(ids)
		if targetID != 0 {
			for i, sid := range ids {
				if sid == targetID {
					pos = i
					if position == "after" {
						pos = i + 1
					}
					break
				}
			}
		}
		ids = append(ids, 0)
		copy(ids[pos+1:], ids[pos:])
		ids[pos] = selfID
		for i, sid := range ids {
			if err := tx.Model(&model.RestRequestModel{}).Where("id = ?", sid).Update("sort", i).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

func isFolderDescendant(parentID uint, childID uint) bool {
	stepOnce := func(id uint) (uint, bool) {
		var f model.RestFolder
		if err := db.GetDB().Select("parent_id").First(&f, id).Error; err != nil {
			return 0, false
		}
		return f.ParentID, true
	}

	slow, ok := stepOnce(childID)
	if !ok || slow == 0 {
		return false
	}
	if slow == parentID {
		return true
	}

	fast := slow
	for {
		var ok1, ok2 bool
		fast, ok1 = stepOnce(fast)
		if !ok1 || fast == 0 {
			return false
		}
		if fast == parentID {
			return true
		}
		fast, ok2 = stepOnce(fast)
		if !ok2 || fast == 0 {
			return false
		}
		if fast == parentID {
			return true
		}
		slow, ok = stepOnce(slow)
		if !ok || slow == 0 {
			return false
		}
		if slow == fast {
			return false
		}
	}
}

// ---------------------------------------------------------------------------
// Folder environments (multiple base URLs per folder)
// ---------------------------------------------------------------------------

// ListFolderEnvs returns all base URL entries for a folder.
func (s *RestService) ListFolderEnvs(folderID uint) ([]types.RestFolderEnvItem, error) {
	var list []model.RestFolderEnv
	if err := db.GetDB().Where("folder_id = ?", folderID).Order("sort asc, id asc").Find(&list).Error; err != nil {
		return nil, err
	}
	result := make([]types.RestFolderEnvItem, 0, len(list))
	for _, e := range list {
		result = append(result, types.RestFolderEnvItem{
			ID:       e.ID,
			FolderID: e.FolderID,
			Name:     e.Name,
			BaseURL:  e.BaseURL,
			IsActive: e.IsActive,
			Sort:     e.Sort,
		})
	}
	return result, nil
}

// SaveFolderEnv creates or updates a folder environment entry.
func (s *RestService) SaveFolderEnv(env types.RestSaveFolderEnv) (types.RestFolderEnvItem, error) {
	env.Name = strings.TrimSpace(env.Name)
	if env.Name == "" {
		return types.RestFolderEnvItem{}, errors.New("名称不能为空")
	}
	if env.FolderID == 0 {
		return types.RestFolderEnvItem{}, errors.New("文件夹 ID 不能为空")
	}

	if env.ID == 0 {
		var maxSort int
		db.GetDB().Model(&model.RestFolderEnv{}).Where("folder_id = ?", env.FolderID).
			Select("COALESCE(MAX(sort), -1)").Scan(&maxSort)
		m := model.RestFolderEnv{
			FolderID: env.FolderID,
			Name:     env.Name,
			BaseURL:  env.BaseURL,
			IsActive: env.IsActive,
			Sort:     maxSort + 1,
		}
		if env.IsActive {
			db.GetDB().Model(&model.RestFolderEnv{}).
				Where("folder_id = ? AND is_active = ?", env.FolderID, true).
				Update("is_active", false)
		}
		if err := db.GetDB().Create(&m).Error; err != nil {
			return types.RestFolderEnvItem{}, err
		}
		return types.RestFolderEnvItem{
			ID:       m.ID,
			FolderID: m.FolderID,
			Name:     m.Name,
			BaseURL:  m.BaseURL,
			IsActive: m.IsActive,
			Sort:     m.Sort,
		}, nil
	}

	var m model.RestFolderEnv
	if err := db.GetDB().First(&m, env.ID).Error; err != nil {
		return types.RestFolderEnvItem{}, err
	}
	if env.IsActive && !m.IsActive {
		db.GetDB().Model(&model.RestFolderEnv{}).
			Where("folder_id = ? AND is_active = ?", m.FolderID, true).
			Update("is_active", false)
	}
	m.Name = env.Name
	m.BaseURL = env.BaseURL
	m.IsActive = env.IsActive
	if err := db.GetDB().Save(&m).Error; err != nil {
		return types.RestFolderEnvItem{}, err
	}
	return types.RestFolderEnvItem{
		ID:       m.ID,
		FolderID: m.FolderID,
		Name:     m.Name,
		BaseURL:  m.BaseURL,
		IsActive: m.IsActive,
		Sort:     m.Sort,
	}, nil
}

// DeleteFolderEnv deletes a folder environment entry.
func (s *RestService) DeleteFolderEnv(id uint) error {
	if id == 0 {
		return errors.New("环境 ID 不能为空")
	}
	return db.GetDB().Delete(&model.RestFolderEnv{}, id).Error
}

// SetActiveFolderEnv sets one entry as active for a folder.
func (s *RestService) SetActiveFolderEnv(id uint) error {
	var env model.RestFolderEnv
	if err := db.GetDB().First(&env, id).Error; err != nil {
		return err
	}
	db.GetDB().Model(&model.RestFolderEnv{}).
		Where("folder_id = ? AND is_active = ?", env.FolderID, true).
		Update("is_active", false)
	return db.GetDB().Model(&model.RestFolderEnv{}).Where("id = ?", id).Update("is_active", true).Error
}

// SetRequestBaseURL sets a request's own base URL override.
func (s *RestService) SetRequestBaseURL(id uint, baseURL string) error {
	if id == 0 {
		return errors.New("请求 ID 不能为空")
	}
	return db.GetDB().Model(&model.RestRequestModel{}).Where("id = ?", id).Update("base_url", baseURL).Error
}

// GetEffectiveBaseURL walks up the folder hierarchy and returns the active
// base URL from the nearest ancestor folder that has one. Returns empty
// string if no folder in the chain has an active base URL.
func (s *RestService) GetEffectiveBaseURL(folderID uint) string {
	return getEffectiveBaseURL(folderID)
}

// SetFolderCommonHeaders sets a folder's common headers (JSON string).
func (s *RestService) SetFolderCommonHeaders(id uint, headersJSON string) error {
	if id == 0 {
		return errors.New("文件夹 ID 不能为空")
	}
	// 直接按列更新不会触发模型 BeforeSave 钩子，这里显式加密落库
	enc, err := secure.Encrypt(headersJSON)
	if err != nil {
		return err
	}
	return db.GetDB().Model(&model.RestFolder{}).Where("id = ?", id).Update("common_headers", enc).Error
}

// GetEffectiveCommonHeaders walks up the folder hierarchy and returns merged
// common headers (closer folders override ancestor keys).
func (s *RestService) GetEffectiveCommonHeaders(folderID uint) []types.KV {
	return getEffectiveCommonHeaders(folderID)
}

// ---------------------------------------------------------------------------
// Stress test
// ---------------------------------------------------------------------------

// StopStress 取消当前正在进行的压测（worker 检查到取消后尽快退出）。
func (s *RestService) StopStress() {
	s.stressMu.Lock()
	cancel := s.stressCancel
	s.stressCancel = nil
	s.stressMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// StressTest runs a concurrent stress test with the given request.
func (s *RestService) StressTest(req types.StressTestRequest) types.StressTestResult {
	fail := func(msg string) types.StressTestResult {
		return types.StressTestResult{Error: msg, Statuses: map[string]int64{}}
	}
	rawURL := strings.TrimSpace(req.URL)
	if rawURL == "" {
		return fail("URL 不能为空")
	}
	if u, err := url.Parse(rawURL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fail("URL 无效：仅支持 http/https 且需包含主机地址")
	}
	if req.Concurrency <= 0 {
		req.Concurrency = 1
	}
	// 并发过高会瞬间打满文件句柄和端口，压测本身也就失真
	if req.Concurrency > 500 {
		req.Concurrency = 500
	}
	if req.Total <= 0 {
		req.Total = 1
	}
	// 结果逐条保存在内存里，总次数过大时直接吃满内存，这里设上限
	if req.Total > 100000 {
		req.Total = 100000
	}
	if req.Timeout <= 0 {
		req.Timeout = 10
	}

	s.stressMu.Lock()
	if s.stressCancel != nil {
		s.stressMu.Unlock()
		return fail("已有压测任务正在进行，请先停止")
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.stressCancel = cancel
	s.stressMu.Unlock()
	defer func() {
		s.stressMu.Lock()
		if s.stressCancel != nil {
			s.stressCancel = nil
		}
		s.stressMu.Unlock()
		cancel()
	}()

	type record struct {
		statusCode int
		duration   int64
		success    bool
	}

	var mu sync.Mutex
	prealloc := req.Total
	if prealloc > 4096 {
		prealloc = 4096
	}
	records := make([]record, 0, prealloc)

	var counter int32
	var wg sync.WaitGroup

	method := strings.ToUpper(strings.TrimSpace(req.Method))
	if method == "" {
		method = "GET"
	}

	client := restClientFor(req.Insecure)

	start := time.Now()

	for i := 0; i < req.Concurrency; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				if ctx.Err() != nil {
					return
				}
				idx := atomic.AddInt32(&counter, 1)
				if int(idx) > req.Total {
					return
				}
				t0 := time.Now()

				var bodyReader io.Reader
				if req.Body != "" {
					bodyReader = strings.NewReader(req.Body)
				}

				reqCtx, reqCancel := context.WithTimeout(ctx, time.Duration(req.Timeout)*time.Second)
				httpReq, err := http.NewRequestWithContext(reqCtx, method, rawURL, bodyReader)
				if err != nil {
					reqCancel()
					mu.Lock()
					records = append(records, record{statusCode: 0, duration: time.Since(t0).Milliseconds(), success: false})
					mu.Unlock()
					continue
				}

				for k, v := range req.Headers {
					httpReq.Header.Set(k, v)
				}
				if httpReq.Header.Get("User-Agent") == "" {
					httpReq.Header.Set("User-Agent", "Spark/1.0")
				}

				resp, err := client.Do(httpReq)
				dur := time.Since(t0).Milliseconds()
				if err != nil {
					reqCancel()
					// 用户主动停止导致的中断不计入失败
					if ctx.Err() != nil {
						return
					}
					mu.Lock()
					records = append(records, record{statusCode: 0, duration: dur, success: false})
					mu.Unlock()
					continue
				}
				io.Copy(io.Discard, resp.Body)
				resp.Body.Close()
				reqCancel()

				mu.Lock()
				records = append(records, record{statusCode: resp.StatusCode, duration: dur, success: resp.StatusCode < 500})
				mu.Unlock()
			}
		}()
	}

	wg.Wait()
	canceled := ctx.Err() != nil
	elapsed := time.Since(start).Milliseconds()

	// Statistics
	var successCount int64
	var failureCount int64
	statuses := map[string]int64{}
	var latencies []int64

	mu.Lock()
	for _, r := range records {
		if r.success {
			successCount++
		} else {
			failureCount++
		}
		statusKey := fmt.Sprintf("%d", r.statusCode)
		if r.statusCode == 0 {
			statusKey = "error"
		}
		statuses[statusKey]++
		latencies = append(latencies, r.duration)
	}
	mu.Unlock()

	// Sort latencies for percentile calculation
	sort.Slice(latencies, func(i, j int) bool { return latencies[i] < latencies[j] })

	n := len(latencies)
	var min, max, sum, p50, p95, p99 int64
	if n > 0 {
		min = latencies[0]
		max = latencies[n-1]
		for _, v := range latencies {
			sum += v
		}
		p50 = latencies[n*50/100]
		p95Idx := n * 95 / 100
		if p95Idx >= n {
			p95Idx = n - 1
		}
		p95 = latencies[p95Idx]
		p99Idx := n * 99 / 100
		if p99Idx >= n {
			p99Idx = n - 1
		}
		p99 = latencies[p99Idx]
	}
	var avg int64
	if n > 0 {
		avg = sum / int64(n)
	}

	var qps float64
	if elapsed > 0 && len(records) > 0 {
		qps = float64(len(records)) / (float64(elapsed) / 1000.0)
	}

	return types.StressTestResult{
		Total:    int64(len(records)),
		Success:  successCount,
		Failure:  failureCount,
		Duration: elapsed,
		QPS:      math.Round(qps*100) / 100,
		Canceled: canceled,
		Latency: types.StressTestLatency{
			Min: min,
			Max: max,
			Avg: avg,
			P50: p50,
			P95: p95,
			P99: p99,
		},
		Statuses: statuses,
	}
}

// ---------------------------------------------------------------------------
// WebSocket client
// ---------------------------------------------------------------------------

var (
	wsConns      = map[string]*websocket.Conn{}
	wsLastActive = map[string]time.Time{}
	wsMu         sync.Mutex
	wsCleanOnce  sync.Once
)

func startWSCleaner() {
	wsCleanOnce.Do(func() {
		go func() {
			ticker := time.NewTicker(5 * time.Minute)
			defer ticker.Stop()
			for range ticker.C {
				wsMu.Lock()
				for id, last := range wsLastActive {
					if time.Since(last) > 30*time.Minute {
						if conn, ok := wsConns[id]; ok {
							_ = conn.Close(websocket.StatusNormalClosure, "idle timeout")
							delete(wsConns, id)
						}
						delete(wsLastActive, id)
					}
				}
				wsMu.Unlock()
			}
		}()
	})
}

// WSConnect dials a WebSocket server and returns a connection id.
// Incoming messages are pushed directly to the frontend via the
// "rest:ws:message" event (payload: {connId, type, data, time, sent}).
func (s *RestService) WSConnect(ctx context.Context, req types.WSConnectRequest) types.WSConnectResult {
	startWSCleaner()

	h := http.Header{}
	for k, v := range req.Headers {
		h.Set(k, v)
	}

	dialOpts := &websocket.DialOptions{HTTPHeader: h}
	if req.Insecure {
		// 与 HTTP 调试的"跳过证书校验"保持一致：自签 wss 也能连接
		dialOpts.HTTPClient = &http.Client{
			Transport: &http.Transport{
				TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, //nolint:gosec // 用户显式开启
			},
		}
	}
	conn, resp, err := websocket.Dial(ctx, req.URL, dialOpts)
	if err != nil {
		return types.WSConnectResult{Error: err.Error()}
	}

	hdrs := map[string]string{}
	if resp != nil {
		for k, vs := range resp.Header {
			hdrs[k] = strings.Join(vs, ", ")
		}
	}

	id := fmt.Sprintf("ws_%d", time.Now().UnixNano())
	wsMu.Lock()
	wsConns[id] = conn
	wsLastActive[id] = time.Now()
	wsMu.Unlock()

	go func() {
		defer func() {
			wsMu.Lock()
			delete(wsConns, id)
			delete(wsLastActive, id)
			wsMu.Unlock()
		}()
		for {
			_, data, err := conn.Read(ctx)
			wsMu.Lock()
			wsLastActive[id] = time.Now()
			wsMu.Unlock()

			msg := types.WSMessage{Time: time.Now().UnixMilli(), Sent: false}
			if err != nil {
				msg.Type = "close"
				msg.Data = err.Error()
			} else {
				msg.Type = "text"
				msg.Data = string(data)
			}

			application.Get().Event.Emit("rest:ws:message", map[string]any{
				"connId": id,
				"type":   msg.Type,
				"data":   msg.Data,
				"time":   msg.Time,
				"sent":   msg.Sent,
			})

			if err != nil {
				return
			}
		}
	}()

	return types.WSConnectResult{ConnID: id, Headers: hdrs}
}

// WSSend sends a text message on an open WebSocket connection.
func (s *RestService) WSSend(ctx context.Context, connID string, message string) error {
	wsMu.Lock()
	conn, ok := wsConns[connID]
	if ok {
		wsLastActive[connID] = time.Now()
	}
	wsMu.Unlock()

	if !ok {
		return fmt.Errorf("connection not found")
	}

	err := conn.Write(ctx, websocket.MessageText, []byte(message))

	application.Get().Event.Emit("rest:ws:message", map[string]any{
		"connId": connID,
		"type":   "text",
		"data":   message,
		"time":   time.Now().UnixMilli(),
		"sent":   true,
	})

	return err
}

// WSClose closes a WebSocket connection.
func (s *RestService) WSClose(ctx context.Context, connID string) error {
	wsMu.Lock()
	conn, ok := wsConns[connID]
	delete(wsConns, connID)
	delete(wsLastActive, connID)
	wsMu.Unlock()

	if !ok {
		return fmt.Errorf("connection not found")
	}

	return conn.Close(websocket.StatusNormalClosure, "client closed")
}

// WSReadMessages is kept for backwards compatibility with bindings generated
// before the event-push refactor. Incoming messages are now delivered via
// the "rest:ws:message" event, so this always returns an empty result.
func (s *RestService) WSReadMessages(connID string) types.WSReadResult {
	return types.WSReadResult{Messages: []types.WSMessage{}}
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

func checkFolderNameConflict(parentID uint, name string) error {
	var count int64
	if err := db.GetDB().Model(&model.RestFolder{}).
		Where("parent_id = ? AND name = ?", parentID, name).
		Count(&count).Error; err != nil {
		return err
	}
	if count > 0 {
		return errors.New("同级目录下已存在同名文件夹")
	}
	return nil
}

func checkRequestNameConflict(folderID uint, name string) error {
	var count int64
	if err := db.GetDB().Model(&model.RestRequestModel{}).
		Where("folder_id = ? AND name = ?", folderID, name).
		Count(&count).Error; err != nil {
		return err
	}
	if count > 0 {
		return errors.New("同级目录下已存在同名请求")
	}
	return nil
}

func modelToItem(m *model.RestRequestModel) types.RestItem {
	var headers []types.KV
	json.Unmarshal([]byte(m.Headers), &headers)
	if headers == nil {
		headers = []types.KV{}
	}
	var params []types.KV
	json.Unmarshal([]byte(m.Params), &params)
	if params == nil {
		params = []types.KV{}
	}
	var formFields []types.FormKV
	json.Unmarshal([]byte(m.FormFields), &formFields)
	if formFields == nil {
		formFields = []types.FormKV{}
	}
	var urlencodedFields []types.FormKV
	json.Unmarshal([]byte(m.UrlencodedFields), &urlencodedFields)
	if urlencodedFields == nil {
		urlencodedFields = []types.FormKV{}
	}
	var formFiles []types.FormFileItem
	json.Unmarshal([]byte(m.FormFiles), &formFiles)
	if formFiles == nil {
		formFiles = []types.FormFileItem{}
	}
	effectiveBaseURL := getEffectiveBaseURL(m.FolderID)
	folderCommonHeaders := getEffectiveCommonHeaders(m.FolderID)
	return types.RestItem{
		ID:                  m.ID,
		FolderID:            m.FolderID,
		Name:                m.Name,
		Method:              m.Method,
		URL:                 m.URL,
		BaseURL:             m.BaseURL,
		EffectiveBaseURL:    effectiveBaseURL,
		FolderCommonHeaders: folderCommonHeaders,
		Headers:             headers,
		Params:              params,
		Body:                m.Body,
		RawBody:             m.RawBody,
		FormFields:          formFields,
		UrlencodedFields:    urlencodedFields,
		FormFiles:           formFiles,
		BinaryFilePath:      m.BinaryFilePath,
	}
}

// getActiveFolderBaseURL returns the active base URL for a single folder.
func getActiveFolderBaseURL(folderID uint) string {
	var env model.RestFolderEnv
	if err := db.GetDB().Where("folder_id = ? AND is_active = ?", folderID, true).First(&env).Error; err != nil {
		return ""
	}
	return env.BaseURL
}

// getEffectiveBaseURL walks up the folder hierarchy and returns the active
// base URL from the nearest ancestor folder that has one.
func getEffectiveBaseURL(folderID uint) string {
	if folderID == 0 {
		return ""
	}
	for {
		if url := getActiveFolderBaseURL(folderID); url != "" {
			return url
		}
		var f model.RestFolder
		if err := db.GetDB().Select("id, parent_id").First(&f, folderID).Error; err != nil {
			return ""
		}
		if f.ParentID == 0 {
			return ""
		}
		folderID = f.ParentID
	}
}

// getEffectiveCommonHeaders walks up the folder hierarchy from leaf to root,
// collecting commonHeaders. Closer folders override earlier (ancestor) keys.
func getEffectiveCommonHeaders(folderID uint) []types.KV {
	var allFolders []model.RestFolder
	cur := folderID
	for cur != 0 {
		var f model.RestFolder
		if err := db.GetDB().Select("id, parent_id, common_headers").First(&f, cur).Error; err != nil {
			break
		}
		allFolders = append(allFolders, f)
		cur = f.ParentID
	}
	// Reverse so ancestors come first, then children override.
	// 用切片保持首次出现的顺序（map 遍历顺序随机，会让请求头的顺序每次不同）。
	values := make(map[string]string)
	var order []string
	for i := len(allFolders) - 1; i >= 0; i-- {
		var headers []types.KV
		if err := json.Unmarshal([]byte(allFolders[i].CommonHeaders), &headers); err != nil {
			continue
		}
		for _, h := range headers {
			k := strings.TrimSpace(h.Key)
			if k == "" {
				continue
			}
			if _, seen := values[k]; !seen {
				order = append(order, k)
			}
			values[k] = h.Value
		}
	}
	out := make([]types.KV, 0, len(order))
	for _, k := range order {
		out = append(out, types.KV{Key: k, Value: values[k]})
	}
	return out
}
