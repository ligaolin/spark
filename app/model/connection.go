package model

import (
	"encoding/json"
	"time"

	"spark/app/service/secure"

	"gorm.io/gorm"
)

const TableNameConnection = "connections"

// SavedConnection stores a connection profile (SSH terminal / SFTP / FTP)
// so users can reconnect without retyping the details.
// Sensitive fields (Password / Passphrase / PrivateKey) are encrypted with a
// machine-bound AES key before being written to SQLite (see app/service/secure).
type SavedConnection struct {
	ID           uint      `gorm:"primaryKey" json:"id"`
	Name         string    `gorm:"column:name" json:"name"`
	Group        string    `gorm:"column:group_name" json:"group"` // 分组名（空表示未分组）
	Type         string    `gorm:"column:type" json:"type"`        // ssh | ftp
	Host         string    `gorm:"column:host" json:"host"`
	Port         int       `gorm:"column:port" json:"port"`
	Username     string    `gorm:"column:username" json:"username"`
	Password     string    `gorm:"column:password" json:"password"`
	UseKey       bool      `gorm:"column:use_key" json:"useKey"`
	PrivateKey   string    `gorm:"column:private_key" json:"privateKey"` // PEM content
	Passphrase   string    `gorm:"column:passphrase" json:"passphrase"`
	UseAgent     bool      `gorm:"column:use_agent" json:"useAgent"`         // 使用本机 SSH Agent 中的密钥认证
	AgentSocket  string    `gorm:"column:agent_socket" json:"agentSocket"`   // 自定义 Agent 套接字路径（可选）
	Certificate  string    `gorm:"column:certificate" json:"certificate"`    // OpenSSH 用户证书内容（可选）
	ForwardAgent bool      `gorm:"column:forward_agent" json:"forwardAgent"` // SSH agent forwarding
	JumpID       uint      `gorm:"column:jump_id" json:"jumpId"`             // 跳板机连接 ID（0 = 直连）
	KeyID        uint      `gorm:"column:key_id" json:"keyId"`               // 引用的密钥库密钥 ID（0 = 使用内联私钥）
	ProxyType    string    `gorm:"column:proxy_type" json:"proxyType"`       // "" | socks5 | http
	ProxyHost    string    `gorm:"column:proxy_host" json:"proxyHost"`
	ProxyPort    int       `gorm:"column:proxy_port" json:"proxyPort"`
	ProxyUser    string    `gorm:"column:proxy_user" json:"proxyUser"`
	ProxyPass    string    `gorm:"column:proxy_pass" json:"proxyPass"`
	DefaultDir   string    `gorm:"column:default_dir" json:"defaultDir"`
	TLS          bool      `gorm:"column:tls" json:"tls"` // FTP explicit TLS
	CreatedAt    time.Time `json:"createdAt"`
	UpdatedAt    time.Time `json:"updatedAt"`
}

func (*SavedConnection) TableName() string {
	return TableNameConnection
}

// UnmarshalJSON tolerates empty time strings ("") for CreatedAt/UpdatedAt
// sent by the frontend (the binding maps time.Time to string, and the create/
// edit forms do not carry the original timestamps).
func (c *SavedConnection) UnmarshalJSON(data []byte) error {
	type alias SavedConnection
	aux := &struct {
		CreatedAt string `json:"createdAt"`
		UpdatedAt string `json:"updatedAt"`
		*alias
	}{alias: (*alias)(c)}
	if err := json.Unmarshal(data, aux); err != nil {
		return err
	}
	if aux.CreatedAt != "" {
		if t, err := time.Parse(time.RFC3339, aux.CreatedAt); err == nil {
			c.CreatedAt = t
		}
	}
	if aux.UpdatedAt != "" {
		if t, err := time.Parse(time.RFC3339, aux.UpdatedAt); err == nil {
			c.UpdatedAt = t
		}
	}
	return nil
}

// BeforeUpdate preserves the original CreatedAt when the incoming value is
// zero (the frontend edit form does not carry the original timestamp).
func (c *SavedConnection) BeforeUpdate(tx *gorm.DB) error {
	if !c.CreatedAt.IsZero() {
		return nil
	}
	var old SavedConnection
	if err := tx.Select("created_at").First(&old, c.ID).Error; err == nil {
		c.CreatedAt = old.CreatedAt
	}
	return nil
}

// BeforeSave encrypts the sensitive fields before persisting.
func (c *SavedConnection) BeforeSave(*gorm.DB) error {
	var err error
	if c.Password, err = secure.Encrypt(c.Password); err != nil {
		return err
	}
	if c.Passphrase, err = secure.Encrypt(c.Passphrase); err != nil {
		return err
	}
	if c.PrivateKey, err = secure.Encrypt(c.PrivateKey); err != nil {
		return err
	}
	if c.ProxyPass, err = secure.Encrypt(c.ProxyPass); err != nil {
		return err
	}
	return nil
}

// AfterFind decrypts the sensitive fields when loading from the database.
// Decryption failures (e.g. key changed) are tolerated: the raw value is kept
// so reading the list never breaks; the user can fix the key afterwards.
func (c *SavedConnection) AfterFind(*gorm.DB) error {
	decryptField(&c.Password)
	decryptField(&c.Passphrase)
	decryptField(&c.PrivateKey)
	decryptField(&c.ProxyPass)
	return nil
}

func decryptField(f *string) {
	dec, err := secure.Decrypt(*f)
	if err == nil {
		*f = dec
	}
}
