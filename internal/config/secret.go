package config

import (
	"crypto/rand"
	"encoding/hex"
)

// randomSecret returns a random 32-byte hex secret for HMAC use when none is
// configured. Not persisted, so cookies are invalidated on restart unless a
// fixed secret is configured.
func randomSecret() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic("config: cannot read random secret: " + err.Error())
	}
	return hex.EncodeToString(b)
}
