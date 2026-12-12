package migrate

import (
	"bytes"
	"testing"
)

func TestRoundTrip(t *testing.T) {
	payload := []byte(`{"hello":"world","items":[1,2,3,4,5]}`)

	// Auto mode.
	enc, err := Encode(payload, "")
	if err != nil {
		t.Fatalf("encode auto: %v", err)
	}
	dec, hdr, err := Decode(string(enc), "")
	if err != nil {
		t.Fatalf("decode auto: %v", err)
	}
	if !bytes.Equal(dec, payload) {
		t.Fatalf("auto round-trip mismatch")
	}
	if hdr.Mode != modeAuto {
		t.Fatalf("expected auto mode, got %s", hdr.Mode)
	}

	// Password mode.
	encPwd, err := Encode(payload, "s3cret")
	if err != nil {
		t.Fatalf("encode pwd: %v", err)
	}
	dec2, hdr2, err := Decode(string(encPwd), "s3cret")
	if err != nil {
		t.Fatalf("decode pwd: %v", err)
	}
	if !bytes.Equal(dec2, payload) {
		t.Fatalf("pwd round-trip mismatch")
	}
	if hdr2.Mode != modePwd {
		t.Fatalf("expected pwd mode, got %s", hdr2.Mode)
	}

	// Wrong password rejected.
	if _, _, err := Decode(string(encPwd), "wrong"); err == nil {
		t.Fatalf("wrong password should have failed")
	}

	// Peek works without the key.
	peek, err := PeekEnvelope(string(encPwd))
	if err != nil {
		t.Fatalf("peek: %v", err)
	}
	if peek.Mode != modePwd {
		t.Fatalf("peek mode = %s, want pwd", peek.Mode)
	}
}
