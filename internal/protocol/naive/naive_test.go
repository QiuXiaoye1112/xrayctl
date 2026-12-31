package naive

import (
	"bytes"
	"encoding/binary"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/QiuXiaoye1112/xrayctl/internal/protocol"
)

func TestPaddingNegotiation(t *testing.T) {
	for _, tc := range []struct {
		request, reply string
		padded, ok     bool
	}{
		{"", "", true, true}, {"1, 0", "1", true, true}, {"0", "0", false, true}, {"2", "", false, false},
	} {
		h, reply := http.Header{}, http.Header{}
		h.Set("Padding", "legacy")
		if tc.request != "" {
			h.Set("Padding-Type-Request", tc.request)
		}
		padded, ok := negotiate(h, reply)
		n := len(reply.Get("Padding"))
		if padded != tc.padded || ok != tc.ok || reply.Get("Padding-Type-Reply") != tc.reply || padded && (n < 30 || n > 61) || !padded && n != 0 {
			t.Errorf("%+v: %v", tc, reply)
		}
	}
}

func TestPaddingBoundary(t *testing.T) {
	var wire bytes.Buffer
	for i := range 8 {
		wire.Write([]byte{0, 1, 2, byte(i), 0, 0})
	}
	wire.WriteString("raw")
	var got bytes.Buffer
	if err := upload(&got, iotest.OneByteReader(&wire), true); err != nil || got.String() != "\x00\x01\x02\x03\x04\x05\x06\x07raw" {
		t.Fatal(err, got.Bytes())
	}
	for _, bad := range []string{"\x00", "\x00\x01\x00", "\x00\x00\xff!"} {
		if upload(io.Discard, strings.NewReader(bad), true) == nil {
			t.Fatal("truncated frame")
		}
	}
	w := httptest.NewRecorder()
	download(w, iotest.OneByteReader(strings.NewReader("12345678raw")), true)
	for i := range 8 {
		h := w.Body.Next(3)
		if len(h) != 3 || binary.BigEndian.Uint16(h) != 1 || !bytes.Equal(w.Body.Next(1), []byte{byte('1' + i)}) {
			t.Fatal(i)
		}
		if !bytes.Equal(w.Body.Next(int(h[2])), make([]byte, int(h[2]))) {
			t.Fatal("invalid padding")
		}
	}
	if w.Body.String() != "raw" {
		t.Fatal("raw stream boundary")
	}
}

func TestTruncatedPaddingDoesNotForwardPayload(t *testing.T) {
	var dst bytes.Buffer
	err := upload(&dst, bytes.NewReader([]byte{0, 1, 2, 42, 0}), true)
	if err == nil || dst.Len() != 0 {
		t.Fatalf("partial frame forwarded: %x, %v", dst.Bytes(), err)
	}
}

func TestShare(t *testing.T) {
	const name = "测试用户"
	const password = "a+b:@ /?"
	in := Build("node", "::", 443, 10342, "cert", "key", "any.test", object{"xrayctlLabel": name, "email": "internal", "auth": password, "id": protocol.GenerateUUID("")})
	_, _, links, err := NewProtocol().ShareLinks(&protocol.ShareContext{Inbound: in, Tag: "node", Filter: name, URIHost: "any.test", SharePort: 443})
	if err != nil || len(links) != 1 {
		t.Fatal(err)
	}
	u, err := url.Parse(links[0].URI)
	if err != nil {
		t.Fatal(err)
	}
	pw, ok := u.User.Password()
	if u.Scheme != "naive+https" || u.Host != "any.test:443" || u.User.Username() != name || !ok || pw != password || u.Fragment != "node-"+name {
		t.Fatal("share mismatch")
	}
}
