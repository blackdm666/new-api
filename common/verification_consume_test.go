package common

import (
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestConsumeCodeWithKeyIsSingleUse(t *testing.T) {
	previousRedis := RedisEnabled
	RedisEnabled = false
	t.Cleanup(func() {
		RedisEnabled = previousRedis
		DeleteKey("consume@example.com", PasswordResetPurpose)
	})

	RegisterVerificationCodeWithKey("consume@example.com", "right-code", PasswordResetPurpose)

	// A wrong code or another key leaves the stored code in place.
	assert.False(t, ConsumeCodeWithKey("consume@example.com", "wrong-code", PasswordResetPurpose))
	assert.False(t, ConsumeCodeWithKey("consume@exámple.com", "right-code", PasswordResetPurpose))
	assert.True(t, VerifyCodeWithKey("consume@example.com", "right-code", PasswordResetPurpose))

	// Of concurrent requests with the right code exactly one wins.
	var wg sync.WaitGroup
	var mu sync.Mutex
	wins := 0
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if ConsumeCodeWithKey(" Consume@Example.com ", "right-code", PasswordResetPurpose) {
				mu.Lock()
				wins++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	assert.Equal(t, 1, wins)
	assert.False(t, VerifyCodeWithKey("consume@example.com", "right-code", PasswordResetPurpose))
}
