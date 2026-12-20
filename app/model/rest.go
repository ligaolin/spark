package model

import (
	"time"

	"spark/app/service/secure"

	"gorm.io/gorm"
)

const (
	TableNameRestFolder    = "rest_folders"
	TableNameRestRequest   = "rest_requests"
	TableNameRestFolderEnv = "rest_folder_envs"
)

func encryptFields(fields ...*string) error {
	for _, f := range fields {
		enc, err := secure.Encrypt(*f)
		if err != nil {
			return err
		}
		*f = enc
	}
	return nil
}

func decryptFields(fields ...*string) {
	for _, f := range fields {
		if dec, err := secure.Decrypt(*f); err == nil {
			*f = dec
		}
	}
}

// RestFolder is a folder node in the REST request tree. Folders and child folders
// form a multi-level directory structure; leaf nodes are RestRequestModel entries
// that belong to a folder via FolderID.
type RestFolder struct {
	ID            uint      `gorm:"primaryKey" json:"id"`
	ParentID      uint      `gorm:"column:parent_id;index" json:"parentId"` // 0 = root
	Name          string    `gorm:"column:name" json:"name"`
	CommonHeaders string    `gorm:"column:common_headers" json:"commonHeaders"` // JSON: 文件夹级公共请求头（合并上级，同 key 覆盖）
	Sort          int       `gorm:"column:sort" json:"sort"`
	CreatedAt     time.Time `json:"createdAt"`
	UpdatedAt     time.Time `json:"updatedAt"`
}

func (*RestFolder) TableName() string {
	return TableNameRestFolder
}

// 公共请求头可能包含 Authorization / Cookie 等敏感信息，落库前整列加密。
func (f *RestFolder) BeforeSave(*gorm.DB) error {
	return encryptFields(&f.CommonHeaders)
}

// AfterSave 将内存中的字段恢复为明文，避免调用方拿到密文。
func (f *RestFolder) AfterSave(*gorm.DB) error {
	decryptFields(&f.CommonHeaders)
	return nil
}

func (f *RestFolder) AfterFind(*gorm.DB) error {
	decryptFields(&f.CommonHeaders)
	return nil
}

// RestFolderEnv stores a named base URL entry for a folder. Each folder can have
// multiple entries (e.g. "正式", "测试"), with one marked as active.
type RestFolderEnv struct {
	ID        uint      `gorm:"primaryKey" json:"id"`
	FolderID  uint      `gorm:"column:folder_id;index" json:"folderId"`
	Name      string    `gorm:"column:name" json:"name"`          // e.g. "正式", "测试"
	BaseURL   string    `gorm:"column:base_url" json:"baseUrl"`   // e.g. https://api.example.com
	IsActive  bool      `gorm:"column:is_active" json:"isActive"` // 当前使用的基础链接
	Sort      int       `gorm:"column:sort" json:"sort"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

func (*RestFolderEnv) TableName() string {
	return TableNameRestFolderEnv
}

// RestRequestModel is a saved REST request. Each request lives under a folder
// (FolderID). The request body, headers, and params are stored as JSON text.
type RestRequestModel struct {
	ID               uint      `gorm:"primaryKey" json:"id"`
	FolderID         uint      `gorm:"column:folder_id;index" json:"folderId"` // 0 = root level (no folder)
	Name             string    `gorm:"column:name" json:"name"`
	Method           string    `gorm:"column:method" json:"method"`                      // GET | POST | PUT | DELETE | PATCH | HEAD | OPTIONS
	URL              string    `gorm:"column:url" json:"url"`                            // path relative to folder base URL, or absolute
	BaseURL          string    `gorm:"column:base_url" json:"baseUrl"`                   // 该请求专属的基础链接（覆盖文件夹设置，为空则继承上级）
	Headers          string    `gorm:"column:headers" json:"headers"`                    // JSON: [{"key":"...","value":"..."}]
	Params           string    `gorm:"column:params" json:"params"`                      // JSON: [{"key":"...","value":"..."}]
	Body             string    `gorm:"column:body" json:"body"`                          // JSON body
	RawBody          string    `gorm:"column:raw_body" json:"rawBody"`                   // raw text body (XML / plain / etc.)
	FormFields       string    `gorm:"column:form_fields" json:"formFields"`             // JSON: [{"key":"...","value":"...","enabled":true}]
	UrlencodedFields string    `gorm:"column:urlencoded_fields" json:"urlencodedFields"` // JSON: [{"key":"...","value":"...","enabled":true}]
	FormFiles        string    `gorm:"column:form_files" json:"formFiles"`               // JSON: [{"fieldName":"...","fileName":"...","filePath":"..."}]
	BinaryFilePath   string    `gorm:"column:binary_file_path" json:"binaryFilePath"`    // binary file path
	Sort             int       `gorm:"column:sort" json:"sort"`
	CreatedAt        time.Time `json:"createdAt"`
	UpdatedAt        time.Time `json:"updatedAt"`
}

func (*RestRequestModel) TableName() string {
	return TableNameRestRequest
}

// 请求头、参数、请求体等可能包含 token / 密码等敏感内容，落库前整列加密。
func (m *RestRequestModel) BeforeSave(*gorm.DB) error {
	return encryptFields(
		&m.Headers, &m.Params, &m.Body, &m.RawBody,
		&m.FormFields, &m.UrlencodedFields, &m.FormFiles,
	)
}

// AfterSave 将内存中的字段恢复为明文，避免调用方拿到密文。
func (m *RestRequestModel) AfterSave(*gorm.DB) error {
	decryptFields(
		&m.Headers, &m.Params, &m.Body, &m.RawBody,
		&m.FormFields, &m.UrlencodedFields, &m.FormFiles,
	)
	return nil
}

func (m *RestRequestModel) AfterFind(*gorm.DB) error {
	decryptFields(
		&m.Headers, &m.Params, &m.Body, &m.RawBody,
		&m.FormFields, &m.UrlencodedFields, &m.FormFiles,
	)
	return nil
}
