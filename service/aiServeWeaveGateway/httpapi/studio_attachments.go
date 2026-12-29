package httpapi

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"path"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"AIServeWeave/common/idgen"
	"AIServeWeave/common/objectstore"
)

// Studio conversation attachments: files a user message carries. Each is
// uploaded on its own before the send, stored in object storage under the
// conversation (the tenant's own storage when it has one, else the
// deployment's) and registered in the control plane's files table, so the
// Studio retention removes it. A send names the uploaded files; every turn
// after reads them again and sends them with the history, as images or as
// text read into the prompt.
//
// Studio 对话附件：用户消息携带的文件。每个文件在发送前单独上传，存放在对象存储中该对话之下
// （租户有自有存储时用它，否则用部署存储），并登记到控制面的 files 表，由 Studio 保留期清理。
// 发送时列出已上传的文件；之后每一轮都重新读取它们，随历史一并发送：图片作为图片，其余作为
// 读入提示的文本。

const (
	studioAttachmentPrefix = "satt_"
	// maxStudioAttachmentBytes matches the Agent's bound on one decoded
	// attachment and the Studio composer's own check.
	// maxStudioAttachmentBytes 与 Agent 对单个解码后附件的上限、Studio 输入框自己的检查一致。
	maxStudioAttachmentBytes = 20 << 20
	// maxStudioAttachmentsPerMessage matches the control plane's bound.
	// maxStudioAttachmentsPerMessage 与控制面的上限一致。
	maxStudioAttachmentsPerMessage = 10
	maxStudioAttachmentNameRunes   = 255
	fileKindAttachment             = "attachment"

	studioAttachmentImage = "image"
	studioAttachmentText  = "text"

	codeAttachmentUnsupported = "attachment_type_unsupported"
	codeAttachmentTooLarge    = "attachment_too_large"
	codeAttachmentNotFound    = "attachment_not_found"
	// codeImageUnsupported replaces a dispatch refusal when the history the
	// model was given holds an image: the likeliest reason by far.
	// codeImageUnsupported 在交给模型的历史含有图片时替换派发拒绝：这是最可能的原因。
	codeImageUnsupported = "image_unsupported"
	// codeGenerationUnsupported replaces a Chat refusal when the conversation
	// sets a temperature or output length, or the send an effort, and there
	// is no image.
	// codeGenerationUnsupported 在对话设置了温度或输出长度、或本次发送带思考强度，且没有
	// 图片时替换 Chat 的拒绝。
	codeGenerationUnsupported = "generation_unsupported"
)

// studioAttachmentType is how a file extension is accepted: its kind and the
// type declared for it.
// studioAttachmentType 说明一种扩展名如何被接受：它的种类与为它声明的类型。
type studioAttachmentType struct {
	kind        string
	contentType string
}

var studioAttachmentTypes = map[string]studioAttachmentType{
	".png":  {studioAttachmentImage, "image/png"},
	".jpg":  {studioAttachmentImage, "image/jpeg"},
	".jpeg": {studioAttachmentImage, "image/jpeg"},
	".gif":  {studioAttachmentImage, "image/gif"},
	".webp": {studioAttachmentImage, "image/webp"},
	".txt":  {studioAttachmentText, "text/plain; charset=utf-8"},
	".md":   {studioAttachmentText, "text/markdown; charset=utf-8"},
	".csv":  {studioAttachmentText, "text/csv; charset=utf-8"},
	".json": {studioAttachmentText, "application/json"},
}

// classifyAttachment judges a file by its name and first bytes: an image
// must sniff as the image its extension names, a text file must be UTF-8
// without NUL bytes. ok is false for anything else.
//
// classifyAttachment 按文件名与开头的字节判断文件：图片的嗅探结果必须与扩展名所指的图片一致，
// 文本文件必须是不含 NUL 字节的 UTF-8。其他情况 ok 为 false。
func classifyAttachment(name string, head []byte) (kind, contentType string, ok bool) {
	t, found := studioAttachmentTypes[strings.ToLower(path.Ext(name))]
	if !found || len(head) == 0 {
		return "", "", false
	}
	switch t.kind {
	case studioAttachmentImage:
		if sniffedMediaType(head) != t.contentType {
			return "", "", false
		}
	case studioAttachmentText:
		if bytes.IndexByte(head, 0) >= 0 || !validUTF8Prefix(head) {
			return "", "", false
		}
	}
	return t.kind, t.contentType, true
}

// validUTF8Prefix reports whether b is UTF-8 up to a character its end may
// have cut short.
// validUTF8Prefix 报告 b 是否为 UTF-8，末尾允许有一个被截断的字符。
func validUTF8Prefix(b []byte) bool {
	if utf8.Valid(b) {
		return true
	}
	// Only the start of a real character may be cut off, at most UTFMax-1 bytes.
	// 只允许截掉一个真实字符的开头部分，至多 UTFMax-1 个字节。
	for i := len(b) - 1; i >= 0 && i >= len(b)-(utf8.UTFMax-1); i-- {
		if utf8.RuneStart(b[i]) {
			return !utf8.FullRune(b[i:]) && utf8.Valid(b[:i])
		}
	}
	return false
}

// attachmentName is how a file is named in a message: its base name, without
// control characters, cut to maxStudioAttachmentNameRunes; empty when
// nothing is left.
//
// attachmentName 是文件在消息中的名称：取基本名，去掉控制字符，截到
// maxStudioAttachmentNameRunes 个字符；什么都不剩时为空。
func attachmentName(filename string) string {
	name := path.Base(strings.ReplaceAll(filename, `\`, "/"))
	if name == "." || name == "/" {
		return ""
	}
	name = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == utf8.RuneError {
			return -1
		}
		return r
	}, name))
	if runes := []rune(name); len(runes) > maxStudioAttachmentNameRunes {
		name = string(runes[:maxStudioAttachmentNameRunes])
	}
	return name
}

// cappedReader reads at most left bytes and fails past them, remembering
// that it did, so an upload over the bound stops instead of being stored.
// cappedReader 至多读取 left 个字节，超出时失败并记下这一点，使超限的上传中止而不是被存下。
type cappedReader struct {
	r        io.Reader
	left     int64
	exceeded bool
}

var errAttachmentTooLarge = errors.New("httpapi: attachment too large")

func (c *cappedReader) Read(p []byte) (int, error) {
	if c.left <= 0 {
		var one [1]byte
		if n, _ := c.r.Read(one[:]); n > 0 {
			c.exceeded = true
			return 0, errAttachmentTooLarge
		}
		return 0, io.EOF
	}
	if int64(len(p)) > c.left {
		p = p[:c.left]
	}
	n, err := c.r.Read(p)
	c.left -= int64(n)
	return n, err
}

// uploadAttachment implements POST /studio/v1/conversations/{id}/attachments:
// one multipart file part named "file", stored as a new attachment of the
// member's own conversation and answered with its description.
//
// uploadAttachment 实现 POST /studio/v1/conversations/{id}/attachments：一个名为 "file"
// 的 multipart 文件部分，存为成员自己对话的新附件，并以其描述作答。
func (s *studioConversations) uploadAttachment(w http.ResponseWriter, r *http.Request) {
	id, ok := conversationID(w, r)
	if !ok {
		return
	}
	owner := studioOwnerOf(r)
	if _, err := s.store.GetConversation(r.Context(), owner, id); err != nil {
		s.storeError(w, err)
		return
	}
	target, err := s.h.files.writer(r.Context(), owner.TenantID)
	if err != nil {
		writeStudioError(w, http.StatusServiceUnavailable, "storage_unavailable", "attachments cannot be stored right now")
		return
	}
	if target.backend == nil {
		writeStudioError(w, http.StatusServiceUnavailable, codeArtifactStorage, "this deployment has no storage for attachments")
		return
	}
	part, err := attachmentPart(r)
	if err != nil {
		writeStudioError(w, http.StatusBadRequest, "invalid_request", "send one file in a multipart part named file")
		return
	}
	defer part.Close()
	name := attachmentName(part.FileName())
	head := make([]byte, 512)
	n, err := io.ReadFull(part, head)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		writeStudioError(w, http.StatusBadRequest, "invalid_request", "the upload could not be read")
		return
	}
	head = head[:n]
	if name == "" || n == 0 {
		writeStudioError(w, http.StatusBadRequest, "invalid_request", "the file needs a name and content")
		return
	}
	kind, contentType, ok := classifyAttachment(name, head)
	if !ok {
		writeStudioError(w, http.StatusBadRequest, codeAttachmentUnsupported, "attach a png, jpg, gif or webp image, or a txt, md, csv or json text file")
		return
	}
	attachmentID := studioAttachmentPrefix + idgen.New()
	key, ok := studioArtifactKey(owner.TenantID, id, attachmentID)
	if !ok {
		writeStudioError(w, http.StatusNotFound, "not_found", "no such conversation")
		return
	}
	body := &cappedReader{r: io.MultiReader(bytes.NewReader(head), part), left: maxStudioAttachmentBytes}
	written, err := s.h.files.put(r.Context(), target, FileRecord{
		ID: attachmentID, TenantID: owner.TenantID, ObjectKey: key, BizType: fileBizStudioConversation, BizID: id,
		Kind: fileKindAttachment, Filename: name, ContentType: contentType,
	}, body, -1)
	if err != nil {
		if body.exceeded {
			writeStudioError(w, http.StatusRequestEntityTooLarge, codeAttachmentTooLarge, "an attachment may be at most 20 MiB")
			return
		}
		s.logger.Warn("storing a studio attachment failed", slog.String("conversation_id", id), slog.Any("error", err))
		writeStudioError(w, http.StatusServiceUnavailable, "storage_unavailable", "attachments cannot be stored right now")
		return
	}
	writeStudioJSON(w, http.StatusCreated, StudioAttachment{ID: attachmentID, Name: name, ContentType: contentType, Size: written.size, Kind: kind})
}

// attachmentPart is the request's first multipart part named "file" that
// carries a file name.
// attachmentPart 是请求中第一个名为 "file" 且带文件名的 multipart 部分。
func attachmentPart(r *http.Request) (*multipart.Part, error) {
	reader, err := r.MultipartReader()
	if err != nil {
		return nil, err
	}
	for {
		part, err := reader.NextPart()
		if err != nil {
			return nil, err
		}
		if part.FormName() == "file" && part.FileName() != "" {
			return part, nil
		}
		part.Close()
	}
}

// attachment implements GET /studio/v1/conversations/{id}/attachments/{attachment_id}:
// one file of the member's own conversation. The body is the tenant's file
// served from Studio's origin, so it is never sniffed or run as a document;
// an image is declared as one, inline, so it can be previewed, anything else
// is a download. The optional name query names the download.
//
// attachment 实现 GET /studio/v1/conversations/{id}/attachments/{attachment_id}：成员自己
// 对话中的一个文件。响应体是经 Studio 来源提供的租户文件，因此不得被嗅探或作为文档执行；
// 图片按图片类型内联声明以便预览，其他一律作为下载。可选的 name 查询参数为下载命名。
func (s *studioConversations) attachment(w http.ResponseWriter, r *http.Request) {
	id, ok := conversationID(w, r)
	if !ok {
		return
	}
	attachmentID := r.PathValue("attachment_id")
	owner := studioOwnerOf(r)
	key, keyOK := studioArtifactKey(owner.TenantID, id, attachmentID)
	if !validStudioID(attachmentID, studioAttachmentPrefix) || !keyOK || !s.h.files.hasAny(owner.TenantID) {
		writeStudioError(w, http.StatusNotFound, codeAttachmentNotFound, "no such attachment")
		return
	}
	if _, err := s.store.GetConversation(r.Context(), owner, id); err != nil {
		s.storeError(w, err)
		return
	}
	body, info, err := s.h.files.open(r.Context(), owner.TenantID, key)
	if err != nil {
		if errors.Is(err, objectstore.ErrNotFound) {
			writeStudioError(w, http.StatusNotFound, codeAttachmentNotFound, "no such attachment")
			return
		}
		s.logger.Warn("reading a studio attachment failed", slog.String("conversation_id", id), slog.Any("error", err))
		writeStudioError(w, http.StatusServiceUnavailable, "storage_unavailable", "the attachment cannot be read right now")
		return
	}
	defer body.Close()
	head := make([]byte, 512)
	n, _ := io.ReadFull(body, head)
	head = head[:n]
	contentType := sniffedMediaType(head)
	disposition := "attachment"
	if strings.HasPrefix(contentType, "image/") {
		disposition = "inline"
	} else {
		contentType = "application/octet-stream"
	}
	name := safeFilename(r.URL.Query().Get("name"))
	if name == "" {
		name = attachmentID
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "sandbox")
	// An attachment id is never reused, so its bytes never change.
	// 附件 id 从不复用，其字节因此不会变化。
	w.Header().Set("Cache-Control", "private, max-age=86400, immutable")
	w.Header().Set("Content-Type", contentType)
	if info.Size >= 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(info.Size, 10))
	}
	w.Header().Set("Content-Disposition", disposition+`; filename="`+name+`"`)
	if _, err := io.Copy(w, io.MultiReader(bytes.NewReader(head), body)); err != nil {
		s.logger.Warn("streaming a studio attachment failed", slog.String("conversation_id", id), slog.Any("error", err))
	}
}

// studioAttachmentRef is how a send names an uploaded file.
// studioAttachmentRef 是发送请求中指代已上传文件的方式。
type studioAttachmentRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// resolveAttachments checks the files a send names, reading each one's first
// bytes again rather than trusting the upload's answer, and describes them
// for the message. A refusal answers with status and code.
//
// resolveAttachments 检查发送请求列出的文件：重新读取每个文件开头的字节，而不是信任上传时
// 的应答，并为消息描述它们。拒绝时以 status 与 code 作答。
func (s *studioConversations) resolveAttachments(ctx context.Context, owner StudioOwner, conversationID string, refs []studioAttachmentRef) ([]StudioAttachment, int, string) {
	if len(refs) == 0 {
		return nil, 0, ""
	}
	if len(refs) > maxStudioAttachmentsPerMessage {
		return nil, http.StatusBadRequest, "invalid_request"
	}
	if !s.h.files.hasAny(owner.TenantID) {
		return nil, http.StatusServiceUnavailable, codeArtifactStorage
	}
	out := make([]StudioAttachment, 0, len(refs))
	seen := make(map[string]bool, len(refs))
	for _, ref := range refs {
		name := attachmentName(ref.Name)
		key, ok := studioArtifactKey(owner.TenantID, conversationID, ref.ID)
		if !validStudioID(ref.ID, studioAttachmentPrefix) || !ok || seen[ref.ID] || name == "" {
			return nil, http.StatusBadRequest, "invalid_request"
		}
		seen[ref.ID] = true
		body, info, err := s.h.files.open(ctx, owner.TenantID, key)
		if err != nil {
			if errors.Is(err, objectstore.ErrNotFound) {
				return nil, http.StatusBadRequest, codeAttachmentNotFound
			}
			s.logger.Warn("reading a studio attachment failed", slog.String("conversation_id", conversationID), slog.Any("error", err))
			return nil, http.StatusServiceUnavailable, "storage_unavailable"
		}
		head := make([]byte, 512)
		n, _ := io.ReadFull(body, head)
		body.Close()
		kind, contentType, ok := classifyAttachment(name, head[:n])
		if !ok {
			return nil, http.StatusBadRequest, codeAttachmentUnsupported
		}
		out = append(out, StudioAttachment{ID: ref.ID, Name: name, ContentType: contentType, Size: max(info.Size, 0), Kind: kind})
	}
	return out, 0, ""
}

// attachmentParts reads the files of every user message in history that has
// any and returns, by message id, the content parts that message is sent as:
// its files in order, then its text. A file no longer stored (past the
// retention) becomes a note saying so; a storage failure fails the turn.
//
// attachmentParts 读取 history 中每条带文件的用户消息的文件，按消息 id 返回该消息要发送的
// 内容片段：先按顺序放文件，再放文字。已不在存储中的文件（超过保留期）变为一段说明；存储
// 故障使本轮失败。
func (s *studioConversations) attachmentParts(ctx context.Context, tenantID, conversationID string, history []StudioMessage) (map[string][]any, error) {
	var out map[string][]any
	for _, m := range history {
		if m.Role != studioRoleUser || len(m.Attachments) == 0 {
			continue
		}
		parts := make([]any, 0, len(m.Attachments)+1)
		for _, a := range m.Attachments {
			data, err := s.readAttachment(ctx, tenantID, conversationID, a.ID)
			switch {
			case errors.Is(err, objectstore.ErrNotFound):
				parts = append(parts, textPart(fmt.Sprintf("（附件「%s」已过期，无法读取。）", a.Name)))
				continue
			case err != nil:
				return nil, err
			}
			switch a.Kind {
			case studioAttachmentImage:
				url := "data:" + a.ContentType + ";base64," + base64.StdEncoding.EncodeToString(data)
				parts = append(parts, map[string]any{"type": "image_url", "image_url": map[string]string{"url": url}})
			case studioAttachmentText:
				parts = append(parts, textPart(attachmentText(a.Name, data)))
			default:
				parts = append(parts, textPart(fmt.Sprintf("（附件「%s」的类型无法发送给模型。）", a.Name)))
			}
		}
		if strings.TrimSpace(m.Content) != "" {
			parts = append(parts, textPart(m.Content))
		}
		if out == nil {
			out = map[string][]any{}
		}
		out[m.ID] = parts
	}
	return out, nil
}

func textPart(text string) map[string]string {
	return map[string]string{"type": "text", "text": text}
}

// readAttachment reads one stored attachment whole.
// readAttachment 完整读取一个已存储的附件。
func (s *studioConversations) readAttachment(ctx context.Context, tenantID, conversationID, attachmentID string) ([]byte, error) {
	key, ok := studioArtifactKey(tenantID, conversationID, attachmentID)
	if !ok || !s.h.files.hasAny(tenantID) {
		return nil, objectstore.ErrNotFound
	}
	body, _, err := s.h.files.open(ctx, tenantID, key)
	if err != nil {
		return nil, err
	}
	defer body.Close()
	return io.ReadAll(io.LimitReader(body, maxStudioAttachmentBytes))
}

// attachmentText puts a text file into the prompt: its name, then its
// content in a code fence longer than any backtick run inside it, so the
// file cannot close the fence early.
//
// attachmentText 把文本文件放进提示：先是文件名，然后是放在代码围栏中的内容。围栏比内容里
// 任何一串反引号都长，使文件无法提前闭合围栏。
func attachmentText(name string, data []byte) string {
	content := strings.ToValidUTF8(string(data), "�")
	longest, run := 0, 0
	for _, r := range content {
		if r == '`' {
			run++
			longest = max(longest, run)
		} else {
			run = 0
		}
	}
	fence := strings.Repeat("`", max(3, longest+1))
	lang := strings.TrimPrefix(strings.ToLower(path.Ext(name)), ".")
	if lang == "txt" {
		lang = ""
	}
	if !strings.HasSuffix(content, "\n") {
		content += "\n"
	}
	return "附件「" + name + "」：\n" + fence + lang + "\n" + content + fence
}

// historyHasImage reports whether any user message in history carries an
// image.
// historyHasImage 报告 history 中是否有用户消息带图片。
func historyHasImage(history []StudioMessage) bool {
	for _, m := range history {
		for _, a := range m.Attachments {
			if a.Kind == studioAttachmentImage {
				return true
			}
		}
	}
	return false
}
