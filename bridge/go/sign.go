package main

import (
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/binary"
	"encoding/pem"
	"errors"
)

// LoadPublicKey reads public.key as written by `openssl rsa -pubout` (PEM, SubjectPublicKeyInfo).
func LoadPublicKey(pemBytes []byte) (*rsa.PublicKey, error) {
	b, _ := pem.Decode(pemBytes)
	if b == nil {
		return nil, errors.New("public.key: no PEM block")
	}
	k, err := x509.ParsePKIXPublicKey(b.Bytes)
	if err != nil {
		return nil, err
	}
	rk, ok := k.(*rsa.PublicKey)
	if !ok {
		return nil, errors.New("public.key: not an RSA key")
	}
	return rk, nil
}

// VerifyImage checks an image signed by the ESP8266 core's signing.py:
// data ‖ signature (RSA PKCS#1 v1.5 over SHA-256 of data) ‖ signature length (uint32, little-endian).
func VerifyImage(img []byte, pub *rsa.PublicKey) error {
	n := pub.Size()
	if len(img) < n+4 || binary.LittleEndian.Uint32(img[len(img)-4:]) != uint32(n) {
		return errors.New("image has no signature of the expected length (unsigned?)")
	}
	data, sig := img[:len(img)-4-n], img[len(img)-4-n:len(img)-4]
	h := sha256.Sum256(data)
	if err := rsa.VerifyPKCS1v15(pub, crypto.SHA256, h[:], sig); err != nil {
		return errors.New("signature does not match public.key")
	}
	return nil
}
