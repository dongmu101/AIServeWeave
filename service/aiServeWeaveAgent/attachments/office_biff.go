package attachments

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// BIFF8 stores strings once per workbook, then points cells at their indexes.
// A CONTINUE record can switch between compressed and UTF-16 characters.
type stringTableReader struct {
	chunk, rest []byte
}

func (r *stringTableReader) next() bool {
	if len(r.rest) < 4 || le.Uint16(r.rest) != 0x3c {
		return false
	}
	n := int(le.Uint16(r.rest[2:]))
	if n == 0 || n > len(r.rest)-4 {
		return false
	}
	r.chunk, r.rest = r.rest[4:4+n], r.rest[4+n:]
	return true
}

func (r *stringTableReader) take(n int) ([]byte, error) {
	if n > maxDocumentText {
		return nil, ErrLimit
	}
	var out []byte
	for n > 0 {
		if len(r.chunk) == 0 && !r.next() {
			return nil, ErrInvalid
		}
		k := min(n, len(r.chunk))
		out = append(out, r.chunk[:k]...)
		r.chunk = r.chunk[k:]
		n -= k
	}
	return out, nil
}

func (r *stringTableReader) value() (string, error) {
	h, err := r.take(3)
	if err != nil {
		return "", err
	}
	count := int(le.Uint16(h))
	wide := h[2]&1 != 0
	skip := 0
	if h[2]&8 != 0 {
		b, err := r.take(2)
		if err != nil {
			return "", err
		}
		skip += 4 * int(le.Uint16(b))
	}
	if h[2]&4 != 0 {
		b, err := r.take(4)
		if err != nil {
			return "", err
		}
		skip += int(le.Uint32(b))
	}
	var value strings.Builder
	for count > 0 {
		if len(r.chunk) == 0 {
			if !r.next() {
				return "", ErrInvalid
			}
			wide = r.chunk[0]&1 != 0
			r.chunk = r.chunk[1:]
		}
		width := 1
		if wide {
			width = 2
		}
		chars := min(count, len(r.chunk)/width)
		if chars == 0 {
			return "", ErrInvalid
		}
		value.WriteString(unicodeText(r.chunk[:chars*width], wide))
		r.chunk = r.chunk[chars*width:]
		count -= chars
	}
	_, err = r.take(skip)
	return value.String(), err
}

func rkNumber(v uint32) float64 {
	n := math.Float64frombits(uint64(v&^3) << 32)
	if v&2 != 0 {
		n = float64(int32(v) >> 2)
	}
	if v&1 != 0 {
		n /= 100
	}
	return n
}

// Read worksheet records only. Skip macros, hidden sheets and formula code.
func (d *officeDocument) biffWorkbook(data []byte) error {
	if len(data) < 8 || le.Uint16(data) != 0x809 || le.Uint16(data[4:]) != 0x600 {
		return ErrInvalid
	}
	sheets := map[int]string{}
	var shared []string
	active := false
	for pos := 0; pos+4 <= len(data); {
		if err := d.ctx.Err(); err != nil {
			return err
		}
		kind, n := le.Uint16(data[pos:]), int(le.Uint16(data[pos+2:]))
		if n > len(data)-pos-4 {
			return ErrInvalid
		}
		b := data[pos+4 : pos+4+n]
		name := sheets[pos]
		pos += 4 + n
		switch kind {
		case 0x2f:
			return ErrInvalid // FILEPASS
		case 0x85: // BoundSheet8
			if n < 8 {
				return ErrInvalid
			}
			if b[4] != 0 || b[5] != 0 {
				continue
			}
			length := int(b[6])
			wide := b[7]&1 != 0
			if wide {
				length *= 2
			}
			if length > n-8 {
				return ErrInvalid
			}
			sheets[int(le.Uint32(b))] = unicodeText(b[8:8+length], wide)
			if len(sheets) > d.limit {
				return ErrLimit
			}
		case 0xfc: // SST
			if n < 8 || shared != nil {
				return ErrInvalid
			}
			count := int(le.Uint32(b[4:]))
			if count > 250000 {
				return ErrLimit
			}
			r := stringTableReader{chunk: b[8:], rest: data[pos:]}
			shared = make([]string, 0, count)
			size := 0
			for range count {
				if err := d.ctx.Err(); err != nil {
					return err
				}
				value, err := r.value()
				if err != nil {
					return err
				}
				size += len(value)
				if size > maxDocumentText {
					return ErrLimit
				}
				shared = append(shared, value)
			}
		case 0x809:
			active = name != ""
			if active {
				fmt.Fprintf(&d.text, "\nSheet: %s\n", name)
			}
		case 0xa:
			active = false
		default:
			if !active || n < 6 {
				continue
			}
			row, col := int(le.Uint16(b))+1, int(le.Uint16(b[2:]))+1
			write := func(value string) error {
				line := fmt.Sprintf("R%dC%d: %s\n", row, col, value)
				col++
				return d.write(line)
			}
			var value string
			switch kind {
			case 0xfd: // LABELSST
				if n < 10 {
					return ErrInvalid
				}
				index := int(le.Uint32(b[6:]))
				if index >= len(shared) {
					return ErrInvalid
				}
				value = shared[index]
			case 0x203, 6: // NUMBER or numeric cached FORMULA
				if n < 14 {
					return ErrInvalid
				}
				if kind == 6 && le.Uint16(b[12:]) == 0xffff {
					continue
				}
				value = strconv.FormatFloat(math.Float64frombits(le.Uint64(b[6:])), 'g', -1, 64)
			case 0x27e, 0xbd: // RK / MULRK
				end := n
				if kind == 0xbd {
					end -= 2
				}
				if end < 10 || (end-4)%6 != 0 {
					return ErrInvalid
				}
				for offset := 6; offset < end; offset += 6 {
					v := rkNumber(le.Uint32(b[offset:]))
					if err := write(strconv.FormatFloat(v, 'g', -1, 64)); err != nil {
						return err
					}
				}
				continue
			case 0x205:
				if n < 8 || b[7] != 0 {
					continue
				}
				value = strconv.FormatBool(b[6] != 0)
			default:
				continue
			}
			if value != "" {
				if err := write(value); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
