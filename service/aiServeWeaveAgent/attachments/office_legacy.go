package attachments

import (
	"bytes"
	"encoding/binary"
	"io"
	"strings"
	"unicode/utf16"

	"github.com/richardlehane/mscfb"
	"golang.org/x/text/encoding/charmap"
)

// Only read the named document streams from the root compound storage.
// Never index VBA, embedded files, or unallocated sectors as document text.
func (d *officeDocument) legacy(ext string, data []byte) error {
	r, err := mscfb.New(bytes.NewReader(data))
	if err != nil {
		return ErrInvalid
	}
	streams := map[string][]byte{}
	budget := len(data)
	for {
		if err := d.ctx.Err(); err != nil {
			return err
		}
		f, err := r.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return ErrInvalid
		}
		if len(f.Path) != 0 {
			continue
		}
		switch f.Name {
		case "WordDocument", "0Table", "1Table", "PowerPoint Document", "Workbook":
		default:
			continue
		}
		if f.Size < 0 || f.Size > int64(budget) {
			return ErrInvalid
		}
		b, err := io.ReadAll(io.LimitReader(f, f.Size))
		if err != nil || int64(len(b)) != f.Size {
			return ErrInvalid
		}
		streams[f.Name] = b
		budget -= len(b)
	}
	switch ext {
	case ".doc":
		return d.wordBinary(streams)
	case ".ppt":
		return d.powerPoint(streams["PowerPoint Document"])
	case ".xls":
		return d.biffWorkbook(streams["Workbook"])
	}
	return ErrInvalid
}

var le = binary.LittleEndian

func unicodeText(b []byte, wide bool) string {
	if !wide {
		var s strings.Builder
		for _, c := range b {
			s.WriteRune(rune(c))
		}
		return s.String()
	}
	units := make([]uint16, len(b)/2)
	for i := range units {
		units[i] = le.Uint16(b[i*2:])
	}
	return string(utf16.Decode(units))
}

// Word 97–2003: read the main story through its CLX piece table, respecting
// compressed Latin and UTF-16 pieces and ignoring header and revision streams.
func (d *officeDocument) wordBinary(streams map[string][]byte) error {
	doc := streams["WordDocument"]
	if len(doc) < 426 || le.Uint16(doc) != 0xa5ec {
		return ErrInvalid
	}
	flags := le.Uint16(doc[10:])
	if flags&0x8100 != 0 {
		return ErrInvalid
	}
	name := "0Table"
	if flags&0x200 != 0 {
		name = "1Table"
	}
	table := streams[name]
	offset, size := int(le.Uint32(doc[418:])), int(le.Uint32(doc[422:]))
	if offset > len(table) || size > len(table)-offset {
		return ErrInvalid
	}
	clx := table[offset : offset+size]
	for len(clx) >= 3 && clx[0] == 1 {
		skip := 3 + int(le.Uint16(clx[1:]))
		if skip > len(clx) {
			return ErrInvalid
		}
		clx = clx[skip:]
	}
	if len(clx) < 9 || clx[0] != 2 {
		return ErrInvalid
	}
	n := int(le.Uint32(clx[1:]))
	if n > len(clx)-5 || n < 4 || (n-4)%12 != 0 {
		return ErrInvalid
	}
	count := (n - 4) / 12
	cp := clx[5:]
	pieces := cp[4*(count+1):]
	end := int(le.Uint32(doc[76:]))
	if end > maxDocumentText {
		return ErrLimit
	}
	pages := 1
	for i := 0; i < count; i++ {
		from, to := int(le.Uint32(cp[i*4:])), int(le.Uint32(cp[i*4+4:]))
		if from >= end {
			break
		}
		if from >= to {
			return ErrInvalid
		}
		length := min(end, to) - from
		fc := le.Uint32(pieces[8*i+2:])
		pos := int(fc & 0x3fffffff)
		wide := fc&0x40000000 == 0
		if wide {
			length *= 2
		} else {
			pos /= 2
		}
		if pos > len(doc) || length > len(doc)-pos {
			return ErrInvalid
		}
		b := doc[pos : pos+length]
		var value string
		if wide {
			value = unicodeText(b, true)
		} else {
			value, _ = charmap.Windows1252.NewDecoder().String(string(b))
		}
		pages += strings.Count(value, "\f")
		if pages > d.limit {
			return ErrLimit
		}
		value = strings.Map(func(r rune) rune {
			switch r {
			case '\r', '\f', '\v':
				return '\n'
			case 7:
				return '\t'
			}
			if r < 32 && r != '\t' && r != '\n' {
				return -1
			}
			return r
		}, value)
		if err := d.write(value); err != nil {
			return err
		}
	}
	return nil
}

// Walk typed PowerPoint records, never treating arbitrary binary data as text.
func (d *officeDocument) powerPoint(data []byte) error {
	if len(data) < 8 {
		return ErrInvalid
	}
	slides := 0
	var walk func([]byte, int, bool) error
	walk = func(b []byte, depth int, inSlide bool) error {
		if depth > 64 {
			return ErrLimit
		}
		for len(b) >= 8 {
			if err := d.ctx.Err(); err != nil {
				return err
			}
			flags, kind, size := le.Uint16(b), le.Uint16(b[2:]), int(le.Uint32(b[4:]))
			if size > len(b)-8 {
				return ErrInvalid
			}
			record := b[8 : 8+size]
			b = b[8+size:]
			if kind == 1006 { // SlideContainer
				slides++
				if slides > d.limit {
					return ErrLimit
				}
			}
			if flags&15 == 15 {
				if kind == 1016 || kind == 1008 || kind == 4080 && flags>>4 != 0 {
					continue
				}
				if err := walk(record, depth+1, inSlide || kind == 1006 || kind == 4080); err != nil {
					return err
				}
			} else if inSlide && (kind == 4000 || kind == 4008) {
				if size > maxDocumentText {
					return ErrLimit
				}
				if err := d.write(strings.ReplaceAll(unicodeText(record, kind == 4000), "\r", "\n") + "\n"); err != nil {
					return err
				}
			}
		}
		return nil
	}
	return walk(data, 0, false)
}
