package web

import "testing"

func TestSessionSignatureRoundTripAndTamper(t *testing.T) {
	s := sessions{secret: []byte("0123456789abcdef0123456789abcdef")}
	v := s.sign(42)
	if id, ok := s.verify(v); !ok || id != 42 {
		t.Fatalf("round trip failed: %d %v", id, ok)
	}
	for _, bad := range []string{"", "42", "43" + v[2:], v + "x", "abc.def", "-1." + v[3:]} {
		if _, ok := s.verify(bad); ok {
			t.Fatalf("tampered value %q accepted", bad)
		}
	}
	other := sessions{secret: []byte("ffffffffffffffffffffffffffffffff")}
	if _, ok := other.verify(v); ok {
		t.Fatal("value signed with a different secret accepted")
	}
}
