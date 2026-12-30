package controlplaneclient

import (
	"context"
	"net/http"
	"net/url"
	"strconv"

	"AIServeWeave/common/collab"
	"AIServeWeave/service/aiServeWeaveGateway/httpapi"
)

var _ httpapi.StudioCollabStore = (*StudioClient)(nil)

func collabPath(owner httpapi.StudioOwner, id, suffix string, extra url.Values) string {
	path := "/collab/rooms"
	if id != "" {
		path += "/" + url.PathEscape(id)
	}
	return internalStudioPath(owner, path+suffix, extra)
}

type collabRoomsWire struct {
	Rooms []collab.Room `json:"rooms"`
}

// CreateRoom implements httpapi.StudioCollabStore.
func (c *StudioClient) CreateRoom(ctx context.Context, owner httpapi.StudioOwner, room collab.Create) (collab.State, error) {
	var out collab.State
	err := c.call(ctx, http.MethodPost, collabPath(owner, "", "", nil), room, &out)
	return out, err
}

// ListRooms implements httpapi.StudioCollabStore.
func (c *StudioClient) ListRooms(ctx context.Context, owner httpapi.StudioOwner) ([]collab.Room, error) {
	var out collabRoomsWire
	err := c.call(ctx, http.MethodGet, collabPath(owner, "", "", nil), nil, &out)
	return out.Rooms, err
}

// GetRoom implements httpapi.StudioCollabStore.
func (c *StudioClient) GetRoom(ctx context.Context, owner httpapi.StudioOwner, id string) (collab.State, error) {
	var out collab.State
	err := c.call(ctx, http.MethodGet, collabPath(owner, id, "", nil), nil, &out)
	return out, err
}

// DeleteRoom implements httpapi.StudioCollabStore.
func (c *StudioClient) DeleteRoom(ctx context.Context, owner httpapi.StudioOwner, id string) error {
	return c.call(ctx, http.MethodDelete, collabPath(owner, id, "", nil), nil, nil)
}

// RoomEvents implements httpapi.StudioCollabStore.
func (c *StudioClient) RoomEvents(ctx context.Context, owner httpapi.StudioOwner, id string, after, before int64, limit int) (collab.Timeline, error) {
	var out collab.Timeline
	err := c.call(ctx, http.MethodGet, collabPath(owner, id, "/events", url.Values{
		"after": {strconv.FormatInt(after, 10)}, "before": {strconv.FormatInt(before, 10)}, "limit": {strconv.Itoa(limit)},
	}), nil, &out)
	return out, err
}

// CommandRoom implements httpapi.StudioCollabStore.
func (c *StudioClient) CommandRoom(ctx context.Context, owner httpapi.StudioOwner, id string, command collab.Command) (collab.State, error) {
	var out collab.State
	err := c.call(ctx, http.MethodPost, collabPath(owner, id, "/commands", nil), command, &out)
	return out, err
}

// ClaimTurn implements httpapi.StudioCollabStore.
func (c *StudioClient) ClaimTurn(ctx context.Context, req collab.ClaimRequest) (*httpapi.CollabClaim, error) {
	var out struct {
		Assignment   collab.Assignment `json:"assignment"`
		Verification verificationWire  `json:"verification"`
		UserID       string            `json:"user_id"`
	}
	if err := c.call(ctx, http.MethodPost, "/internal/v1/studio/collab/claim", req, &out); err != nil {
		return nil, err
	}
	if out.Assignment.Turn.ID == "" {
		return nil, nil
	}
	identity, err := out.Verification.identity()
	if err != nil {
		return nil, err
	}
	identity.UserID = out.UserID
	return &httpapi.CollabClaim{Assignment: out.Assignment, Identity: identity}, nil
}

// UpdateTurn implements httpapi.StudioCollabStore.
func (c *StudioClient) UpdateTurn(ctx context.Context, owner httpapi.StudioOwner, roomID, turnID, action string, req collab.TurnRequest) (collab.TurnReply, error) {
	var out collab.TurnReply
	err := c.call(ctx, http.MethodPost, collabPath(owner, roomID, "/turns/"+url.PathEscape(turnID)+"/"+action, nil), req, &out)
	return out, err
}

// DeletedRooms implements httpapi.StudioCollabStore.
func (c *StudioClient) DeletedRooms(ctx context.Context, after string) ([]collab.Room, error) {
	var out collabRoomsWire
	err := c.call(ctx, http.MethodGet, "/internal/v1/studio/collab/deleted?"+url.Values{"after": {after}}.Encode(), nil, &out)
	return out.Rooms, err
}

// PurgeRoom implements httpapi.StudioCollabStore.
func (c *StudioClient) PurgeRoom(ctx context.Context, id string, at collab.Placement) error {
	return c.call(ctx, http.MethodPost, "/internal/v1/studio/collab/deleted/"+url.PathEscape(id), at, nil)
}
