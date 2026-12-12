package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"

	"AIServeWeave/common/idgen"
	ip "AIServeWeave/common/imageproject"
	"AIServeWeave/common/runtime"
)

type projectStore interface {
	ImageProject(context.Context, StudioOwner, ip.Command) (ip.Result, error)
}

func (s *studioFlows) mountProjects(mux *http.ServeMux) {
	const root = "/studio/v1/image-projects"
	for pattern, action := range map[string]string{
		"GET " + root: "list", "POST " + root: "create", "GET " + root + "/{id}": "get", "PATCH " + root + "/{id}": "save",
		"DELETE " + root + "/{id}": "delete", "GET " + root + "/{id}/versions": "versions", "POST " + root + "/{id}/versions/{version}/restore": "restore",
		"GET " + root + "/{id}/assets/{asset}": "read", "POST " + root + "/{id}/assets": "upload",
	} {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) { s.project(w, r, action) })
	}
}
func (s *studioFlows) project(w http.ResponseWriter, r *http.Request, action string) {
	st, ok := s.store.(projectStore)
	if !ok {
		writeStudioError(w, 503, "storage_unavailable", "project store unavailable")
		return
	}
	var in struct {
		Name     string          `json:"name"`
		Base     int64           `json:"base_version"`
		Document json.RawMessage `json:"document"`
	}
	if action == "create" || action == "save" || action == "restore" {
		if !decodeStudioBodyLimit(w, r, &in, maxStudioFlowBodyBytes) {
			return
		}
	}
	id := r.PathValue("id")
	version, _ := strconv.ParseInt(r.PathValue("version"), 10, 64)
	owner := studioOwnerOf(r)
	cmd := ip.Command{Action: action, ID: id, Name: in.Name, Document: in.Document, Base: in.Base, Restore: version}
	if action == "upload" || action == "read" {
		cmd.Action = "get"
	}
	out, err := st.ImageProject(r.Context(), owner, cmd)
	if err != nil {
		s.storeError(w, err)
		return
	}
	switch action {
	case "upload":
		s.uploadProjectAsset(w, r, st, owner, id)
	case "read":
		asset := r.PathValue("asset")
		if !strings.HasPrefix(asset, ip.AssetPrefix) {
			s.storeError(w, ErrStudioNotFound)
			return
		}
		w.Header().Set("Content-Security-Policy", "sandbox")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "private, no-store")
		s.serveStoredObject(w, r, owner.TenantID, id, asset, "asset")
	default:
		writeStudioJSON(w, 200, out)
	}
}

func (s *studioFlows) uploadProjectAsset(w http.ResponseWriter, r *http.Request, st projectStore, owner StudioOwner, id string) {
	ctx := r.Context()
	var body io.ReadCloser
	var size int64
	if strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		var ref studioReusedFile
		if !decodeStudioBodyLimit(w, r, &ref, 4096) {
			return
		}
		run, e := s.ownRun(ctx, owner, ref.RunID)
		if e != nil {
			s.storeError(w, e)
			return
		}
		_, src, ok := runArtifact(run, ref.ArtifactID)
		key, valid := studioArtifactKey(owner.TenantID, src, ref.ArtifactID)
		if !ok || !valid || !strings.HasPrefix(ref.ArtifactID, studioArtifactPrefix) {
			s.storeError(w, ErrStudioNotFound)
			return
		}
		f, info, e := s.h.files.open(ctx, owner.TenantID, key)
		if e != nil {
			s.storeError(w, ErrStudioNotFound)
			return
		}
		body = f
		size = info.Size
	} else {
		r.Body = http.MaxBytesReader(w, r.Body, runtime.StudioOutputLimit+(1<<20))
		if err := r.ParseMultipartForm(4 << 20); err != nil {
			s.storeError(w, ErrStudioInvalid)
			return
		}
		defer r.MultipartForm.RemoveAll()
		f, info, err := r.FormFile("file")
		if err != nil {
			s.storeError(w, ErrStudioInvalid)
			return
		}
		body = f
		size = info.Size
	}
	defer body.Close()
	if size <= 0 || size > runtime.StudioOutputLimit {
		s.storeError(w, ErrStudioInvalid)
		return
	}
	target, err := s.h.files.writer(ctx, owner.TenantID)
	if err != nil || target.backend == nil || s.h.files.registry == nil {
		writeStudioError(w, 503, "storage_unavailable", "asset storage unavailable")
		return
	}
	asset := ip.AssetPrefix + idgen.New()
	key, ok := studioArtifactKey(owner.TenantID, id, asset)
	if !ok {
		s.storeError(w, ErrStudioInvalid)
		return
	}
	written, err := s.h.files.put(ctx, target, FileRecord{ID: asset, TenantID: owner.TenantID, ObjectKey: key, BizType: ip.Biz, BizID: id, Kind: fileKindUpload, Filename: "asset", ContentType: "application/octet-stream"}, body, size)
	if err != nil {
		writeStudioError(w, 503, "storage_unavailable", "asset write failed")
		return
	}
	// Recheck after the upload in case a concurrent delete raced registration.
	if _, err = st.ImageProject(ctx, owner, ip.Command{Action: "get", ID: id}); err != nil || !written.registered || written.size != size {
		s.h.files.remove(context.WithoutCancel(ctx), target, asset, key)
		writeStudioError(w, 503, "storage_unavailable", "asset not committed")
		return
	}
	writeStudioJSON(w, 201, map[string]string{"id": asset})
}
