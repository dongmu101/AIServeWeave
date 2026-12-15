package attachments

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"image/jpeg"
	"io"
	"strings"
	"sync"

	"github.com/klippa-app/go-pdfium/requests"
	"github.com/klippa-app/go-pdfium/webassembly"
	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/experimental"
)

// Share compiled code only. The document, worker memory, and deadline are
// private to each conversion. In particular, never mount the host filesystem.
var pdfCache = sync.OnceValue(wazero.NewCompilationCache)

func (p *Processor) convertPDF(ctx context.Context, title string, data []byte, pages bool) ([]Part, error) {
	if !bytes.HasPrefix(data, []byte("%PDF-")) {
		return nil, ErrInvalid
	}
	config := wazero.NewRuntimeConfig().
		WithCoreFeatures(api.CoreFeaturesV2 | experimental.CoreFeaturesExceptionHandling).
		WithMemoryLimitPages(4096).WithCloseOnContextDone(true).
		WithCompilationCache(pdfCache())
	pool, err := webassembly.Init(webassembly.Config{
		Context: ctx, MaxTotal: 1, FSConfig: wazero.NewFSConfig(), RuntimeConfig: config,
		Stdout: io.Discard, Stderr: io.Discard,
	})
	if err != nil {
		return nil, ErrConversion
	}
	defer pool.Close()
	inst, err := pool.GetInstanceWithContext(ctx)
	if err != nil {
		return nil, ErrConversion
	}
	defer inst.Close()
	doc, err := inst.OpenDocument(&requests.OpenDocument{File: &data})
	if err != nil {
		return nil, ErrInvalid
	}
	defer inst.FPDF_CloseDocument(&requests.FPDF_CloseDocument{Document: doc.Document})
	count, err := inst.FPDF_GetPageCount(&requests.FPDF_GetPageCount{Document: doc.Document})
	if err != nil || count.PageCount < 1 {
		return nil, ErrInvalid
	}
	if count.PageCount > p.cfg.MaxDocumentPages {
		return nil, ErrLimit
	}
	if !pages {
		return []Part{{Type: "document", Title: title, Source: &Source{Type: "base64", MediaType: "application/pdf", Data: base64.StdEncoding.EncodeToString(data)}}}, nil
	}
	var text strings.Builder
	fmt.Fprintf(&text, "Document %s (page images and extracted text):\n", title)
	parts := []Part{{Type: "text"}}
	remaining := MaxOutputBytes
	for i := 0; i < count.PageCount; i++ {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		page := requests.Page{ByIndex: &requests.PageByIndex{Document: doc.Document, Index: i}}
		plain, err := inst.GetPageText(&requests.GetPageText{Page: page})
		if err != nil {
			return nil, ErrConversion
		}
		if text.Len()+len(plain.Text)+1 > maxDocumentText {
			return nil, ErrLimit
		}
		text.WriteString(plain.Text)
		text.WriteByte('\n')
		rendered, err := inst.RenderPageInPixels(&requests.RenderPageInPixels{Page: page, Width: 1280, Height: 1280})
		if err != nil {
			return nil, ErrConversion
		}
		var img bytes.Buffer
		err = jpeg.Encode(&img, rendered.Result.RenderedImage, &jpeg.Options{Quality: 85})
		rendered.Cleanup()
		if err != nil {
			return nil, ErrConversion
		}
		label := fmt.Sprintf("Page %d:", i+1)
		remaining -= base64.StdEncoding.EncodedLen(img.Len()) + len(label)
		if remaining < text.Len() {
			return nil, ErrLimit
		}
		parts = append(parts, Part{Type: "text", Text: label}, Part{Type: "image", Source: &Source{Type: "base64", MediaType: "image/jpeg", Data: base64.StdEncoding.EncodeToString(img.Bytes())}})
	}
	parts[0].Text = text.String()
	return parts, nil
}
