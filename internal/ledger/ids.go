package ledger

import (
	"crypto/rand"
	"encoding/hex"
)

// newID returns a random identifier for ledger rows.
func newID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}
