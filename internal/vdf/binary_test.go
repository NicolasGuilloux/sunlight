package vdf

import (
	"encoding/binary"
	"errors"
	"testing"
)

func sampleTree() *Node {
	root := NewObject("")
	app := root.Add(NewObject("appinfo"))
	app.Add(NewValue("appid", "570"))
	common := app.Add(NewObject("common"))
	common.Add(NewValue("name", "Dota 2"))
	common.Add(NewValue("type", "Game"))
	return root
}

func TestBinaryRoundTripInlineKeys(t *testing.T) {
	data := BinaryEncoder{}.Encode(nil, sampleTree())
	got, n, err := BinaryDecoder{}.Decode(data)
	if err != nil {
		t.Fatal(err)
	}
	if n != len(data) {
		t.Errorf("consumed %d of %d bytes", n, len(data))
	}
	if name := got.String("appinfo", "common", "name"); name != "Dota 2" {
		t.Errorf("name = %q", name)
	}
}

func TestBinaryRoundTripStringTable(t *testing.T) {
	var table []string
	data := BinaryEncoder{Table: &table}.Encode(nil, sampleTree())
	got, _, err := BinaryDecoder{StringTable: table}.Decode(data)
	if err != nil {
		t.Fatal(err)
	}
	if typ := got.String("appinfo", "common", "type"); typ != "Game" {
		t.Errorf("type = %q", typ)
	}
}

func TestBinaryNumericTypes(t *testing.T) {
	var b []byte
	b = append(b, binInt32)
	b = append(b, "i32\x00"...)
	b = binary.LittleEndian.AppendUint32(b, uint32(0xFFFFFFFF)) // -1
	b = append(b, binUint64)
	b = append(b, "u64\x00"...)
	b = binary.LittleEndian.AppendUint64(b, 76561197960287930)
	b = append(b, binEnd)
	got, _, err := BinaryDecoder{}.Decode(b)
	if err != nil {
		t.Fatal(err)
	}
	if v := got.Int64("i32"); v != -1 {
		t.Errorf("i32 = %d", v)
	}
	if v := got.String("u64"); v != "76561197960287930" {
		t.Errorf("u64 = %s", v)
	}
}

func TestBinaryTruncated(t *testing.T) {
	data := BinaryEncoder{}.Encode(nil, sampleTree())
	for i := 0; i < len(data)-1; i++ {
		if _, _, err := (BinaryDecoder{}).Decode(data[:i]); err == nil {
			t.Fatalf("decode of %d/%d bytes succeeded", i, len(data))
		} else if !errors.Is(err, ErrTruncated) {
			// Other errors (like bad type markers) are fine too, as long as it fails.
			continue
		}
	}
}
