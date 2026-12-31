package naive

import (
	"crypto/rand"
	"encoding/binary"
	"io"
	"net/http"
	"strings"
	"sync"
)

// The first eight frames in each direction carry a uint16 payload length,
// a uint8 padding length, the payload and zero or more padding bytes.
const frameCount = 8

// Each direction owns its buffer until the stream finishes.
var streamBuffers = sync.Pool{New: func() any { return new([64 << 10]byte) }}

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
		// Match forwardproxy's 16 random symbols and 30..61 byte header.
		var b [61]byte
		rand.Read(b[:17])
		n := 30 + int(b[16]&31)
		const alphabet = "!#$()+<>?@[]^\x60{}"
		for i := range 16 {
			b[i] = alphabet[b[i]&15]
		}
		for i := 16; i < n; i++ {
			b[i] = '~'
		}
		reply.Set("Padding", string(b[:n]))
	}
	return padded, true
}

func upload(dst io.Writer, src io.Reader, padded bool) error {
	buf := streamBuffers.Get().(*[64 << 10]byte)
	defer streamBuffers.Put(buf)
	if padded {
		var header [3]byte
		var padding [255]byte
		for range frameCount {
			if _, err := io.ReadFull(src, header[:]); err != nil {
				if err == io.EOF {
					return nil
				}
				return err
			}
			payload := buf[:binary.BigEndian.Uint16(header[:])]
			if _, err := io.ReadFull(src, payload); err != nil {
				return err
			}
			if _, err := io.ReadFull(src, padding[:header[2]]); err != nil {
				return err
			}
			if len(payload) > 0 {
				if n, err := dst.Write(payload); err != nil {
					return err
				} else if n != len(payload) {
					return io.ErrShortWrite
				}
			}
		}
	}
	_, err := io.CopyBuffer(dst, src, buf[:])
	return err
}

func download(w http.ResponseWriter, src io.Reader, padded bool) {
	controller := http.NewResponseController(w)
	buf := streamBuffers.Get().(*[64 << 10]byte)
	defer streamBuffers.Put(buf)
	frames := 0
	for {
		data := buf[:]
		if padded && frames < frameCount {
			rand.Read(buf[2:3])
			data = buf[3 : len(buf)-int(buf[2])]
		}
		n, err := src.Read(data)
		if n > 0 {
			data = data[:n]
			if padded && frames < frameCount {
				frames++
				binary.BigEndian.PutUint16(buf[:2], uint16(n))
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
