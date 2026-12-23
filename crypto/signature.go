package crypto

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"github.com/decred/dcrd/dcrec/secp256k1/v4"
	"github.com/decred/dcrd/dcrec/secp256k1/v4/ecdsa"
	"golang.org/x/crypto/ripemd160"
)

const HiveChainID = "beeab0de00000000000000000000000000000000000000000000000000000000"

// SignTransactionBytes signs transaction bytes with a private WIF key and the default chain ID.
func SignTransactionBytes(txBytes []byte, wif string) (string, error) {
	return SignTransactionBytesWithChainID(txBytes, wif, HiveChainID)
}

const maxCanonicalSignAttempts = 10_000

// IsCanonicalSignature reports whether a 65-byte compact secp256k1 signature
// satisfies Graphene/Hive's canonical signature rule: both r and s must have
// their top bit clear and no redundant leading zero byte. Hive nodes reject
// signatures that violate this rule.
func IsCanonicalSignature(sig []byte) bool {
	if len(sig) != 65 {
		return false
	}
	return (sig[1]&0x80) == 0 &&
		!(sig[1] == 0 && (sig[2]&0x80) == 0) &&
		(sig[33]&0x80) == 0 &&
		!(sig[33] == 0 && (sig[34]&0x80) == 0)
}

// signDigestCanonical signs a 32-byte digest with a WIF private key, retrying
// with extra RFC6979 nonce data until the signature satisfies Hive's canonical rule.
func signDigestCanonical(digest [32]byte, wif string) (string, error) {
	privKeyBytes, err := DecodeWIF(wif)
	if err != nil {
		return "", err
	}

	var privKeyScalar secp256k1.ModNScalar
	if overflow := privKeyScalar.SetByteSlice(privKeyBytes); overflow || privKeyScalar.IsZero() {
		return "", errors.New("invalid private key scalar")
	}
	defer privKeyScalar.Zero()

	var e secp256k1.ModNScalar
	e.SetByteSlice(digest[:])

	var R secp256k1.JacobianPoint
	var r, s, kInv secp256k1.ModNScalar
	var rBytes [32]byte
	var sig [65]byte

	for counter := uint32(0); counter < maxCanonicalSignAttempts; counter++ {
		var k *secp256k1.ModNScalar
		if counter == 0 {
			k = secp256k1.NonceRFC6979(privKeyBytes, digest[:], nil, nil, 0)
		} else {
			var extra [32]byte
			binary.LittleEndian.PutUint32(extra[:4], counter)
			k = secp256k1.NonceRFC6979(privKeyBytes, digest[:], extra[:], nil, 0)
		}
		if k.IsZero() {
			continue
		}

		secp256k1.ScalarBaseMultNonConst(k, &R)
		R.ToAffine()

		R.X.PutBytes(&rBytes)
		overflow := r.SetBytes(&rBytes)
		if r.IsZero() {
			k.Zero()
			continue
		}

		recID := byte(0)
		if R.Y.IsOdd() {
			recID |= 1
		}
		if overflow != 0 {
			recID |= 2
		}

		s.Mul2(&r, &privKeyScalar).Add(&e)
		kInv.InverseValNonConst(k)
		s.Mul(&kInv)
		k.Zero()
		kInv.Zero()
		if s.IsZero() {
			continue
		}

		if s.IsOverHalfOrder() {
			s.Negate()
			recID ^= 1
		}

		sig[0] = 27 + 4 + recID
		r.PutBytes((*[32]byte)(sig[1:33]))
		s.PutBytes((*[32]byte)(sig[33:65]))

		if IsCanonicalSignature(sig[:]) {
			return hex.EncodeToString(sig[:]), nil
		}
	}

	return "", fmt.Errorf("failed to find a canonical signature within %d attempts", maxCanonicalSignAttempts)
}

// SignTransactionBytesWithChainID signs transaction bytes with a private WIF key and a custom chain ID.
func SignTransactionBytesWithChainID(txBytes []byte, wif string, chainID string) (string, error) {
	chainIDBytes, err := hex.DecodeString(chainID)
	if err != nil {
		return "", fmt.Errorf("invalid chain ID: %w", err)
	}

	message := append(chainIDBytes, txBytes...)
	digest := sha256.Sum256(message)

	return signDigestCanonical(digest, wif)
}

// SignTransactionHex signs a transaction hex string for the Hive blockchain using the
// default chain ID.
func SignTransactionHex(txHex string, wif string) (string, error) {
	return SignTransactionHexWithChainID(txHex, wif, HiveChainID)
}

// SignTransactionHexWithChainID signs a transaction hex string with the provided chain ID.
func SignTransactionHexWithChainID(txHex string, wif string, chainID string) (string, error) {
	trimmed := strings.TrimSpace(txHex)
	if trimmed == "" {
		return "", errors.New("empty transaction hex")
	}

	chainIDBytes, err := hex.DecodeString(chainID)
	if err != nil {
		return "", fmt.Errorf("invalid chain ID: %w", err)
	}

	txHexBytes, err := hex.DecodeString(trimmed)
	if err != nil {
		return "", fmt.Errorf("invalid transaction hex: %w", err)
	}

	if len(trimmed) > 2 {
		txHexBytes, err = hex.DecodeString(trimmed[:len(trimmed)-2])
		if err != nil {
			return "", fmt.Errorf("invalid transaction hex payload: %w", err)
		}
	}

	message := append(chainIDBytes, txHexBytes...)
	digest := sha256.Sum256(message)

	return signDigestCanonical(digest, wif)
}

// RecoverKeyFromSignature recovers the Hive public key string from a 65-byte hex-encoded signature
// and a 32-byte message digest.
func RecoverKeyFromSignature(signatureHex string, digest []byte) (string, error) {
	sigBytes, err := hex.DecodeString(signatureHex)
	if err != nil {
		return "", fmt.Errorf("failed to decode signature hex: %w", err)
	}
	if len(sigBytes) != 65 {
		return "", fmt.Errorf("invalid signature length: expected 65, got %d", len(sigBytes))
	}

	// Hive recovery byte has 31-34 or 27-30.
	// decred/secp256k1 ecdsa expects standard compact signature format:
	// recovery byte (27-30 or 31-34) + R (32 bytes) + S (32 bytes).
	// Normalize recovery byte to standard ecdsa compact signature format.
	recByte := sigBytes[0]
	if recByte >= 31 {
		// keep it >= 31 (indicates compressed)
	} else if recByte >= 27 {
		sigBytes[0] = recByte - 27 + 31
	}

	pub, _, err := ecdsa.RecoverCompact(sigBytes, digest)
	if err != nil {
		return "", fmt.Errorf("failed to recover public key: %w", err)
	}

	pubBytes := pub.SerializeCompressed()
	checksum := ripemd160Checksum(pubBytes)
	payload := append(pubBytes, checksum...)
	return "STM" + Base58Encode(payload), nil
}

// WIFToPublicKey derives the Hive-formatted public key ("STM...") from a private WIF key.
func WIFToPublicKey(wif string) (string, error) {
	privKeyBytes, err := DecodeWIF(wif)
	if err != nil {
		return "", fmt.Errorf("invalid WIF key: %w", err)
	}
	return PublicKeyFromBytes(privKeyBytes)
}

// PublicKeyFromBytes derives the Hive-formatted public key ("STM...") from a raw 32-byte private key.
func PublicKeyFromBytes(privKeyBytes []byte) (string, error) {
	if len(privKeyBytes) != 32 {
		return "", fmt.Errorf("invalid private key length: expected 32, got %d", len(privKeyBytes))
	}
	var scalar secp256k1.ModNScalar
	if overflow := scalar.SetByteSlice(privKeyBytes); overflow || scalar.IsZero() {
		return "", errors.New("invalid private key scalar")
	}
	scalar.Zero()

	privKeySEC := secp256k1.PrivKeyFromBytes(privKeyBytes)
	pubBytes := privKeySEC.PubKey().SerializeCompressed()
	checksum := ripemd160Checksum(pubBytes)
	payload := append(pubBytes, checksum...)
	return "STM" + Base58Encode(payload), nil
}

// DecodePublicKey decodes a Hive public key string ("STM..." or "TST...", or unprefixed Base58)
// into its 33-byte compressed secp256k1 public key after verifying its 4-byte RIPEMD-160 checksum.
func DecodePublicKey(pubKey string) ([]byte, error) {
	trimmed := strings.TrimSpace(pubKey)
	if len(trimmed) >= 3 && (trimmed[:3] == "STM" || trimmed[:3] == "TST") {
		trimmed = trimmed[3:]
	}
	if trimmed == "" {
		return nil, errors.New("empty public key")
	}

	decoded := Base58Decode(trimmed)
	if len(decoded) != 37 {
		return nil, fmt.Errorf("invalid public key payload length: expected 37, got %d", len(decoded))
	}

	keyBytes := decoded[:33]
	gotChecksum := decoded[33:37]
	wantChecksum := ripemd160Checksum(keyBytes)
	if !bytes.Equal(gotChecksum, wantChecksum) {
		return nil, errors.New("public key checksum mismatch")
	}

	if _, err := secp256k1.ParsePubKey(keyBytes); err != nil {
		return nil, fmt.Errorf("invalid secp256k1 public key: %w", err)
	}

	out := make([]byte, 33)
	copy(out, keyBytes)
	return out, nil
}

// DecodeWIF decodes a private key in WIF format and returns the raw 32-byte private key.
func DecodeWIF(wif string) ([]byte, error) {
	decoded := Base58Decode(wif)
	if len(decoded) < 5 {
		return nil, fmt.Errorf("invalid WIF length")
	}

	// Double SHA256 checksum validation
	data := decoded[:len(decoded)-4]
	chk := decoded[len(decoded)-4:]

	h1 := sha256.Sum256(data)
	h2 := sha256.Sum256(h1[:])

	if !bytes.Equal(chk, h2[:4]) {
		return nil, fmt.Errorf("WIF checksum mismatch")
	}

	if data[0] != 0x80 {
		return nil, fmt.Errorf("invalid WIF version byte: expected 0x80, got 0x%02x", data[0])
	}

	// Private key bytes are after the version byte
	// If it is compressed, there is a trailing 0x01 byte at the end of the private key
	// payload, which we should exclude.
	privKeyBytes := data[1:]
	if len(privKeyBytes) == 33 && privKeyBytes[32] == 0x01 {
		privKeyBytes = privKeyBytes[:32]
	}
	if len(privKeyBytes) != 32 {
		return nil, fmt.Errorf("invalid private key length inside WIF: expected 32, got %d", len(privKeyBytes))
	}

	return privKeyBytes, nil
}

// ripemd160Checksum returns the first 4 bytes of the RIPEMD160 hash of the input data.
func ripemd160Checksum(data []byte) []byte {
	h := ripemd160.New()
	h.Write(data)
	return h.Sum(nil)[:4]
}
