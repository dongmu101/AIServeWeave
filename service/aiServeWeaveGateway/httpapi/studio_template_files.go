package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"mime/multipart"
	"net/http"
	"slices"
	"strings"

	"AIServeWeave/common/objectstore"
	"AIServeWeave/service/aiServeWeaveGateway/flow"
)

// A comfyui_template node whose template takes files submits the run as
// multipart/form-data, as POST /v1/workflows/{id}/runs takes it from an API
// key: the "inputs" field and one file part per file input. The handler then
// checks and uploads the files exactly as it does for that caller. The parts
// stream from where the run's files live — object storage for the run's
// inputs and inference images, a job's stored or live artifact otherwise —
// through a pipe, so no file is held whole here.
//
// 模板需要文件的 comfyui_template 节点以 multipart/form-data 提交运行，与 API Key 调用方
// 提交 POST /v1/workflows/{id}/runs 的方式相同：「inputs」字段，加每个文件输入一个文件
// 分片。随后 handler 像对那类调用方一样检查并上传这些文件。分片经管道从运行的文件所在处
// 流式读出——运行的输入与推理图片在对象存储中，其他则是 job 已存放的或节点上的产物——因此
// 任何文件都不会在这里被完整持有。

// templateFile is one file a template input takes, named by the run's
// artifact id.
// templateFile 是模板某个输入接收的一个文件，以运行的产物 id 指明。
type templateFile struct {
	input string
	id    string
}

// templateFileList lists files, keyed by template input, in a fixed order.
// templateFileList 以固定次序列出 files（以模板输入为键）。
func templateFileList(files map[string]string) []templateFile {
	out := make([]templateFile, 0, len(files))
	for _, input := range slices.Sorted(maps.Keys(files)) {
		out = append(out, templateFile{input: input, id: files[input]})
	}
	return out
}

// openFile opens one file of the run by artifact id, with the name to upload
// it under.
// openFile 按产物 id 打开运行的一个文件，并给出上传时使用的文件名。
func (d studioFlowDispatcher) openFile(ctx context.Context, tenantID, id string) (io.ReadCloser, string, error) {
	missing := &flow.Error{Code: codeStudioArtifactMissing}
	if strings.HasPrefix(id, studioArtifactPrefix) {
		runID := d.session
		if origin := d.origins[id]; origin != "" {
			runID = origin
		}
		key, ok := studioArtifactKey(tenantID, runID, id)
		if !ok {
			return nil, "", missing
		}
		if !d.h.files.hasAny(tenantID) {
			return nil, "", &flow.Error{Code: codeArtifactStorage}
		}
		body, _, err := d.h.files.open(ctx, tenantID, key)
		if errors.Is(err, objectstore.ErrNotFound) {
			return nil, "", missing
		}
		if err != nil {
			return nil, "", &flow.Error{Code: codeArtifactStorage}
		}
		if f, ok := d.files[id]; ok {
			return body, f.Filename, nil
		}
		// An image or video this run produced: named by its type.
		// 本次运行产出的图片或视频：按其类型命名。
		head := make([]byte, uploadSniffPeekBytes)
		n, _ := io.ReadFull(body, head)
		head = head[:n]
		name := "image" + imageExtension(sniffedMediaType(head))
		if t := sniffedMediaType(head); strings.HasPrefix(t, "video/") {
			name = "video" + videoExtension(t)
		}
		return readCloser{io.MultiReader(bytes.NewReader(head), body), body}, name, nil
	}

	rec, ok := d.h.jobs.artifact(id, tenantID)
	if !ok {
		rec, ok = d.h.recoverArtifactRoute(ctx, id, tenantID)
	}
	if !ok {
		return nil, "", missing
	}
	if rec.StorageKey != "" && d.h.files.hasAny(tenantID) {
		if body, _, err := d.h.files.open(ctx, tenantID, rec.StorageKey); err == nil {
			return body, rec.Ref.Filename, nil
		}
	}
	artifact, err := d.h.sched.OpenArtifact(ctx, rec.Candidate, rec.Ref)
	if err != nil {
		return nil, "", dispatchFailure(ctx, err)
	}
	return artifact.Body, rec.Ref.Filename, nil
}

type readCloser struct {
	io.Reader
	io.Closer
}

// errTemplateUploadAbandoned ends the part writer once the handler has
// stopped reading the body.
// errTemplateUploadAbandoned 在 handler 不再读取请求体后结束分片写入。
var errTemplateUploadAbandoned = errors.New("httpapi: workflow run handler stopped reading its upload")

// submitWithFileParts calls d's workflow run handler with req and files as a
// multipart body written through a pipe as the handler reads it. A file that
// cannot be opened is the returned error.
//
// Each file is opened only once the one before it has been sent. A file still
// on a node holds one of that node's few transfer slots while it is open, and
// opening waits for one, so two held at once could wait on each other forever.
//
// submitWithFileParts 以 multipart 请求体调用工作流运行 handler，req 与 files 经管道在
// handler 读取时写入。无法打开的文件作为返回的错误。
//
// 每个文件都在前一个发完之后才打开。仍在节点上的文件打开期间占着该节点为数不多的传输槽，
// 而打开又会等槽，因此同时持有两个可能永远互相等待。
func (d studioFlowDispatcher) submitWithFileParts(ctx context.Context, tenantID, route string, pathValues map[string]string, req runRequest, files []templateFile) (*inprocResponse, error) {
	pr, pw := io.Pipe()
	mw := multipart.NewWriter(pw)
	encoded, _ := json.Marshal(req)
	openCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	var openErr error
	done := make(chan struct{})
	go func() {
		defer close(done)
		err := mw.WriteField("inputs", string(encoded))
		for _, f := range files {
			if err != nil {
				break
			}
			var body io.ReadCloser
			var filename string
			if body, filename, err = d.openFile(openCtx, tenantID, f.id); err != nil {
				// An open cut short by the cancel below failed for that
				// reason alone; the handler's answer is the result then.
				// 被下面的 cancel 打断的打开只因此而失败，结果以 handler 的答复为准。
				if openCtx.Err() == nil || ctx.Err() != nil {
					openErr = err
				}
				break
			}
			var part io.Writer
			if part, err = mw.CreateFormFile(f.input, filename); err == nil {
				_, err = io.Copy(part, body)
			}
			_ = body.Close()
		}
		if err == nil {
			err = mw.Close()
		}
		pw.CloseWithError(err)
	}()
	resp := inprocBody(ctx, d.h.studioLogged(requestLogEndpointStudioFlow, d.h.submitRun), http.MethodPost, route, pathValues, mw.FormDataContentType(), pr, -1)
	_ = pr.CloseWithError(errTemplateUploadAbandoned)
	// A handler that answered without reading everything must not leave the
	// writer waiting for a file.
	// handler 没读完就作答时，写入方不能继续等文件。
	cancel()
	<-done
	if openErr != nil {
		return nil, openErr
	}
	return resp, nil
}
