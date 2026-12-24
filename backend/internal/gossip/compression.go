package gossip

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"io"
)

const compressed = uint32(1 << 31)

func packPage(data []byte) ([]byte, bool) {
	if len(data) < 256 || len(data) > maxPage {
		return data, false
	}
	var buf bytes.Buffer
	buf.Write(binary.BigEndian.AppendUint32(nil, uint32(len(data))))
	w, _ := zlib.NewWriterLevel(&buf, zlib.BestSpeed)
	_, _ = w.Write(data)
	_ = w.Close()
	if buf.Len() >= len(data) {
		return data, false
	}
	return buf.Bytes(), true
}

func unpackPage(data []byte) []byte {
	if len(data) < 4 || len(data) > maxPage {
		return nil
	}
	size := binary.BigEndian.Uint32(data)
	if size == 0 || size > maxPage {
		return nil
	}
	src := bytes.NewReader(data[4:])
	r, err := zlib.NewReader(src)
	if err != nil {
		return nil
	}
	defer func() { _ = r.Close() }()
	page := make([]byte, size)
	if _, err := io.ReadFull(r, page); err != nil {
		return nil
	}
	// Require the checksum and EOF exactly at the advertised size.
	if n, err := r.Read(page[:1:1]); n != 0 || err != io.EOF || src.Len() != 0 {
		return nil
	}
	return page
}
