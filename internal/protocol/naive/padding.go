package naive

import (
	"crypto/rand"
	"encoding/binary"
	"io"
	"net/http"
	"strings"
)

// The first eight frames in each direction carry a uint16 payload length,
// a uint8 padding length, the payload and zero or more padding bytes.
const frameCount = 8

func negotiate(h, reply http.Header) (bool, bool) {
	padded := h.Values("Padding") != nil
	if types := h.Values("Padding-Type-Request"); len(types) > 0 {
		first, _, _ := strings.Cut(types[0], ",")
		switch strings.TrimSpace(first) {
		case "1":
			padded = true
		case "0":
			padded = false
		default:
			return false, false
		}
		reply.Set("Padding-Type-Reply", strings.TrimSpace(first))
	}
	if padded {
		var b [63]byte
		rand.Read(b[:])
		const alphabet = "!#$()+<>?@[]^~{}"
		for i := range b[:62] {
			b[i] = alphabet[b[i]&15]
		}
		reply.Set("Padding", string(b[:30+int(b[62])%33]))
	}
	return padded, true
}

func upload(dst io.Writer, src io.Reader, padded bool) error {
	if padded {
		var header [3]byte
		for range frameCount {
			if _, err := io.ReadFull(src, header[:]); err != nil {
				if err == io.EOF {
					return nil
				}
				return err
			}
			if _, err := io.CopyN(dst, src, int64(binary.BigEndian.Uint16(header[:]))); err != nil {
				return err
			}
			if _, err := io.CopyN(io.Discard, src, int64(header[2])); err != nil {
				return err
			}
		}
	}
	_, err := io.Copy(dst, src)
	return err
}

func download(w http.ResponseWriter, src io.Reader, padded bool) {
	controller := http.NewResponseController(w)
	buf := make([]byte, 3+32768+255)
	for i := 0; ; i++ {
		n, err := src.Read(buf[3 : 3+32768])
		if n > 0 {
			data := buf[3 : 3+n]
			if padded && i < frameCount {
				binary.BigEndian.PutUint16(buf, uint16(n))
				rand.Read(buf[2:3])
				data = buf[:3+n+int(buf[2])]
				clear(data[3+n:])
			}
			if _, e := w.Write(data); e != nil || controller.Flush() != nil {
				return
			}
		}
		if err != nil {
			return
		}
	}
}
