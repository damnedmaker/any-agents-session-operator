package wrapperclient

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
)

// Password of the API of one run. The operator derives it from its own key whenever it calls,
// so it is stored nowhere; the pod gets PasswordHash of it only, as the agent can read all of
// the pod. The prefix keeps it apart from whatever else the key signs.
func Password(key []byte, runID string) string {
	h := hmac.New(sha256.New, key)
	h.Write([]byte("aaso-wrapper-password\x00" + runID))
	return base64.RawURLEncoding.EncodeToString(h.Sum(nil))
}

// PasswordHash is what the wrapper knows of a password.
func PasswordHash(password string) string {
	sum := sha256.Sum256([]byte(password))
	return hex.EncodeToString(sum[:])
}
