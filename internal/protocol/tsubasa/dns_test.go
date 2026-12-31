package tsubasa

import (
	"bytes"
	"encoding/hex"
	"testing"
)

func TestRuleDNSFilter(t *testing.T) {
	p, err := hex.DecodeString("4500003c0157000040116d4e0a090002010101017e59003500283b49ab12010000010000000000000377777706676f6f676c6503636f6d0000010001")
	if err != nil {
		t.Fatal(err)
	}
	if ip, ok := dnsTarget(p); !ok || ip.String() != "1.1.1.1" {
		t.Fatal(ip)
	}
	for n := 0; n < len(p); n++ {
		if _, ok := dnsTarget(p[:n]); ok {
			t.Fatal("truncated packet", n)
		}
	}
	for _, tc := range []struct {
		offset int
		value  byte
	}{
		{0, 0x65}, {6, 0x20}, {7, 1}, {9, 6}, {16, 127}, {16, 10}, {23, 54}, {25, 39}, {30, 0x81}, {33, 0},
	} {
		bad := bytes.Clone(p)
		bad[tc.offset] = tc.value
		if _, ok := dnsTarget(bad); ok {
			t.Fatalf("accepted invalid field %+v", tc)
		}
	}
}
