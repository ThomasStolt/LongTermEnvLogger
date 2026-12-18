package main

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/binary"
	"encoding/pem"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func testKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// signLikeSigningPy builds data ‖ signature ‖ uint32 LE length, like tools/signing.py of the ESP8266 core.
func signLikeSigningPy(t *testing.T, k *rsa.PrivateKey, data []byte) []byte {
	t.Helper()
	h := sha256.Sum256(data)
	sig, err := rsa.SignPKCS1v15(rand.Reader, k, crypto.SHA256, h[:])
	if err != nil {
		t.Fatal(err)
	}
	out := append(append([]byte{}, data...), sig...)
	return binary.LittleEndian.AppendUint32(out, uint32(len(sig)))
}

func TestVerifyImage(t *testing.T) {
	k, other := testKey(t), testKey(t)
	img := signLikeSigningPy(t, k, []byte("firmware"))
	if err := VerifyImage(img, &k.PublicKey); err != nil {
		t.Fatal(err)
	}
	if err := VerifyImage([]byte("firmware"), &k.PublicKey); err == nil {
		t.Fatal("unsigned image accepted")
	}
	if err := VerifyImage(img, &other.PublicKey); err == nil {
		t.Fatal("image of a foreign key accepted")
	}
	img[0] ^= 1
	if err := VerifyImage(img, &k.PublicKey); err == nil {
		t.Fatal("tampered image accepted")
	}
}

func TestLoadPublicKeyFromPEM(t *testing.T) {
	k := testKey(t)
	der, _ := x509.MarshalPKIXPublicKey(&k.PublicKey)
	pub, err := LoadPublicKey(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
	if err != nil || !pub.Equal(&k.PublicKey) {
		t.Fatal(err)
	}
	if _, err := LoadPublicKey([]byte("not a key")); err == nil {
		t.Fatal("garbage accepted")
	}
}

// Cross-check with the real signing.py and openssl; skipped where the ESP8266 core is not installed.
func TestSigningPyFormat(t *testing.T) {
	py, _ := filepath.Glob(os.ExpandEnv("$HOME/Library/Arduino15/packages/esp8266/hardware/esp8266/*/tools/signing.py"))
	if len(py) == 0 {
		t.Skip("ESP8266 Arduino core not installed")
	}
	if _, err := exec.LookPath("openssl"); err != nil {
		t.Skip("openssl not installed")
	}
	dir := t.TempDir()
	run := func(name string, args ...string) {
		cmd := exec.Command(name, args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s %v: %v\n%s", name, args, err, out)
		}
	}
	run("openssl", "genrsa", "-out", "private.key", "2048")
	run("openssl", "rsa", "-in", "private.key", "-pubout", "-out", "public.key")
	if err := os.WriteFile(filepath.Join(dir, "fw.bin"), []byte("firmware image"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("python3", py[len(py)-1], "--mode", "sign", "--privatekey", "private.key", "--bin", "fw.bin", "--out", "fw.signed")
	pemBytes, _ := os.ReadFile(filepath.Join(dir, "public.key"))
	pub, err := LoadPublicKey(pemBytes)
	if err != nil {
		t.Fatal(err)
	}
	img, _ := os.ReadFile(filepath.Join(dir, "fw.signed"))
	if err := VerifyImage(img, pub); err != nil {
		t.Fatal(err)
	}
}
