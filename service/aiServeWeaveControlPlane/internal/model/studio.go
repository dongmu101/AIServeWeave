package model

import (
	"encoding/json"
	"time"
)

// StudioConversation is one Studio chat owned by one tenant user. Every read
// and write is scoped by (TenantID, UserID): a member never sees another
// member's conversations, even within the same tenant.
//
// StudioConversation 是某个租户用户的一个 Studio 对话。所有读写都以
// (TenantID, UserID) 限定：成员看不到他人的对话，同租户也一样。
type StudioConversation struct {
	ID           string `gorm:"primaryKey;size:40;index:idx_studio_conversations_updated,priority:2"`
	TenantID     string `gorm:"size:40;not null;index:idx_studio_conversations_owner,priority:1"`
	UserID       string `gorm:"size:40;not null;index:idx_studio_conversations_owner,priority:2"`
	Title        string `gorm:"size:200;not null"`
	Model        string `gorm:"size:128;not null"`
	SystemPrompt string `gorm:"type:text;not null"`
	// Generation is the conversation's sampling settings as a JSON
	// StudioGeneration, empty when none is set; see EncodeStudioGeneration.
	// Generation 是对话的生成参数，为 StudioGeneration 的 JSON，未设置时为空；见
	// EncodeStudioGeneration。
	Generation string    `gorm:"type:text;not null"`
	CreatedAt  time.Time `gorm:"not null"`
	UpdatedAt  time.Time `gorm:"not null;index:idx_studio_conversations_owner,priority:3;index:idx_studio_conversations_updated,priority:1"`
}

// StudioGeneration is how a conversation's replies are generated. A nil
// field leaves the model's own default.
// StudioGeneration 说明对话的回复如何生成。字段为 nil 时沿用模型自己的默认值。
type StudioGeneration struct {
	Temperature *float64 `json:"temperature,omitempty"`
	MaxTokens   *int     `json:"max_tokens,omitempty"`
}

// EncodeStudioGeneration renders g for the Generation column: empty when
// nothing is set.
// EncodeStudioGeneration 把 g 渲染为 Generation 列的值：什么都没设置时为空。
func EncodeStudioGeneration(g StudioGeneration) string {
	if g.Temperature == nil && g.MaxTokens == nil {
		return ""
	}
	raw, _ := json.Marshal(g)
	return string(raw)
}

// DecodeStudioGeneration reads the Generation column. A value that does not
// parse reads as nothing set.
// DecodeStudioGeneration 读取 Generation 列。无法解析的值视为什么都没设置。
func DecodeStudioGeneration(raw string) StudioGeneration {
	var out StudioGeneration
	if raw == "" || json.Unmarshal([]byte(raw), &out) != nil {
		return StudioGeneration{}
	}
	return out
}

// TableName pins the table name. See Tenant.TableName in model.go.
//
// TableName 钉死表名，理由见 model.go 的 Tenant.TableName。
func (StudioConversation) TableName() string { return "studio_conversations" }

// Studio message roles and statuses.
//
// Studio 消息的角色与状态。
const (
	StudioRoleUser      = "user"
	StudioRoleAssistant = "assistant"

	// StudioMessageComplete is a reply the model finished.
	// StudioMessageComplete 是模型正常完成的回复。
	StudioMessageComplete = "complete"
	// StudioMessageIncomplete is a reply cut short by a stop or a disconnect;
	// its content is what had arrived.
	// StudioMessageIncomplete 是因停止或断开而中断的回复，内容为已收到的部分。
	StudioMessageIncomplete = "incomplete"
	// StudioMessageError is a reply that failed; ErrorCode says why.
	// StudioMessageError 是失败的回复，ErrorCode 说明原因。
	StudioMessageError = "error"
)

// StudioMessage is one message of a StudioConversation. Seq orders the
// messages and is unique within the conversation, which makes a retried
// write of the same turn detectable.
//
// StudioMessage 是 StudioConversation 中的一条消息。Seq 决定顺序并在对话内唯一，
// 使同一轮的重试写入可以被识别。
type StudioMessage struct {
	ID               string `gorm:"primaryKey;size:40"`
	ConversationID   string `gorm:"size:40;not null;uniqueIndex:uk_studio_messages_seq,priority:1"`
	TenantID         string `gorm:"size:40;not null"`
	UserID           string `gorm:"size:40;not null"`
	Seq              int64  `gorm:"not null;uniqueIndex:uk_studio_messages_seq,priority:2"`
	Role             string `gorm:"size:16;not null"`
	Content          string `gorm:"type:text;not null"`
	Reasoning        string `gorm:"type:text;not null"`
	Status           string `gorm:"size:16;not null"`
	Model            string `gorm:"size:128;not null"`
	PromptTokens     int64  `gorm:"not null"`
	CompletionTokens int64  `gorm:"not null"`
	ErrorCode        string `gorm:"size:64;not null"`
	// Attachments is a user message's files as a JSON array of
	// StudioAttachment, empty when it has none; see EncodeStudioAttachments.
	// Attachments 是用户消息的文件，为 StudioAttachment 的 JSON 数组，没有时为空；见
	// EncodeStudioAttachments。
	Attachments string    `gorm:"type:text;not null"`
	CreatedAt   time.Time `gorm:"not null"`
}

// TableName pins the table name. See Tenant.TableName in model.go.
//
// TableName 钉死表名，理由见 model.go 的 Tenant.TableName。
func (StudioMessage) TableName() string { return "studio_messages" }

// Kinds of a Studio message attachment: how the Gateway hands it to a model.
// Studio 消息附件的种类：Gateway 以何种方式把它交给模型。
const (
	StudioAttachmentImage = "image"
	StudioAttachmentPDF   = "pdf"
	StudioAttachmentText  = "text"
)

// StudioAttachment is one file of a user message. The bytes live in object
// storage under the conversation; this is what the message remembers.
// StudioAttachment 是用户消息的一个文件。字节存放在对象存储中该对话之下；这里是消息
// 记住的部分。
type StudioAttachment struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	ContentType string `json:"content_type"`
	Size        int64  `json:"size"`
	Kind        string `json:"kind"`
}

// EncodeStudioAttachments renders attachments for the Attachments column:
// empty for none.
// EncodeStudioAttachments 把附件渲染为 Attachments 列的值：没有时为空。
func EncodeStudioAttachments(attachments []StudioAttachment) string {
	if len(attachments) == 0 {
		return ""
	}
	raw, _ := json.Marshal(attachments)
	return string(raw)
}

// DecodeStudioAttachments reads the Attachments column. A value that does
// not parse reads as none rather than failing the whole history.
// DecodeStudioAttachments 读取 Attachments 列。无法解析的值视为没有附件，而不是让整段
// 历史读取失败。
func DecodeStudioAttachments(raw string) []StudioAttachment {
	if raw == "" {
		return nil
	}
	var out []StudioAttachment
	if json.Unmarshal([]byte(raw), &out) != nil {
		return nil
	}
	return out
}
