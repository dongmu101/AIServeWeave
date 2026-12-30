package types

import "AIServeWeave/common/collab"

// CollabRoomsResponse is a list of collaboration rooms.
// CollabRoomsResponse 是协作房间列表。
type CollabRoomsResponse struct {
	Rooms []collab.Room `json:"rooms"`
}

// CollabClaimResponse is a claimed turn and what its tenant may consume.
// CollabClaimResponse 是已认领的回合及其租户能消费的范围。
type CollabClaimResponse struct {
	Assignment   collab.Assignment `json:"assignment"`
	Verification VerifyResponse    `json:"verification"`
	UserID       string            `json:"user_id"`
}
