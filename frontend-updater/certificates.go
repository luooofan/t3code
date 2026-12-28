package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"time"
)

func certificate(host string, ca *x509.Certificate, key *ecdsa.PrivateKey) ([]byte, []byte, error) {
	now := time.Now()
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return nil, nil, err
	}
	secret, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	leaf := &x509.Certificate{Subject: pkix.Name{CommonName: host}, SerialNumber: serial, NotBefore: now.Add(-5 * time.Minute), NotAfter: now.AddDate(0, 5, 0), BasicConstraintsValid: true, KeyUsage: x509.KeyUsageDigitalSignature}
	if ca == nil {
		leaf.IsCA = true
		leaf.KeyUsage |= x509.KeyUsageCertSign
		leaf.MaxPathLenZero = true
		leaf.NotAfter = now.AddDate(5, 0, 0)
		ca = leaf
		key = secret
	} else {
		if leaf.NotAfter.After(ca.NotAfter) {
			return nil, nil, errors.New("original CA expires too soon, no trust change made")
		}
		leaf.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}
		if ip := net.ParseIP(host); ip != nil {
			leaf.IPAddresses = []net.IP{ip}
		} else {
			leaf.DNSNames = []string{host}
		}
	}
	der, err := x509.CreateCertificate(rand.Reader, leaf, ca, secret.Public(), key)
	if err != nil {
		return nil, nil, err
	}
	raw, err := x509.MarshalECPrivateKey(secret)
	if err != nil {
		return nil, nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: raw}), nil
}

func (s site) issue(renew bool) error {
	caPath, keyPath := filepath.Join(s.Prefix, "ca.crt"), filepath.Join(s.Prefix, "ca.key")
	if !renew && !exists(caPath) && !exists(keyPath) {
		cert, key, err := certificate("T3 local HTTPS CA", nil, nil)
		if err != nil {
			return err
		}
		if err = writeAtomic(keyPath, key); err != nil {
			return err
		}
		if err = writeAtomic(caPath, cert); err != nil {
			return err
		}
	}
	cert, leafKey, err := s.newLeaf()
	if err != nil {
		return err
	}
	if err = writeAtomic(s.Key, leafKey); err != nil {
		return err
	}
	return writeAtomic(s.Cert, cert)
}

func (s site) newLeaf() ([]byte, []byte, error) {
	caPath, keyPath := filepath.Join(s.Prefix, "ca.crt"), filepath.Join(s.Prefix, "ca.key")
	raw, e := os.ReadFile(caPath)
	secret, f := os.ReadFile(keyPath)
	block, _ := pem.Decode(raw)
	priv, _ := pem.Decode(secret)
	if e != nil || f != nil || block == nil || priv == nil {
		return nil, nil, errors.New("original CA required; never regenerate an existing identity")
	}
	root, e := x509.ParseCertificate(block.Bytes)
	key, f := x509.ParseECPrivateKey(priv.Bytes)
	if e != nil || f != nil {
		return nil, nil, errors.New("invalid original CA pair")
	}
	return certificate(s.Host, root, key)
}
