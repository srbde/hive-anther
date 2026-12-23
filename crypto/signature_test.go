package crypto

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"strings"
	"testing"

	"github.com/decred/dcrd/dcrec/secp256k1/v4"
	"github.com/decred/dcrd/dcrec/secp256k1/v4/ecdsa"
)

func generateTestWIF(t *testing.T) string {
	t.Helper()
	priv := make([]byte, 32)
	for i := range priv {
		priv[i] = byte(i + 1)
	}
	payload := append([]byte{0x80}, priv...)
	payload = append(payload, 0x01) // Compressed WIF
	h1 := sha256.Sum256(payload)
	h2 := sha256.Sum256(h1[:])
	wifBytes := append(payload, h2[:4]...)
	return Base58Encode(wifBytes)
}

func TestSignTransactionHexWithChainID(t *testing.T) {
	sig, err := SignTransactionHexWithChainID("deadbeefcafebabe", generateTestWIF(t), HiveChainID)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(sig) != 130 {
		t.Fatalf("unexpected signature length: %d", len(sig))
	}
}

func TestSignTransactionHexWithChainIDValidation(t *testing.T) {
	t.Run("empty hex", func(t *testing.T) {
		if _, err := SignTransactionHex("   ", generateTestWIF(t)); err == nil {
			t.Fatalf("expected error for empty hex")
		}
	})

	t.Run("invalid chain id", func(t *testing.T) {
		if _, err := SignTransactionHexWithChainID("deadbeef", generateTestWIF(t), "invalid"); err == nil {
			t.Fatalf("expected error for invalid chain id")
		}
	})

	t.Run("invalid transaction hex", func(t *testing.T) {
		if _, err := SignTransactionHexWithChainID("zz", generateTestWIF(t), HiveChainID); err == nil {
			t.Fatalf("expected error for invalid transaction hex")
		}
	})

	t.Run("invalid wif", func(t *testing.T) {
		if _, err := SignTransactionHexWithChainID("deadbeef", "5aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", HiveChainID); err == nil {
			t.Fatalf("expected error for invalid wif")
		}
	})
}

func TestSignTransactionBytes(t *testing.T) {
	txBytes, err := hex.DecodeString("deadbeefcafeba")
	if err != nil {
		t.Fatalf("failed to decode hex: %v", err)
	}

	sig, err := SignTransactionBytes(txBytes, generateTestWIF(t))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(sig) != 130 {
		t.Fatalf("unexpected signature length: %d", len(sig))
	}
}

func TestRecoverPublicKey(t *testing.T) {
	wif := generateTestWIF(t)
	privKeyBytes, err := DecodeWIF(wif)
	if err != nil {
		t.Fatalf("failed to decode WIF: %v", err)
	}
	privKeySEC := secp256k1.PrivKeyFromBytes(privKeyBytes)
	expectedPub := privKeySEC.PubKey()

	digest := sha256.Sum256([]byte("hello world"))
	compactSig := ecdsa.SignCompact(privKeySEC, digest[:], true)

	recoveredPub, compressed, err := ecdsa.RecoverCompact(compactSig, digest[:])
	if err != nil {
		t.Fatalf("RecoverCompact failed: %v", err)
	}
	if !compressed {
		t.Fatalf("expected compressed public key")
	}
	if !recoveredPub.IsEqual(expectedPub) {
		t.Fatalf("recovered public key does not match expected")
	}
}

func TestRecoverKeyFromSignature(t *testing.T) {
	wif := generateTestWIF(t)
	privKeyBytes, err := DecodeWIF(wif)
	if err != nil {
		t.Fatalf("failed to decode WIF: %v", err)
	}
	privKeySEC := secp256k1.PrivKeyFromBytes(privKeyBytes)

	// Format expected pubkey
	pubBytes := privKeySEC.PubKey().SerializeCompressed()
	checksum := ripemd160Checksum(pubBytes)
	payload := append(pubBytes, checksum...)
	expectedPubKeyStr := "STM" + Base58Encode(payload)

	digest := sha256.Sum256([]byte("hello world"))
	sigHex, err := SignTransactionBytesWithChainID(digest[:], wif, HiveChainID)
	if err != nil {
		t.Fatalf("failed to sign: %v", err)
	}

	chainIDBytes, _ := hex.DecodeString(HiveChainID)
	msg := append(chainIDBytes, digest[:]...)
	msgDigest := sha256.Sum256(msg)

	recoveredKeyStr, err := RecoverKeyFromSignature(sigHex, msgDigest[:])
	if err != nil {
		t.Fatalf("RecoverKeyFromSignature failed: %v", err)
	}

	if recoveredKeyStr != expectedPubKeyStr {
		t.Fatalf("expected key %s, got %s", expectedPubKeyStr, recoveredKeyStr)
	}
}

func TestWIFToPublicKey(t *testing.T) {
	wif := generateTestWIF(t)
	pubKeyStr, err := WIFToPublicKey(wif)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// It should start with "STM"
	if !strings.HasPrefix(pubKeyStr, "STM") {
		t.Errorf("expected public key to start with STM, got %s", pubKeyStr)
	}

	// Verify decoding an invalid WIF fails
	if _, err := WIFToPublicKey("invalid-wif"); err == nil {
		t.Errorf("expected error when decoding invalid WIF")
	}
}

func TestSignaturesAreAlwaysCanonicalAndRecoverable(t *testing.T) {
	wif := generateTestWIF(t)
	expectedPub, err := WIFToPublicKey(wif)
	if err != nil {
		t.Fatalf("WIFToPublicKey failed: %v", err)
	}
	chainIDBytes, err := hex.DecodeString(HiveChainID)
	if err != nil {
		t.Fatalf("failed to decode chain ID: %v", err)
	}

	var buf [4]byte
	for i := uint32(0); i < 300; i++ {
		binary.LittleEndian.PutUint32(buf[:], i)
		sigHex, err := SignTransactionBytesWithChainID(buf[:], wif, HiveChainID)
		if err != nil {
			t.Fatalf("SignTransactionBytesWithChainID(%d) failed: %v", i, err)
		}
		raw, err := hex.DecodeString(sigHex)
		if err != nil {
			t.Fatalf("hex.DecodeString(%d) failed: %v", i, err)
		}
		if !IsCanonicalSignature(raw) {
			t.Fatalf("non-canonical signature at iteration %d: %s", i, sigHex)
		}

		msg := append(append([]byte(nil), chainIDBytes...), buf[:]...)
		digest := sha256.Sum256(msg)
		recovered, err := RecoverKeyFromSignature(sigHex, digest[:])
		if err != nil {
			t.Fatalf("RecoverKeyFromSignature(%d) failed: %v", i, err)
		}
		if recovered != expectedPub {
			t.Fatalf("iteration %d: recovered %s, want %s", i, recovered, expectedPub)
		}
	}
}

func TestIsCanonicalSignatureChecks(t *testing.T) {
	if IsCanonicalSignature(make([]byte, 64)) {
		t.Fatalf("expected 64-byte slice to be rejected")
	}
	valid := make([]byte, 65)
	valid[0] = 31
	valid[1] = 0x7f
	valid[33] = 0x7f
	if !IsCanonicalSignature(valid) {
		t.Fatalf("expected valid canonical signature to pass")
	}

	highR := append([]byte(nil), valid...)
	highR[1] = 0x80
	if IsCanonicalSignature(highR) {
		t.Fatalf("expected high-bit r to fail")
	}

	redundantZeroR := append([]byte(nil), valid...)
	redundantZeroR[1] = 0x00
	redundantZeroR[2] = 0x7f
	if IsCanonicalSignature(redundantZeroR) {
		t.Fatalf("expected redundant leading zero in r to fail")
	}

	highS := append([]byte(nil), valid...)
	highS[33] = 0x80
	if IsCanonicalSignature(highS) {
		t.Fatalf("expected high-bit s to fail")
	}

	redundantZeroS := append([]byte(nil), valid...)
	redundantZeroS[33] = 0x00
	redundantZeroS[34] = 0x7f
	if IsCanonicalSignature(redundantZeroS) {
		t.Fatalf("expected redundant leading zero in s to fail")
	}
}

func TestDecodePublicKeyAndPublicKeyFromBytes(t *testing.T) {
	wif := generateTestWIF(t)
	privBytes, err := DecodeWIF(wif)
	if err != nil {
		t.Fatalf("DecodeWIF failed: %v", err)
	}
	pubFromWIF, err := WIFToPublicKey(wif)
	if err != nil {
		t.Fatalf("WIFToPublicKey failed: %v", err)
	}
	pubFromBytes, err := PublicKeyFromBytes(privBytes)
	if err != nil {
		t.Fatalf("PublicKeyFromBytes failed: %v", err)
	}
	if pubFromBytes != pubFromWIF {
		t.Fatalf("PublicKeyFromBytes=%s, want %s", pubFromBytes, pubFromWIF)
	}

	decoded, err := DecodePublicKey(pubFromWIF)
	if err != nil {
		t.Fatalf("DecodePublicKey failed: %v", err)
	}
	if len(decoded) != 33 {
		t.Fatalf("expected 33 bytes, got %d", len(decoded))
	}

	// TST prefix should also decode cleanly.
	tstKey := "TST" + pubFromWIF[3:]
	decodedTST, err := DecodePublicKey(tstKey)
	if err != nil {
		t.Fatalf("DecodePublicKey(TST) failed: %v", err)
	}
	if hex.EncodeToString(decodedTST) != hex.EncodeToString(decoded) {
		t.Fatalf("TST key bytes differ from STM key bytes")
	}

	// Malformed / short inputs must return errors without panicking.
	for _, bad := range []string{"", "STM", "TST", "STM1", "STMinvalid", pubFromWIF[:len(pubFromWIF)-1] + "1"} {
		if _, err := DecodePublicKey(bad); err == nil {
			t.Fatalf("expected error for malformed public key %q", bad)
		}
	}

	// Invalid private key slices.
	if _, err := PublicKeyFromBytes(make([]byte, 31)); err == nil {
		t.Fatalf("expected error for 31-byte key")
	}
	if _, err := PublicKeyFromBytes(make([]byte, 32)); err == nil {
		t.Fatalf("expected error for zero scalar key")
	}
}
