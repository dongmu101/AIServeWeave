package attachments

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"
)

func fixturePDF() string {
	var buf strings.Builder
	content := "BT /F1 16 Tf 20 90 Td (Invoice 7824) Tj ET\n"
	objects := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Count 2 /Kids [3 0 R 4 0 R] >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 240 120] /Resources << /Font << /F1 5 0 R >> >> /Contents 6 0 R >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 120 240] /Resources << >> >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%sendstream", len(content), content),
	}
	buf.WriteString("%PDF-1.4\n")
	var xref strings.Builder
	for i, obj := range objects {
		fmt.Fprintf(&xref, "%010d 00000 n \n", buf.Len())
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", i+1, obj)
	}
	fmt.Fprintf(&buf, "xref\n0 7\n0000000000 65535 f \n%strailer\n<< /Root 1 0 R /Size 7 >>\nstartxref\n%d\n%%%%EOF\n", xref.String(), buf.Len())
	return buf.String()
}

func TestBuiltInPDF(t *testing.T) {
	p, _ := New(Config{})
	input := document("application/pdf", fixturePDF())
	parts, err := p.Convert(t.Context(), input, true)
	if err != nil || len(parts) != 5 || !strings.Contains(parts[0].Text, "Invoice 7824") {
		t.Fatalf("PDF content missing: %d parts, %v", len(parts), err)
	}
	for i := range 2 {
		part := parts[i*2+2]
		if part.Type != "image" || part.Source.MediaType != "image/jpeg" {
			t.Fatal("expected page image")
		}
		reader := base64.NewDecoder(base64.StdEncoding, strings.NewReader(part.Source.Data))
		cfg, err := jpeg.DecodeConfig(reader)
		if err != nil || max(cfg.Width, cfg.Height) > 1280 || (cfg.Width > cfg.Height) != (i == 0) {
			t.Fatalf("page %d: %+v %v", i+1, cfg, err)
		}
	}
	limited, _ := New(Config{MaxDocumentPages: 1})
	if _, err = limited.Convert(t.Context(), input, true); !errors.Is(err, ErrLimit) {
		t.Fatal(err)
	}
	if _, err = p.Convert(t.Context(), document("application/pdf", "%PDF-1.4\ninvalid"), true); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
}

func fixtureArchive(t *testing.T, entries map[string]string) string {
	t.Helper()
	var b bytes.Buffer
	zw := zip.NewWriter(&b)
	for name, value := range entries {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = w.Write([]byte(value)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

const (
	docxMIME = "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
	pptxMIME = "application/vnd.openxmlformats-officedocument.presentationml.presentation"
	xlsxMIME = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
)

func TestBuiltInOffice(t *testing.T) {
	p, _ := New(Config{})
	var pic bytes.Buffer
	if err := png.Encode(&pic, image.NewRGBA(image.Rect(0, 0, 5, 4))); err != nil {
		t.Fatal(err)
	}
	docx := fixtureArchive(t, map[string]string{
		"word/document.xml":            `<w:document xmlns:w="w" xmlns:a="a" xmlns:r="r"><w:body><w:p><w:r><w:t>文档甲</w:t></w:r><a:blip r:embed="r1"/><a:blip r:link="r2"/></w:p><w:tbl><w:tr><w:tc><w:p><w:r><w:t>价格 29</w:t></w:r></w:p></w:tc></w:tr></w:tbl></w:body></w:document>`,
		"word/_rels/document.xml.rels": `<Relationships><Relationship Id="r1" Target="media/1.png"/><Relationship Id="r2" TargetMode="External" Target="https://invalid.test/"/></Relationships>`,
		"word/media/1.png":             pic.String(),
		"word/media/unused.png":        pic.String(),
	})
	parts, err := p.Convert(t.Context(), document(docxMIME, docx), true)
	if err != nil || len(parts) != 2 || !strings.Contains(parts[0].Text, "文档甲") || !strings.Contains(parts[0].Text, "价格 29") || parts[1].Source.Data != base64.StdEncoding.EncodeToString(pic.Bytes()) {
		t.Fatalf("missing Word data: %v", err)
	}
	pptx := fixtureArchive(t, map[string]string{
		"ppt/presentation.xml":            `<p:presentation xmlns:p="p" xmlns:r="r"><p:sldIdLst><p:sldId id="256" r:id="B"/><p:sldId id="257" r:id="A"/></p:sldIdLst></p:presentation>`,
		"ppt/_rels/presentation.xml.rels": `<Relationships><Relationship Id="A" Target="slides/slide1.xml"/><Relationship Id="B" Target="slides/slide2.xml"/></Relationships>`,
		"ppt/slides/slide1.xml":           `<a:p xmlns:a="a"><a:t>finish</a:t></a:p>`,
		"ppt/slides/slide2.xml":           `<a:p xmlns:a="a"><a:t>start</a:t></a:p>`,
	})
	parts, err = p.Convert(t.Context(), document(pptxMIME, pptx), false)
	if err != nil || len(parts) != 1 || !strings.Contains(parts[0].Text, "Slide 1:\nstart") || !strings.Contains(parts[0].Text, "Slide 2:\nfinish") {
		t.Fatalf("slide order: %+v %v", parts, err)
	}
	limited, _ := New(Config{MaxDocumentPages: 1})
	if _, err = limited.Convert(t.Context(), document(pptxMIME, pptx), true); !errors.Is(err, ErrLimit) {
		t.Fatal(err)
	}
	book := excelize.NewFile()
	defer book.Close()
	if err := book.SetSheetRow("Sheet1", "A1", &[]any{"数量", nil, 48}); err != nil {
		t.Fatal(err)
	}
	if _, err := book.NewSheet("Private"); err != nil {
		t.Fatal(err)
	}
	if err := book.SetSheetVisible("Private", false); err != nil {
		t.Fatal(err)
	}
	xlsx, err := book.WriteToBuffer()
	if err != nil {
		t.Fatal(err)
	}
	parts, err = p.Convert(t.Context(), document(xlsxMIME, xlsx.String()), true)
	if err != nil || len(parts) != 1 || !strings.Contains(parts[0].Text, "数量\t\t48") || strings.Contains(parts[0].Text, "Private") {
		t.Fatalf("bad worksheet: %+v %v", parts, err)
	}
}

func TestBuiltInOfficeRejectsBadInput(t *testing.T) {
	p, _ := New(Config{})
	for _, test := range []struct {
		file string
		want error
	}{
		{fixtureArchive(t, map[string]string{"../word/document.xml": "a"}), ErrInvalid},
		{fixtureArchive(t, map[string]string{"word/document.xml": "<t>bad"}), ErrInvalid},
		{fixtureArchive(t, map[string]string{"word/document.xml": "<t>" + strings.Repeat("a", maxDocumentText) + "</t>"}), ErrLimit},
		{fixtureArchive(t, map[string]string{"word/document.xml": "<body/>"}), ErrConversion},
	} {
		if _, err := p.Convert(t.Context(), document(docxMIME, test.file), true); !errors.Is(err, test.want) {
			t.Fatalf("got %v, want %v", err, test.want)
		}
	}
}

func TestBinaryOfficeStreams(t *testing.T) {
	newDoc := func() *officeDocument { return &officeDocument{ctx: t.Context(), limit: 3} }
	d := newDoc()
	word := make([]byte, 600)
	le.PutUint16(word, 0xa5ec)
	le.PutUint32(word[76:], 3)
	le.PutUint32(word[422:], 21)
	copy(word[512:], "abc")
	table := make([]byte, 21)
	table[0] = 2
	le.PutUint32(table[1:], 16)
	le.PutUint32(table[9:], 3)
	le.PutUint32(table[15:], 0x40000400)
	if err := d.wordBinary(map[string][]byte{"WordDocument": word, "0Table": table}); err != nil || d.text.String() != "abc" {
		t.Fatalf("binary Word: %v", err)
	}
	d = newDoc()
	ppt := []byte{15, 0, 0xee, 3, 11, 0, 0, 0, 0, 0, 0xa8, 15, 3, 0, 0, 0, 'A', 'B', 'C'}
	if err := d.powerPoint(ppt); err != nil || !strings.Contains(d.text.String(), "ABC") {
		t.Fatalf("binary PowerPoint: %v", err)
	}
	d = newDoc()
	var xls []byte
	record := func(kind uint16, data ...byte) {
		xls = binary.LittleEndian.AppendUint16(xls, kind)
		xls = binary.LittleEndian.AppendUint16(xls, uint16(len(data)))
		xls = append(xls, data...)
	}
	record(0x809, 0, 6, 5, 0)
	record(0x85, 0, 0, 0, 0, 0, 0, 1, 0, 'A')
	record(0xfc, 1, 0, 0, 0, 1, 0, 0, 0, 3, 0, 0, 'a')
	record(0x3c, 1, 'b', 0, 'c', 0)
	record(0xa)
	le.PutUint32(xls[12:], uint32(len(xls)))
	record(0x809, 0, 6, 16, 0)
	record(0xfd, make([]byte, 10)...)
	record(0x27e, 0, 0, 1, 0, 0, 0, 170, 0, 0, 0)
	record(0xa)
	if err := d.biffWorkbook(xls); err != nil || !strings.Contains(d.text.String(), "R1C1: abc\nR1C2: 42") {
		t.Fatalf("binary Excel: %s %v", d.text.String(), err)
	}
}
