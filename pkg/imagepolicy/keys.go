package imagepolicy

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const maxKeyBytes = 64 << 10

// parseKeyMaterial reads one policy key. A scalar is PEM. A mapping is
// path and/or pem, relative paths resolved against the policy file.
func parseKeyMaterial(pemText, path, policyDir string) ([]crypto.PublicKey, error) {
	pemText = strings.TrimSpace(pemText)
	path = strings.TrimSpace(path)
	switch {
	case pemText != "" && path != "":
		return nil, errors.New("set path or pem, not both")
	case path != "":
		return readKeyFile(path, policyDir)
	case pemText != "":
		return parsePublicKeys([]byte(pemText))
	default:
		return nil, errors.New("key is empty")
	}
}

func readKeyFile(path, policyDir string) ([]crypto.PublicKey, error) {
	path = filepath.Join(policyDir, path)
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("read key %s: %w", path, err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("read key %s: %w", path, err)
	}
	if st.IsDir() {
		return nil, fmt.Errorf("read key %s: is a directory", path)
	}
	if st.Size() > maxKeyBytes {
		return nil, fmt.Errorf("read key %s: larger than %d bytes", path, maxKeyBytes)
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxKeyBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read key %s: %w", path, err)
	}
	if int64(len(raw)) > maxKeyBytes {
		return nil, fmt.Errorf("read key %s: larger than %d bytes", path, maxKeyBytes)
	}
	keys, err := parsePublicKeys(raw)
	if err != nil {
		return nil, fmt.Errorf("read key %s: %w", path, err)
	}
	return keys, nil
}

func parsePublicKeys(raw []byte) ([]crypto.PublicKey, error) {
	var out []crypto.PublicKey
	rest := raw
	for {
		var block *pem.Block
		block, rest = pem.Decode(rest)
		if block == nil {
			break
		}
		key, err := parseOneKey(block)
		if err != nil {
			return nil, err
		}
		out = append(out, key)
	}
	if len(out) == 0 {
		return nil, errors.New("no PUBLIC KEY block")
	}
	return out, nil
}

func parseOneKey(block *pem.Block) (crypto.PublicKey, error) {
	if block.Type != "PUBLIC KEY" {
		return nil, fmt.Errorf("PEM type %q is not PUBLIC KEY", block.Type)
	}
	parsed, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("parse public key: %w", err)
	}
	return constrainKey(parsed)
}

func constrainKey(key crypto.PublicKey) (crypto.PublicKey, error) {
	switch pub := key.(type) {
	case *ecdsa.PublicKey:
		if pub.Curve != elliptic.P256() {
			return nil, errors.New("ECDSA key must be P-256")
		}
		return pub, nil
	case ed25519.PublicKey:
		if len(pub) != ed25519.PublicKeySize {
			return nil, errors.New("Ed25519 public key has the wrong size")
		}
		return pub, nil
	default:
		return nil, fmt.Errorf("unsupported public key type %T", key)
	}
}
