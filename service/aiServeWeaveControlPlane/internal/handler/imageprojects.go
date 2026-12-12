package handler

import (
	"net/http"

	ip "AIServeWeave/common/imageproject"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/svc"
)

func imageProject(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var c ip.Command
		if !decodeStudio(w, r, &c) {
			return
		}
		result, err := ctx.Logic.ImageProject(r.Context(), studioOwner(r), c)
		if err != nil {
			respondStudioFlowErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, result)
	}
}
