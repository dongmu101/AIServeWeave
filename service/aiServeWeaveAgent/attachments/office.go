package attachments

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/xml"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"path"
	"strings"

	"github.com/xuri/excelize/v2"
)

const (
	maxOfficeExpanded = 64 << 20
	maxDocumentText   = 4 << 20
)

type officeDocument struct {
	ctx        context.Context
	limit      int
	files      map[string]*zip.File
	text       strings.Builder
	images     []Part
	seen       map[string]bool
	expanded   uint64
	imageBytes int
	hasContent bool
}

func (p *Processor) readOffice(ctx context.Context, title, ext string, data []byte) ([]Part, error) {
	d := &officeDocument{ctx: ctx, limit: p.cfg.MaxDocumentPages, files: map[string]*zip.File{}, seen: map[string]bool{}}
	fmt.Fprintf(&d.text, "Document %s:\n", title)
	var err error
	if strings.HasSuffix(ext, "x") {
		archive, e := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if e != nil {
			return nil, ErrInvalid
		}
		if len(archive.File) > 4096 {
			return nil, ErrLimit
		}
		budget := uint64(maxOfficeExpanded)
		for _, f := range archive.File {
			if f.FileInfo().IsDir() {
				continue
			}
			if !fs.ValidPath(f.Name) || strings.Contains(f.Name, "\\") || d.files[f.Name] != nil || !f.Mode().IsRegular() {
				return nil, ErrInvalid
			}
			if f.UncompressedSize64 > budget {
				return nil, ErrLimit
			}
			budget -= f.UncompressedSize64
			d.files[f.Name] = f
		}
		switch ext {
		case ".docx":
			err = d.body("word/document.xml", true)
		case ".pptx":
			err = d.slides()
		case ".xlsx":
			err = d.workbook(data)
		default:
			err = ErrInvalid
		}
	} else {
		err = d.legacy(ext, data)
	}
	if err != nil {
		return nil, err
	}
	if !d.hasContent && len(d.images) == 0 {
		return nil, ErrConversion
	}
	if d.text.Len() > maxDocumentText || d.imageBytes+d.text.Len() > MaxOutputBytes {
		return nil, ErrLimit
	}
	return append([]Part{{Type: "text", Text: d.text.String()}}, d.images...), nil
}

func (d *officeDocument) write(value string) error {
	if d.ctx.Err() != nil {
		return d.ctx.Err()
	}
	if len(value) > maxDocumentText-d.text.Len() {
		return ErrLimit
	}
	if strings.TrimSpace(value) != "" {
		d.hasContent = true
	}
	d.text.WriteString(value)
	return nil
}

// Use archive members directly, without extracting files or following links.
// Count each read, including repeated references to one compressed member.
func (d *officeDocument) open(name string) (io.ReadCloser, error) {
	f := d.files[name]
	if f == nil {
		return nil, ErrInvalid
	}
	d.expanded += f.UncompressedSize64
	if d.expanded > maxOfficeExpanded {
		return nil, ErrLimit
	}
	stream, err := f.Open()
	if err != nil {
		return nil, ErrInvalid
	}
	return stream, nil
}

func (d *officeDocument) walk(name string, visit func(xml.Token) error) error {
	stream, err := d.open(name)
	if err != nil {
		return err
	}
	defer stream.Close()
	dec := xml.NewDecoder(stream)
	depth := 0
	for {
		if err := d.ctx.Err(); err != nil {
			return err
		}
		tok, err := dec.Token()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return ErrInvalid
		}
		switch tok.(type) {
		case xml.StartElement:
			depth++
			if depth > 128 {
				return ErrLimit
			}
		case xml.EndElement:
			depth--
		}
		if err := visit(tok); err != nil {
			return err
		}
	}
}

func attr(e xml.StartElement, key string) string {
	for _, a := range e.Attr {
		if a.Name.Local == key {
			return a.Value
		}
	}
	return ""
}

func (d *officeDocument) relationships(name string) (map[string]string, error) {
	rels := map[string]string{}
	dir := path.Dir(name)
	file := path.Join(dir, "_rels", path.Base(name)+".rels")
	if d.files[file] == nil {
		return rels, nil
	}
	err := d.walk(file, func(t xml.Token) error {
		e, ok := t.(xml.StartElement)
		if !ok || e.Name.Local != "Relationship" || attr(e, "TargetMode") == "External" {
			return nil
		}
		if len(rels) >= 4096 {
			return ErrLimit
		}
		target := attr(e, "Target")
		if strings.HasPrefix(target, "/") {
			target = path.Clean(target)[1:]
		} else {
			target = path.Join(dir, target)
		}
		if fs.ValidPath(target) {
			rels[attr(e, "Id")] = target
		}
		return nil
	})
	return rels, err
}

func (d *officeDocument) slides() error {
	const name = "ppt/presentation.xml"
	rels, err := d.relationships(name)
	if err != nil {
		return err
	}
	var slides []string
	err = d.walk(name, func(t xml.Token) error {
		e, ok := t.(xml.StartElement)
		if !ok || e.Name.Local != "sldId" {
			return nil
		}
		for _, a := range e.Attr {
			if a.Name.Local == "id" && a.Name.Space != "" {
				file := rels[a.Value]
				if !strings.HasPrefix(file, "ppt/slides/slide") || d.seen[file] {
					return ErrInvalid
				}
				if len(slides) >= d.limit {
					return ErrLimit
				}
				slides = append(slides, file)
				d.seen[file] = true
				return nil
			}
		}
		return ErrInvalid
	})
	if err != nil {
		return err
	}
	if len(slides) == 0 {
		return ErrInvalid
	}
	for i, file := range slides {
		fmt.Fprintf(&d.text, "\nSlide %d:\n", i+1)
		if err := d.body(file, false); err != nil {
			return err
		}
	}
	return nil
}

func (d *officeDocument) body(name string, word bool) error {
	rels, err := d.relationships(name)
	if err != nil {
		return err
	}
	pages := 1
	inText := false
	inCell := false
	return d.walk(name, func(t xml.Token) error {
		switch e := t.(type) {
		case xml.StartElement:
			switch e.Name.Local {
			case "tc":
				inCell = true
			case "t":
				inText = true
			case "tab":
				return d.write("\t")
			case "br", "lastRenderedPageBreak":
				if word && (e.Name.Local == "lastRenderedPageBreak" || attr(e, "type") == "page") {
					pages++
					if pages > d.limit {
						return ErrLimit
					}
				}
				return d.write("\n")
			case "blip":
				target := rels[attr(e, "embed")]
				if strings.HasPrefix(target, "word/media/") || strings.HasPrefix(target, "ppt/media/") {
					return d.picture(target)
				}
			}
		case xml.EndElement:
			switch e.Name.Local {
			case "t":
				inText = false
			case "p", "tr":
				if !inCell {
					return d.write("\n")
				}
			case "tc":
				inCell = false
				return d.write("\t")
			}
		case xml.CharData:
			if inText {
				return d.write(string(e))
			}
		}
		return nil
	})
}

func (d *officeDocument) picture(name string) error {
	if d.seen[name] {
		return nil
	}
	d.seen[name] = true
	stream, err := d.open(name)
	if err != nil {
		return err
	}
	defer stream.Close()
	available := (MaxOutputBytes - d.imageBytes) * 3 / 4
	if d.files[name].UncompressedSize64 > uint64(available) {
		return ErrLimit
	}
	b, err := io.ReadAll(io.LimitReader(stream, int64(available)+1))
	if err != nil {
		return ErrInvalid
	}
	mime := http.DetectContentType(b)
	switch mime {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
	default:
		return nil
	}
	d.imageBytes += base64.StdEncoding.EncodedLen(len(b))
	if d.imageBytes > MaxOutputBytes || len(d.images) >= d.limit {
		return ErrLimit
	}
	if err := d.write(fmt.Sprintf("[Image %d]", len(d.images)+1)); err != nil {
		return err
	}
	d.images = append(d.images, Part{Type: "image", Source: &Source{Type: "base64", MediaType: mime, Data: base64.StdEncoding.EncodeToString(b)}})
	return nil
}

func (d *officeDocument) workbook(data []byte) error {
	if d.files["xl/workbook.xml"] == nil {
		return ErrInvalid
	}
	book, err := excelize.OpenReader(bytes.NewReader(data), excelize.Options{UnzipSizeLimit: maxOfficeExpanded, UnzipXMLSizeLimit: maxOfficeExpanded})
	if err != nil {
		return ErrInvalid
	}
	defer book.Close()
	sheets := book.GetSheetList()
	if len(sheets) > d.limit {
		return ErrLimit
	}
	for _, name := range sheets {
		if d.ctx.Err() != nil {
			return d.ctx.Err()
		}
		visible, err := book.GetSheetVisible(name)
		if err != nil {
			return ErrInvalid
		}
		if !visible {
			continue
		}
		fmt.Fprintf(&d.text, "\nSheet: %s\n", name)
		rows, err := book.Rows(name)
		if err != nil {
			return ErrInvalid
		}
		err = d.sheet(rows)
		closeErr := rows.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return ErrConversion
		}
	}
	return nil
}

func (d *officeDocument) sheet(rows *excelize.Rows) error {
	for rows.Next() {
		if d.ctx.Err() != nil {
			return d.ctx.Err()
		}
		cells, err := rows.Columns()
		if err != nil {
			return ErrInvalid
		}
		for i, cell := range cells {
			if i > 0 {
				if err := d.write("\t"); err != nil {
					return err
				}
			}
			if err := d.write(cell); err != nil {
				return err
			}
		}
		if err := d.write("\n"); err != nil {
			return err
		}
	}
	if rows.Error() != nil {
		return ErrInvalid
	}
	return nil
}
