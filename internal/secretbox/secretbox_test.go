package secretbox

import (
	"strings"
	"testing"
)

func TestSealOpenRoundTrip(t *testing.T) {
	key, err := GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	box, err := New(key)
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := box.Seal("sk-secret-value", "account:1:secret")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(sealed), "sk-secret-value") {
		t.Fatal("plaintext leaked into ciphertext")
	}
	got, err := box.Open(sealed, "account:1:secret")
	if err != nil {
		t.Fatal(err)
	}
	if got != "sk-secret-value" {
		t.Fatalf("got %q", got)
	}
	if _, err := box.Open(sealed, "account:2:secret"); err == nil {
		t.Fatal("expected aad mismatch to fail")
	}
}

func TestParseKey(t *testing.T) {
	key, _ := GenerateKey()
	encoded := EncodeKey(key)
	got, err := ParseKey(encoded)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(key) {
		t.Fatal("round trip mismatch")
	}
	if _, err := ParseKey("too-short"); err == nil {
		t.Fatal("expected error for short key")
	}
}

func TestMask(t *testing.T) {
	cases := map[string]string{
		"sk-test-secret-not-real":                             "sk-…real",
		"nap_test_token_not_real":                             "nap_…real",
		"Ab0123456789cdefghijklmnopq/rst":                     "Ab…/rst",
		"https://open.feishu.cn/open-apis/bot/v2/hook/abc123": "https://open.feishu.cn/…",
		"short":  "…",
		"sk-123": "…",
		"":       "",
	}
	for in, want := range cases {
		if got := Mask(in); got != want {
			t.Errorf("Mask(%q) = %q, want %q", in, got, want)
		}
	}
}
