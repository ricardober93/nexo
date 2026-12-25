package application

import (
	"crypto/rand"
	"crypto/subtle"

	"golang.org/x/crypto/argon2"
)

const (
	argon2Time    = 1
	argon2Memory  = 64 * 1024
	argon2Threads = 4
	argon2KeyLen  = 32
	saltLen       = 16
)

func hashSecret(secret string) ([]byte, error) {
	salt := make([]byte, saltLen)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	hash := argon2.IDKey([]byte(secret), salt, argon2Time, argon2Memory, argon2Threads, argon2KeyLen)
	out := make([]byte, 0, saltLen+argon2KeyLen)
	out = append(out, salt...)
	out = append(out, hash...)
	return out, nil
}

func verifySecret(secret string, stored []byte) bool {
	if len(stored) != saltLen+argon2KeyLen {
		return false
	}
	salt := stored[:saltLen]
	expected := stored[saltLen:]
	hash := argon2.IDKey([]byte(secret), salt, argon2Time, argon2Memory, argon2Threads, argon2KeyLen)
	return subtle.ConstantTimeCompare(hash, expected) == 1
}
