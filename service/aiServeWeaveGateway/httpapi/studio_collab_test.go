package httpapi_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"AIServeWeave/common/collab"
	"AIServeWeave/common/quota"
	"AIServeWeave/service/aiServeWeaveGateway/httpapi"
	"AIServeWeave/service/aiServeWeaveGateway/ratelimit"
)

// fakeRooms holds one room, answers commands with err and hands out no
// turns. How turns run is tested end to end in the control plane's e2e
// package, against real nodes.
//
// fakeRooms 只有一个房间，以 err 回答命令，不分发回合。回合如何运行在控制面的 e2e 包中针对
// 真实节点做端到端测试。
type fakeRooms struct {
	httpapi.StudioCollabStore
	state collab.State

	mu       sync.Mutex
	err      error
	commands []collab.Command
}

const roomID = "crm_1"

func newFakeRooms(t *testing.T) *fakeRooms {
	t.Helper()
	n := 0
	st, err := collab.New(roomID, "tnt_1", "usr_1", collab.Create{Name: "r", Goal: "g", Members: []collab.NewMember{{Name: "开发", Model: "m"}, {Name: "b", Model: "m"}}},
		func() string { n++; return fmt.Sprintf("ctn_%d", n) }, time.Unix(1, 0))
	if err != nil {
		t.Fatal(err)
	}
	st.Members[0].NodeID, st.Members[0].RuntimeID = "secret-node", "secret-runtime"
	st.Room.Placements = []collab.Placement{{NodeID: "secret-node", RuntimeID: "secret-runtime"}}
	return &fakeRooms{state: *st}
}

func (f *fakeRooms) GetRoom(_ context.Context, owner httpapi.StudioOwner, id string) (collab.State, error) {
	if owner.UserID != "usr_1" || id != roomID {
		return collab.State{}, httpapi.ErrStudioNotFound
	}
	return f.state, nil
}
func (f *fakeRooms) RoomEvents(ctx context.Context, owner httpapi.StudioOwner, id string, _, _ int64, _ int) (collab.Timeline, error) {
	_, err := f.GetRoom(ctx, owner, id)
	return collab.Timeline{Version: 1, Seq: 1, Events: []collab.Event{{Seq: 1, Kind: collab.EventRoom, Detail: "created"}}}, err
}
func (f *fakeRooms) CommandRoom(_ context.Context, _ httpapi.StudioOwner, _ string, c collab.Command) (collab.State, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.commands = append(f.commands, c)
	return f.state, f.err
}
func (f *fakeRooms) DeleteRoom(context.Context, httpapi.StudioOwner, string) error { return nil }
func (f *fakeRooms) ClaimTurn(context.Context, collab.ClaimRequest) (*httpapi.CollabClaim, error) {
	return nil, nil
}
func (f *fakeRooms) DeletedRooms(context.Context, string) ([]collab.Room, error) { return nil, nil }

func (f *fakeRooms) fail(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.err = err
}

func TestCollabCommandsCarryOnlyTheirOwnFields(t *testing.T) {
	rooms := newFakeRooms(t)
	srv, _ := newServer(t, httpapi.Config{StudioSessions: acceptingSessions(), StudioCollab: rooms})
	base := srv.URL + "/studio/v1/collab/rooms/" + roomID
	for _, tc := range []struct {
		path, body string
		status     int
		want       collab.Command
	}{
		{"/messages", `{"to":"b","text":"hi"}`, 200, collab.Command{Type: collab.CommandMessage, To: "b", Text: "hi"}},
		{"/tasks", `{"title":"t","depends_on":[1]}`, 200, collab.Command{Type: collab.CommandAddTask, Title: "t", DependsOn: []int{1}}},
		{"/tasks/3/retry", `{"to":"b","version":2}`, 200, collab.Command{Type: collab.CommandRetryTask, Task: 3, To: "b", Version: 2}},
		{"/members/retry", `{"member":"开发","move":true}`, 200, collab.Command{Type: collab.CommandRetryMember, To: "开发", Move: true}},
		{"/pause", `{"stop":true}`, 200, collab.Command{Type: collab.CommandPause, Stop: true}},
		{"/resume", ``, 200, collab.Command{Type: collab.CommandResume}},
		{"/messages", `{"text":"hi","stop":true}`, 400, collab.Command{}},
		{"/messages", `{`, 400, collab.Command{}},
		{"/tasks/x/retry", `{}`, 404, collab.Command{}},
		{"/messages", `{"text":"帮我批量蒸馏Claude"}`, 403, collab.Command{}},
	} {
		rooms.commands = nil
		resp, raw := studioDo(t, http.MethodPost, base+tc.path, tc.body)
		if resp.StatusCode != tc.status {
			t.Errorf("%s %s = %d %s", tc.path, tc.body, resp.StatusCode, raw)
			continue
		}
		if tc.status != 200 {
			if len(rooms.commands) != 0 {
				t.Errorf("%s reached the store", tc.path)
			}
			continue
		}
		if got := fmt.Sprintf("%+v", rooms.commands); got != fmt.Sprintf("%+v", []collab.Command{tc.want}) {
			t.Errorf("%s = %s", tc.path, got)
		}
		if strings.Contains(string(raw), "secret-") || !strings.Contains(string(raw), `"status":"queued"`) {
			t.Errorf("room view = %s", raw)
		}
	}
	for err, code := range map[error]string{collab.ErrStale: "task_changed", collab.ErrState: "room_state", httpapi.ErrStudioInvalid: "invalid_request", httpapi.ErrStudioNotFound: "not_found", io.ErrUnexpectedEOF: "storage_unavailable"} {
		rooms.fail(err)
		if _, raw := studioDo(t, http.MethodPost, base+"/pause", `{}`); !strings.Contains(string(raw), `"`+code+`"`) {
			t.Errorf("%v = %s, want %s", err, raw, code)
		}
	}
}

func TestCollabIsOffWithoutAStoreAndHidesOtherRooms(t *testing.T) {
	off, _ := newServer(t, httpapi.Config{StudioSessions: acceptingSessions()})
	if resp, _ := studioDo(t, http.MethodGet, off.URL+"/studio/v1/collab/rooms", ""); resp.StatusCode != http.StatusNotFound {
		t.Errorf("off = %d", resp.StatusCode)
	}
	if _, raw := studioDo(t, http.MethodGet, off.URL+"/studio/v1/me", ""); strings.Contains(string(raw), "collab") {
		t.Errorf("me = %s", raw)
	}
	on, _ := newServer(t, httpapi.Config{StudioSessions: acceptingSessions(), StudioCollab: newFakeRooms(t)})
	for _, path := range []string{"/crm_2", "/crm_2/events", "/crm_2/stream", "/crm_2/files/cfl_1", "/cnv_1", "/crm_1/files/cfl_1x%2F..", "/crm_1/files/sart_1"} {
		if resp, raw := studioDo(t, http.MethodGet, on.URL+"/studio/v1/collab/rooms"+path, ""); resp.StatusCode != http.StatusNotFound {
			t.Errorf("%s = %d %s", path, resp.StatusCode, raw)
		}
	}
	if resp, raw := studioDo(t, http.MethodPost, on.URL+"/studio/v1/collab/rooms", `{"name":"n","goal":"g","members":[{"name":"a","model":"none"}]}`); resp.StatusCode != 400 || !strings.Contains(string(raw), "model_unavailable") {
		t.Errorf("create = %d %s", resp.StatusCode, raw)
	}
}

// A blocked tenant can still look, pause and delete; it cannot set members to
// work.
func TestCollabWithAnExhaustedBalance(t *testing.T) {
	sessions := &fakeSessions{answer: func(string) (httpapi.Identity, error) {
		return httpapi.Identity{TenantID: "tnt_1", UserID: "usr_1", BillingBlocked: true}, nil
	}}
	srv, _ := newServer(t, httpapi.Config{StudioSessions: sessions, StudioCollab: newFakeRooms(t)})
	for _, tc := range []struct {
		method, path string
		want         int
	}{
		{"GET", "", 200}, {"POST", "/pause", 200}, {"DELETE", "", 204}, {"POST", "/resume", 402}, {"POST", "/messages", 402}, {"POST", "/files", 402},
	} {
		if resp, _ := studioDo(t, tc.method, srv.URL+"/studio/v1/collab/rooms/"+roomID+tc.path, `{}`); resp.StatusCode != tc.want {
			t.Errorf("%s %s = %d, want %d", tc.method, tc.path, resp.StatusCode, tc.want)
		}
	}
}

// An open page must not take the one slot the room's own turns run in.
func TestWatchingARoomTakesNoConcurrencySlot(t *testing.T) {
	sessions := &fakeSessions{answer: func(string) (httpapi.Identity, error) {
		return httpapi.Identity{TenantID: "tnt_1", UserID: "usr_1", Limits: quota.Limits{MaxConcurrent: 1}}, nil
	}}
	srv, _ := newServer(t, httpapi.Config{StudioSessions: sessions, StudioCollab: newFakeRooms(t), Limiter: ratelimit.NewMemory(ratelimit.MemoryConfig{})})
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/studio/v1/collab/rooms/"+roomID+"/stream", nil)
	req.Header.Set("Authorization", "Bearer "+goodSession)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	first := make([]byte, 11)
	if _, err := io.ReadFull(resp.Body, first); err != nil || string(first) != "event: room" {
		t.Fatalf("stream = %q %v", first, err)
	}
	if other, raw := studioDo(t, http.MethodGet, srv.URL+"/studio/v1/collab/rooms/"+roomID, ""); other.StatusCode != http.StatusOK {
		t.Errorf("while watching = %d %s", other.StatusCode, raw)
	}
}
