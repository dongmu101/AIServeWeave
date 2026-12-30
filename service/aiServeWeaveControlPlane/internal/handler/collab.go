package handler

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/zeromicro/go-zero/rest/pathvar"

	"AIServeWeave/common/collab"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/logic"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/svc"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/types"
)

// respondCollabErr gives the room rules' refusals their own messages, which
// the Gateway matches on.
//
// respondCollabErr 为房间规则的拒绝给出各自的消息，供 Gateway 匹配。
func respondCollabErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, collab.ErrStale):
		writeError(w, http.StatusConflict, "collab_stale")
	case errors.Is(err, collab.ErrState):
		writeError(w, http.StatusConflict, "collab_state")
	case errors.Is(err, collab.ErrTurnLost):
		writeError(w, http.StatusConflict, "collab_turn_lost")
	default:
		respondStudioErr(w, err)
	}
}

// collabReply writes out, or err when there is one.
// collabReply 写出 out；有错误时写出错误。
func collabReply(w http.ResponseWriter, status int, out any, err error) {
	if err != nil {
		respondCollabErr(w, err)
		return
	}
	writeJSON(w, status, out)
}

// createCollabRoom handles POST /internal/v1/studio/collab/rooms.
func createCollabRoom(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req collab.Create
		if !decodeStudio(w, r, &req) {
			return
		}
		st, err := ctx.Logic.CreateCollabRoom(r.Context(), studioOwner(r), req)
		collabReply(w, http.StatusCreated, st, err)
	}
}

// listCollabRooms handles GET /internal/v1/studio/collab/rooms.
func listCollabRooms(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		rooms, err := ctx.Logic.ListCollabRooms(r.Context(), studioOwner(r))
		collabReply(w, http.StatusOK, types.CollabRoomsResponse{Rooms: rooms}, err)
	}
}

// getCollabRoom handles GET /internal/v1/studio/collab/rooms/:id.
func getCollabRoom(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		st, err := ctx.Logic.GetCollabRoom(r.Context(), studioOwner(r), pathvar.Vars(r)["id"])
		collabReply(w, http.StatusOK, st, err)
	}
}

// deleteCollabRoom handles DELETE /internal/v1/studio/collab/rooms/:id.
func deleteCollabRoom(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := ctx.Logic.DeleteCollabRoom(r.Context(), studioOwner(r), pathvar.Vars(r)["id"]); err != nil {
			respondCollabErr(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

// listCollabEvents handles GET /internal/v1/studio/collab/rooms/:id/events.
func listCollabEvents(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var n [3]int64
		for i, name := range []string{"after", "before", "limit"} {
			if v := r.URL.Query().Get(name); v != "" {
				var err error
				if n[i], err = strconv.ParseInt(v, 10, 64); err != nil {
					respondErr(w, logic.ErrInvalidInput)
					return
				}
			}
		}
		out, err := ctx.Logic.CollabTimeline(r.Context(), studioOwner(r), pathvar.Vars(r)["id"], n[0], n[1], int(n[2]))
		collabReply(w, http.StatusOK, out, err)
	}
}

// commandCollabRoom handles POST /internal/v1/studio/collab/rooms/:id/commands.
func commandCollabRoom(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req collab.Command
		if !decodeStudio(w, r, &req) {
			return
		}
		st, err := ctx.Logic.CommandCollabRoom(r.Context(), studioOwner(r), pathvar.Vars(r)["id"], req)
		collabReply(w, http.StatusOK, st, err)
	}
}

// claimCollabTurn handles POST /internal/v1/studio/collab/claim; 204 means no
// turn is due.
//
// claimCollabTurn 处理 POST /internal/v1/studio/collab/claim；204 表示没有到期的回合。
func claimCollabTurn(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req collab.ClaimRequest
		if !decodeStudio(w, r, &req) {
			return
		}
		claim, err := ctx.Logic.ClaimCollabTurn(r.Context(), req.Replica, time.Duration(req.LeaseSeconds)*time.Second, req.Places)
		if err == nil && claim == nil {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if err != nil {
			respondCollabErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, types.CollabClaimResponse{Assignment: claim.Assignment, Verification: renderVerification(claim.Verification), UserID: claim.UserID})
	}
}

// updateCollabTurn handles POST
// /internal/v1/studio/collab/rooms/:id/turns/:turn/:action, action being
// renew, release or finish.
//
// updateCollabTurn 处理 POST /internal/v1/studio/collab/rooms/:id/turns/:turn/:action，
// action 为 renew、release 或 finish。
func updateCollabTurn(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req collab.TurnRequest
		if !decodeStudio(w, r, &req) {
			return
		}
		vars := pathvar.Vars(r)
		do := ctx.Logic.RenewCollabTurn
		switch vars["action"] {
		case "renew":
		case "release":
			do = ctx.Logic.ReleaseCollabTurn
		case "finish":
			do = ctx.Logic.FinishCollabTurn
		default:
			respondErr(w, logic.ErrNotFound)
			return
		}
		out, err := do(r.Context(), studioOwner(r), vars["id"], vars["turn"], req)
		collabReply(w, http.StatusOK, out, err)
	}
}

// listDeletedCollabRooms handles GET /internal/v1/studio/collab/deleted.
func listDeletedCollabRooms(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		rooms, err := ctx.Logic.DeletedCollabRooms(r.Context(), r.URL.Query().Get("after"))
		collabReply(w, http.StatusOK, types.CollabRoomsResponse{Rooms: rooms}, err)
	}
}

// purgeCollabRoom handles POST /internal/v1/studio/collab/deleted/:id.
func purgeCollabRoom(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req collab.Placement
		if !decodeStudio(w, r, &req) {
			return
		}
		if err := ctx.Logic.PurgeCollabRoom(r.Context(), pathvar.Vars(r)["id"], req); err != nil {
			respondCollabErr(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}
