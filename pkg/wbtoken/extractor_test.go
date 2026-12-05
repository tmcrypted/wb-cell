package wbtoken

import (
	"encoding/base64"
	"encoding/json"
	"testing"
)

func createDummyJWT(payload map[string]interface{}) string {
	hdr := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`))
	pBytes, _ := json.Marshal(payload)
	pay := base64.RawURLEncoding.EncodeToString(pBytes)
	sig := base64.RawURLEncoding.EncodeToString([]byte("dummy_signature_300_chars_long_long_long_long_long_long_long_long_long_long_long_long_long_long_long_long_long_long_long_long_long_long_long_long_long_long_long_long_long_long_long_long_long_long_long_long_long_long_long_long_long_long_long_long_long_long_long_long_long_long_long_long_long_long_long_long_long"))
	return hdr + "." + pay + "." + sig
}

func TestParseWBToken(t *testing.T) {
	t1 := createDummyJWT(map[string]interface{}{
		"sid":        "bf4f2d90-1234",
		"pid":        164003,
		"is_refresh": true,
		"exp":        1798622379,
	})

	info, ok := parseWBToken(t1, 164003)
	if !ok {
		t.Fatalf("expected valid token, got ok=false")
	}
	if !info.IsRefresh {
		t.Errorf("expected is_refresh=true, got false")
	}
	if info.Exp != 1798622379 {
		t.Errorf("expected exp=1798622379, got %d", info.Exp)
	}

	// Wrong expected PID
	_, ok = parseWBToken(t1, 999999)
	if ok {
		t.Errorf("expected rejection for mismatched PID, but was accepted")
	}
}
