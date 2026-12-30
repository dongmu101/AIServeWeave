package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"AIServeWeave/common/collab"
	"AIServeWeave/common/idgen"
	"AIServeWeave/common/objectstore"
	"AIServeWeave/common/runtime"
)

const (
	maxCollabBodyBytes = 256 << 10
	collabHistoryPage  = 200
	// collabWatchEvery is how often an open room page is brought up to date,
	// and collabWatchIdle how often one whose room is at rest.
	// collabWatchEvery 是打开的房间页面更新的间隔，collabWatchIdle 是房间静止时的间隔。
	collabWatchEvery = time.Second
	collabWatchIdle  = 3 * time.Second
	// collabWatchLimit ends a stream so the page signs in again: the session
	// is checked only when a stream opens.
	// collabWatchLimit 让流到时结束，使页面重新鉴权：会话只在流打开时检查。
	collabWatchLimit   = 10 * time.Minute
	collabWatchPerUser = 20

	collabStreamSuffix = "/stream"
	collabPathPrefix   = "/studio/v1/collab/"
)

// studioCollab serves collaboration rooms to Studio.
// studioCollab 向 Studio 提供协作房间。
type studioCollab struct {
	h      *handlers
	store  StudioCollabStore
	runner *collabRunner
	logger *slog.Logger

	mu       sync.Mutex
	watching map[StudioOwner]int
}

func (h *handlers) mountStudioCollab(mux *http.ServeMux, store StudioCollabStore, runner *collabRunner, logger *slog.Logger) {
	s := &studioCollab{h: h, store: store, runner: runner, logger: logger, watching: map[StudioOwner]int{}}
	const room = "/studio/v1/collab/rooms/{id}"
	mux.HandleFunc("GET /studio/v1/collab/models", s.models)
	mux.HandleFunc("GET /studio/v1/collab/rooms", s.list)
	mux.HandleFunc("POST /studio/v1/collab/rooms", s.create)
	mux.HandleFunc("GET "+room, s.get)
	mux.HandleFunc("DELETE "+room, s.delete)
	mux.HandleFunc("GET "+room+"/events", s.history)
	mux.HandleFunc("GET "+room+collabStreamSuffix, s.watch)
	mux.HandleFunc("POST "+room+"/messages", s.command(collab.CommandMessage))
	mux.HandleFunc("POST "+room+"/tasks", s.command(collab.CommandAddTask))
	mux.HandleFunc("POST "+room+"/tasks/{number}/retry", s.command(collab.CommandRetryTask))
	mux.HandleFunc("POST "+room+"/members/retry", s.command(collab.CommandRetryMember))
	mux.HandleFunc("POST "+room+"/pause", s.command(collab.CommandPause))
	mux.HandleFunc("POST "+room+"/resume", s.command(collab.CommandResume))
	mux.HandleFunc("POST "+room+"/files", s.upload)
	mux.HandleFunc("GET "+room+"/files/{file}", s.download)
}

// isCollabStream reports whether r watches a room. It is kept out of the
// tenant's concurrency limit: an open page would otherwise hold the slot the
// room's own turns wait for.
//
// isCollabStream 报告 r 是否在观察房间。它不计入租户的并发上限，否则打开的页面会占住房间自己
// 的回合所等待的名额。
func isCollabStream(r *http.Request) bool {
	return r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, collabPathPrefix) && strings.HasSuffix(r.URL.Path, collabStreamSuffix)
}

type collabRoomJSON struct {
	ID         string            `json:"id"`
	Name       string            `json:"name"`
	Goal       string            `json:"goal"`
	Status     collab.RoomStatus `json:"status"`
	Reason     string            `json:"reason,omitempty"`
	TokenLimit int64             `json:"token_limit"`
	TokensUsed int64             `json:"tokens_used"`
	Reviewer   string            `json:"reviewer,omitempty"`
	Seq        int64             `json:"seq"`
	Version    int64             `json:"version"`
	CreatedAt  time.Time         `json:"created_at"`
	UpdatedAt  time.Time         `json:"updated_at"`
}

func renderCollabRoom(r collab.Room) collabRoomJSON {
	return collabRoomJSON{ID: r.ID, Name: r.Name, Goal: r.Goal, Status: r.Status, Reason: r.Reason, TokenLimit: r.TokenLimit, TokensUsed: r.TokensUsed,
		Reviewer: r.Reviewer, Seq: r.Seq, Version: r.Version, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt}
}

// Member states as Studio shows them.
// Studio 展示的成员状态。
const (
	collabMemberIdle    = "idle"
	collabMemberQueued  = "queued"
	collabMemberWorking = "working"
	collabMemberAsking  = "asking"
	collabMemberStopped = "stopped"
)

type collabMemberJSON struct {
	Name   string `json:"name"`
	Role   string `json:"role"`
	Model  string `json:"model"`
	Status string `json:"status"`
	// Error is why it stopped, or why its queued turn could not start yet.
	// Error 是它停下的原因，或其排队的回合尚未能开始的原因。
	Error string `json:"error,omitempty"`
	// CodeFile is its newest code, as a git bundle.
	// CodeFile 是它最新的代码，为 git bundle。
	CodeFile string `json:"code_file,omitempty"`
}

type collabStateJSON struct {
	Room    collabRoomJSON     `json:"room"`
	Members []collabMemberJSON `json:"members"`
	Tasks   []collab.Task      `json:"tasks"`
}

func renderCollabState(st collab.State) collabStateJSON {
	out := collabStateJSON{Room: renderCollabRoom(st.Room), Members: make([]collabMemberJSON, 0, len(st.Members)), Tasks: st.Tasks}
	if out.Tasks == nil {
		out.Tasks = []collab.Task{}
	}
	for _, m := range st.Members {
		v := collabMemberJSON{Name: m.Name, Role: m.Role, Model: m.Model, Status: collabMemberIdle, CodeFile: m.CodeFile}
		switch {
		case m.Stall != "":
			v.Status, v.Error = collabMemberStopped, m.Stall
		case m.Asking:
			v.Status = collabMemberAsking
		}
		for _, t := range st.Turns {
			if t.Member == m.Name {
				if v.Status = collabMemberQueued; t.Status == collab.TurnRunning {
					v.Status = collabMemberWorking
				}
				v.Error = t.ErrorCode
			}
		}
		out.Members = append(out.Members, v)
	}
	return out
}

func (s *studioCollab) storeError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrStudioNotFound):
		writeStudioError(w, http.StatusNotFound, "not_found", "no such room, member or task")
	case errors.Is(err, ErrStudioLimit):
		writeStudioError(w, http.StatusConflict, "limit_reached", "the room limit is reached")
	case errors.Is(err, collab.ErrStale):
		writeStudioError(w, http.StatusConflict, "task_changed", "the task changed meanwhile; look at it again")
	case errors.Is(err, collab.ErrState):
		writeStudioError(w, http.StatusConflict, "room_state", "this is not possible in the room's current state")
	case errors.Is(err, ErrStudioInvalid):
		writeStudioError(w, http.StatusBadRequest, "invalid_request", "the request is not valid")
	default:
		s.logger.Error("collaboration room storage is unavailable", slog.Any("error", err))
		writeStudioError(w, http.StatusServiceUnavailable, "storage_unavailable", "rooms cannot be reached right now")
	}
}

func (s *studioCollab) roomID(w http.ResponseWriter, r *http.Request) (string, bool) {
	return pathID(w, r, collab.PrefixRoom, "room")
}

func decodeCollab(w http.ResponseWriter, r *http.Request, out any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxCollabBodyBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(out); err != nil && !errors.Is(err, io.EOF) {
		writeStudioError(w, http.StatusBadRequest, "invalid_request", "the request body is not valid")
		return false
	}
	return true
}

// deniedText applies the deployment's content policy to what the user writes
// into a room, where it reaches a model later and not through this request.
//
// deniedText 对用户写入房间的内容执行部署的内容策略；它稍后才会到达模型，而不是经由本请求。
func (s *studioCollab) deniedText(w http.ResponseWriter, r *http.Request, texts ...string) bool {
	if !s.h.denied(r, []runtime.ChatMessage{{Role: "user", Content: strings.Join(texts, "\n")}}) {
		return false
	}
	writeStudioError(w, http.StatusForbidden, "content_policy_violation", moderationMessage)
	return true
}

// models implements GET /studio/v1/collab/models: the models a member can use.
// models 实现 GET /studio/v1/collab/models：成员可用的模型。
func (s *studioCollab) models(w http.ResponseWriter, r *http.Request) {
	out := studioModelsJSON{Data: []studioModelJSON{}}
	for _, m := range s.h.sched.Models(r.Context()) {
		if len(s.h.sched.AgentCandidates(r.Context(), m.ID)) == 0 {
			continue
		}
		name := m.DisplayName
		if name == "" {
			name = m.ID
		}
		out.Data = append(out.Data, studioModelJSON{ID: m.ID, Name: name})
	}
	writeStudioJSON(w, http.StatusOK, out)
}

func (s *studioCollab) list(w http.ResponseWriter, r *http.Request) {
	rooms, err := s.store.ListRooms(r.Context(), studioOwnerOf(r))
	if err != nil {
		s.storeError(w, err)
		return
	}
	out := struct {
		Data []collabRoomJSON `json:"data"`
	}{Data: make([]collabRoomJSON, 0, len(rooms))}
	for _, room := range rooms {
		out.Data = append(out.Data, renderCollabRoom(room))
	}
	writeStudioJSON(w, http.StatusOK, out)
}

func (s *studioCollab) create(w http.ResponseWriter, r *http.Request) {
	var body collab.Create
	if !decodeCollab(w, r, &body) {
		return
	}
	texts := []string{body.Name, body.Goal}
	for _, m := range body.Members {
		texts = append(texts, m.Role)
		if len(s.h.sched.AgentCandidates(r.Context(), m.Model)) == 0 {
			writeStudioError(w, http.StatusBadRequest, "model_unavailable", "a member's model cannot take part in a room right now")
			return
		}
	}
	if s.deniedText(w, r, texts...) {
		return
	}
	st, err := s.store.CreateRoom(r.Context(), studioOwnerOf(r), body)
	if err != nil {
		s.storeError(w, err)
		return
	}
	s.runner.kick()
	writeStudioJSON(w, http.StatusCreated, renderCollabState(st))
}

func (s *studioCollab) get(w http.ResponseWriter, r *http.Request) {
	id, ok := s.roomID(w, r)
	if !ok {
		return
	}
	st, err := s.store.GetRoom(r.Context(), studioOwnerOf(r), id)
	if err != nil {
		s.storeError(w, err)
		return
	}
	writeStudioJSON(w, http.StatusOK, renderCollabState(st))
}

func (s *studioCollab) delete(w http.ResponseWriter, r *http.Request) {
	id, ok := s.roomID(w, r)
	if !ok {
		return
	}
	if err := s.store.DeleteRoom(r.Context(), studioOwnerOf(r), id); err != nil {
		s.storeError(w, err)
		return
	}
	s.runner.stopRoom(id)
	w.WriteHeader(http.StatusNoContent)
}

// history implements GET …/events: the page of events before before, or the
// newest ones.
//
// history 实现 GET …/events：before 之前的一页事件，或最新的事件。
func (s *studioCollab) history(w http.ResponseWriter, r *http.Request) {
	id, ok := s.roomID(w, r)
	if !ok {
		return
	}
	var before int64
	if v := r.URL.Query().Get("before"); v != "" {
		var err error
		if before, err = strconv.ParseInt(v, 10, 64); err != nil || before <= 0 {
			writeStudioError(w, http.StatusBadRequest, "invalid_request", "before is not valid")
			return
		}
	}
	line, err := s.store.RoomEvents(r.Context(), studioOwnerOf(r), id, -1, before, collabHistoryPage)
	if err != nil {
		s.storeError(w, err)
		return
	}
	writeStudioJSON(w, http.StatusOK, line)
}

// command handles the POST endpoints that act on a room, each allowing only
// its own fields.
//
// command 处理作用于房间的各个 POST 端点，每个端点只接受自己的字段。
func (s *studioCollab) command(kind collab.CommandType) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := s.roomID(w, r)
		if !ok {
			return
		}
		c := collab.Command{Type: kind}
		var body any
		switch kind {
		case collab.CommandMessage:
			body = &struct {
				To   *string `json:"to"`
				Text *string `json:"text"`
			}{&c.To, &c.Text}
		case collab.CommandAddTask:
			body = &struct {
				Title     *string `json:"title"`
				Text      *string `json:"text"`
				To        *string `json:"to"`
				DependsOn *[]int  `json:"depends_on"`
			}{&c.Title, &c.Text, &c.To, &c.DependsOn}
		case collab.CommandRetryTask:
			number, err := strconv.Atoi(r.PathValue("number"))
			if err != nil || number <= 0 {
				writeStudioError(w, http.StatusNotFound, "not_found", "no such task")
				return
			}
			c.Task = number
			body = &struct {
				To      *string `json:"to"`
				Text    *string `json:"text"`
				Version *int64  `json:"version"`
			}{&c.To, &c.Text, &c.Version}
		case collab.CommandRetryMember:
			// In the body rather than the path: a member's name may be in any
			// script.
			// 放在请求体而不是路径中：成员名可以使用任何文字。
			body = &struct {
				Member *string `json:"member"`
				Move   *bool   `json:"move"`
			}{&c.To, &c.Move}
		case collab.CommandPause:
			body = &struct {
				Stop *bool `json:"stop"`
			}{&c.Stop}
		case collab.CommandResume:
			body = &struct {
				TokenLimit *int64 `json:"token_limit"`
			}{&c.TokenLimit}
		}
		if !decodeCollab(w, r, body) || (c.Text != "" || c.Title != "") && s.deniedText(w, r, c.Title, c.Text) {
			return
		}
		if s.apply(w, r, id, c, http.StatusOK) != nil {
			return
		}
		if c.Stop {
			s.runner.stopRoom(id)
		}
	}
}

func (s *studioCollab) apply(w http.ResponseWriter, r *http.Request, id string, c collab.Command, status int) error {
	st, err := s.store.CommandRoom(r.Context(), studioOwnerOf(r), id, c)
	if err != nil {
		s.storeError(w, err)
		return err
	}
	s.runner.kick()
	writeStudioJSON(w, status, renderCollabState(st))
	return nil
}

// upload implements POST …/files: one multipart part named "file", with the
// recipient in the to query parameter. A .bundle is code and arrives as the
// sender's branches; anything else lands in the inbox.
//
// upload 实现 POST …/files：一个名为 "file" 的 multipart 部分，接收者放在 to 查询参数中。
// .bundle 是代码，以发送者的分支出现；其他文件放进收件目录。
func (s *studioCollab) upload(w http.ResponseWriter, r *http.Request) {
	id, ok := s.roomID(w, r)
	if !ok {
		return
	}
	owner := studioOwnerOf(r)
	c := collab.Command{Type: collab.CommandFile, To: r.URL.Query().Get("to")}
	// Before the bytes are taken in: whose room it is.
	// 在接收字节之前先确认房间归属。
	if _, err := s.store.RoomEvents(r.Context(), owner, id, 0, 1, 1); err != nil {
		s.storeError(w, err)
		return
	}
	target, err := s.h.files.writer(r.Context(), owner.TenantID)
	if err != nil {
		writeStudioError(w, http.StatusServiceUnavailable, "storage_unavailable", "files cannot be stored right now")
		return
	}
	if target.backend == nil {
		writeStudioError(w, http.StatusServiceUnavailable, codeArtifactStorage, "this deployment has no storage for files")
		return
	}
	part, err := attachmentPart(r)
	if err != nil {
		writeStudioError(w, http.StatusBadRequest, "invalid_request", "send one file in a multipart part named file")
		return
	}
	defer part.Close()
	f := collab.File{ID: collab.PrefixFile + idgen.New(), Name: truncateUTF8(attachmentName(part.FileName()), 255), Kind: collab.FileAttachment}
	if strings.EqualFold(path.Ext(f.Name), ".bundle") {
		f.Kind = collab.FileBundle
	}
	key, ok := studioArtifactKey(owner.TenantID, id, f.ID)
	if !ok || f.Name == "" || f.Name == "." || f.Name == ".." {
		writeStudioError(w, http.StatusBadRequest, "invalid_request", "the file needs a name")
		return
	}
	body := &cappedReader{r: part, left: collab.MaxFileBytes}
	written, err := s.h.files.put(r.Context(), target, FileRecord{ID: f.ID, TenantID: owner.TenantID, ObjectKey: key, BizType: fileBizCollabRoom, BizID: id,
		Kind: f.Kind, Filename: f.Name, ContentType: "application/octet-stream"}, body, -1)
	if err != nil {
		if body.exceeded {
			writeStudioError(w, http.StatusRequestEntityTooLarge, codeAttachmentTooLarge, "a file may be at most 64 MiB")
			return
		}
		s.logger.Warn("storing a room's file failed", slog.String("room_id", id), slog.Any("error", err))
		writeStudioError(w, http.StatusServiceUnavailable, "storage_unavailable", "files cannot be stored right now")
		return
	}
	f.Size, f.SHA256 = written.size, written.sha256Hex
	c.File = &f
	if s.apply(w, r, id, c, http.StatusCreated) != nil {
		s.h.files.remove(r.Context(), target, f.ID, key)
	}
}

// download implements GET …/files/{file}: always a download, whatever the
// file is, since members and the user's own archives are not trusted to be
// shown in Studio's origin.
//
// download 实现 GET …/files/{file}：无论文件是什么都作为下载，因为不能信任成员或用户归档的
// 内容在 Studio 的来源下展示。
func (s *studioCollab) download(w http.ResponseWriter, r *http.Request) {
	id, ok := s.roomID(w, r)
	if !ok {
		return
	}
	owner, fileID := studioOwnerOf(r), r.PathValue("file")
	key, keyOK := studioArtifactKey(owner.TenantID, id, fileID)
	if !validStudioID(fileID, collab.PrefixFile) || !keyOK {
		writeStudioError(w, http.StatusNotFound, "not_found", "no such file")
		return
	}
	if _, err := s.store.RoomEvents(r.Context(), owner, id, 0, 1, 1); err != nil {
		s.storeError(w, err)
		return
	}
	body, info, err := s.h.files.open(r.Context(), owner.TenantID, key)
	if errors.Is(err, objectstore.ErrNotFound) {
		writeStudioError(w, http.StatusNotFound, "not_found", "no such file")
		return
	}
	if err != nil {
		s.logger.Warn("reading a room's file failed", slog.String("room_id", id), slog.Any("error", err))
		writeStudioError(w, http.StatusServiceUnavailable, "storage_unavailable", "the file cannot be read right now")
		return
	}
	defer body.Close()
	name := safeFilename(r.URL.Query().Get("name"))
	if name == "" {
		name = fileID
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "sandbox")
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Content-Type", "application/octet-stream")
	// A name in any script needs the encoded form; FormatMediaType picks it.
	// 使用其他文字的文件名需要编码形式，由 FormatMediaType 选择。
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	if info.Size >= 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(info.Size, 10))
	}
	if _, err := io.Copy(w, body); err != nil {
		s.logger.Warn("streaming a room's file failed", slog.String("room_id", id), slog.Any("error", err))
	}
}

// watch implements GET …/stream. It opens with a room frame and an events
// frame, then sends a room frame whenever the room changed, an events frame
// for new events and a text frame as a turn running on this replica writes.
// Rooms change on any replica, so the stream follows the control plane rather
// than this process.
//
// watch 实现 GET …/stream。先发送一个 room 帧与一个 events 帧；之后房间变化时发送 room 帧，
// 有新事件时发送 events 帧，在本副本运行的回合写出内容时发送 text 帧。房间可能在任何副本上
// 变化，因此流跟随控制面，而不是本进程。
func (s *studioCollab) watch(w http.ResponseWriter, r *http.Request) {
	id, ok := s.roomID(w, r)
	if !ok {
		return
	}
	owner := studioOwnerOf(r)
	s.mu.Lock()
	full := s.watching[owner] >= collabWatchPerUser
	if !full {
		s.watching[owner]++
	}
	s.mu.Unlock()
	if full {
		writeStudioError(w, http.StatusTooManyRequests, "too_many_streams", "too many room pages are open")
		return
	}
	defer func() {
		s.mu.Lock()
		if s.watching[owner]--; s.watching[owner] == 0 {
			delete(s.watching, owner)
		}
		s.mu.Unlock()
	}()
	ctx := r.Context()
	line, err := s.store.RoomEvents(ctx, owner, id, -1, 0, collabHistoryPage)
	if err != nil {
		s.storeError(w, err)
		return
	}
	st, err := s.store.GetRoom(ctx, owner, id)
	if err != nil {
		s.storeError(w, err)
		return
	}
	out := openStudioStream(w)
	out.emit("room", renderCollabState(st))
	out.emit("events", line)
	sent := map[string]int{}
	quiet := time.Now()
	for end := time.Now().Add(collabWatchLimit); !out.gone && time.Now().Before(end); {
		for _, l := range s.runner.liveIn(id) {
			if text := l.String(); len(text) > sent[l.turn] {
				out.emit("text", map[string]any{"turn_id": l.turn, "member": l.member, "offset": sent[l.turn], "text": text[sent[l.turn]:]})
				sent[l.turn], quiet = len(text), time.Now()
			}
		}
		wait := collabWatchEvery
		if st.Room.Status != collab.RoomActive && len(st.Turns) == 0 {
			wait = collabWatchIdle
		}
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			return
		case <-s.runner.ctx.Done():
			return
		}
		next, err := s.store.RoomEvents(ctx, owner, id, line.Seq, 0, collabHistoryPage)
		switch {
		case errors.Is(err, ErrStudioNotFound):
			out.emit("deleted", struct{}{})
			return
		case err != nil:
			out.comment("unavailable")
			continue
		}
		if len(next.Events) > 0 {
			// The page may hold fewer events than there are: go on from the
			// last one sent.
			// 一页可能少于全部事件：从最后发送的一条继续。
			next.Seq = next.Events[len(next.Events)-1].Seq
			out.emit("events", next)
		}
		if next.Version != st.Room.Version {
			if fresh, err := s.store.GetRoom(ctx, owner, id); err == nil {
				st = fresh
				out.emit("room", renderCollabState(st))
				quiet = time.Now()
			}
		}
		line = next
		if time.Since(quiet) > studioKeepAlive {
			out.comment("keep-alive")
			quiet = time.Now()
		}
	}
}
