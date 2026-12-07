package svc

import (
	"bytes"
	"path/filepath"
	"testing"
)

const testAccessSecret = "0123456789abcdef0123456789abcdef"

func TestDeriveMasterKeyIsStablePerFeature(t *testing.T) {
	a, err := deriveMasterKey(testAccessSecret, tenantStorageKeyInfo)
	if err != nil {
		t.Fatal(err)
	}
	again, _ := deriveMasterKey(testAccessSecret, tenantStorageKeyInfo)
	ark, _ := deriveMasterKey(testAccessSecret, arkKeyInfo)
	other, _ := deriveMasterKey(testAccessSecret+"x", tenantStorageKeyInfo)
	if len(a) != 32 {
		t.Fatalf("derived key is %d bytes, want 32", len(a))
	}
	if !bytes.Equal(a, again) {
		t.Fatal("the same secret and feature derived different keys")
	}
	if bytes.Equal(a, ark) {
		t.Fatal("two features derived the same key")
	}
	if bytes.Equal(a, other) {
		t.Fatal("two access secrets derived the same key")
	}
}

func TestFeatureSecretsPrefersConfiguredKey(t *testing.T) {
	if _, err := featureSecrets("", "", testAccessSecret, arkKeyInfo); err != nil {
		t.Fatalf("no configured key: %v", err)
	}
	if _, err := featureSecrets("not-a-key", "", testAccessSecret, arkKeyInfo); err == nil {
		t.Fatal("a malformed inline key was not refused")
	}
	if _, err := featureSecrets("", filepath.Join(t.TempDir(), "missing"), testAccessSecret, arkKeyInfo); err == nil {
		t.Fatal("a missing key file was not refused")
	}
}
