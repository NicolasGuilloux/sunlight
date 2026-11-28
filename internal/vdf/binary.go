package vdf

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"strconv"
)

// Binary KeyValues type markers.
const (
	binObject  = 0x00
	binString  = 0x01
	binInt32   = 0x02
	binFloat32 = 0x03
	binPointer = 0x04
	binWString = 0x05
	binColor   = 0x06
	binUint64  = 0x07
	binEnd     = 0x08
	binInt64   = 0x0A
	binEndAlt  = 0x0B
)

// ErrTruncated is returned when binary data ends in the middle of a node.
var ErrTruncated = errors.New("vdf: truncated binary data")

// BinaryDecoder decodes binary KeyValues. When StringTable is non-nil, keys
// are encoded as little-endian uint32 indexes into it (appinfo.vdf v29);
// otherwise keys are NUL-terminated strings.
type BinaryDecoder struct {
	StringTable []string
}

// Decode parses the children of an object from data until the matching end
// marker. It returns the object and the number of bytes consumed. Numeric
// values are stored as decimal strings so the Node accessors work unchanged.
func (d BinaryDecoder) Decode(data []byte) (*Node, int, error) {
	root := NewObject("")
	n, err := d.decodeInto(root, data, 0)
	return root, n, err
}

func (d BinaryDecoder) decodeInto(parent *Node, data []byte, depth int) (int, error) {
	if depth > 64 {
		return 0, fmt.Errorf("vdf: binary nesting too deep")
	}
	pos := 0
	for {
		if pos >= len(data) {
			return pos, ErrTruncated
		}
		typ := data[pos]
		pos++
		if typ == binEnd || typ == binEndAlt {
			return pos, nil
		}
		key, n, err := d.readKey(data[pos:])
		if err != nil {
			return pos, err
		}
		pos += n
		switch typ {
		case binObject:
			child := parent.Add(NewObject(key))
			n, err := d.decodeInto(child, data[pos:], depth+1)
			pos += n
			if err != nil {
				return pos, err
			}
		case binString:
			s, n, err := readCString(data[pos:])
			if err != nil {
				return pos, err
			}
			pos += n
			parent.Add(NewValue(key, s))
		case binInt32, binPointer, binColor:
			if len(data)-pos < 4 {
				return pos, ErrTruncated
			}
			v := int32(binary.LittleEndian.Uint32(data[pos:]))
			pos += 4
			parent.Add(NewValue(key, strconv.FormatInt(int64(v), 10)))
		case binFloat32:
			if len(data)-pos < 4 {
				return pos, ErrTruncated
			}
			v := math.Float32frombits(binary.LittleEndian.Uint32(data[pos:]))
			pos += 4
			parent.Add(NewValue(key, strconv.FormatFloat(float64(v), 'g', -1, 32)))
		case binUint64:
			if len(data)-pos < 8 {
				return pos, ErrTruncated
			}
			v := binary.LittleEndian.Uint64(data[pos:])
			pos += 8
			parent.Add(NewValue(key, strconv.FormatUint(v, 10)))
		case binInt64:
			if len(data)-pos < 8 {
				return pos, ErrTruncated
			}
			v := int64(binary.LittleEndian.Uint64(data[pos:]))
			pos += 8
			parent.Add(NewValue(key, strconv.FormatInt(v, 10)))
		case binWString:
			// UTF-16 NUL-terminated; not used by the fields we read, decode as ASCII.
			var sb []byte
			for {
				if len(data)-pos < 2 {
					return pos, ErrTruncated
				}
				ch := binary.LittleEndian.Uint16(data[pos:])
				pos += 2
				if ch == 0 {
					break
				}
				if ch < 0x80 {
					sb = append(sb, byte(ch))
				} else {
					sb = append(sb, '?')
				}
			}
			parent.Add(NewValue(key, string(sb)))
		default:
			return pos, fmt.Errorf("vdf: unknown binary type 0x%02x for key %q", typ, key)
		}
	}
}

func (d BinaryDecoder) readKey(data []byte) (string, int, error) {
	if d.StringTable == nil {
		return readCString(data)
	}
	if len(data) < 4 {
		return "", 0, ErrTruncated
	}
	idx := binary.LittleEndian.Uint32(data)
	if int(idx) >= len(d.StringTable) {
		return "", 4, fmt.Errorf("vdf: key index %d out of string table (%d)", idx, len(d.StringTable))
	}
	return d.StringTable[idx], 4, nil
}

func readCString(data []byte) (string, int, error) {
	i := bytes.IndexByte(data, 0)
	if i < 0 {
		return "", 0, ErrTruncated
	}
	return string(data[:i]), i + 1, nil
}

// BinaryEncoder writes binary KeyValues; it exists mainly to build test
// fixtures. Leaf values are written as strings. When Table is non-nil, keys are
// written as indexes and appended to the table as needed.
type BinaryEncoder struct {
	Table *[]string
}

// Encode appends the children of n followed by an end marker.
func (e BinaryEncoder) Encode(buf []byte, n *Node) []byte {
	for _, c := range n.Children {
		if c.isObject {
			buf = append(buf, binObject)
			buf = e.key(buf, c.Key)
			buf = e.Encode(buf, c)
			continue
		}
		buf = append(buf, binString)
		buf = e.key(buf, c.Key)
		buf = append(append(buf, c.Value...), 0)
	}
	return append(buf, binEnd)
}

func (e BinaryEncoder) key(buf []byte, k string) []byte {
	if e.Table == nil {
		return append(append(buf, k...), 0)
	}
	idx := -1
	for i, s := range *e.Table {
		if s == k {
			idx = i
			break
		}
	}
	if idx < 0 {
		*e.Table = append(*e.Table, k)
		idx = len(*e.Table) - 1
	}
	return binary.LittleEndian.AppendUint32(buf, uint32(idx))
}
