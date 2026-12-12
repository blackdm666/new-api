package gemini

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBase64DecodedLenMatchesTheStandardDecoder(t *testing.T) {
	for _, size := range []int{0, 1, 2, 3, 3071, 3072, 3073, 6144, 10000} {
		raw := []byte(strings.Repeat("\x01\x02\x03\x04\x05", size/5+1))[:size]
		n, err := base64DecodedLen(base64.StdEncoding.EncodeToString(raw))
		require.NoError(t, err, "size %d", size)
		assert.Equal(t, size, n, "size %d", size)
	}
	_, err := base64DecodedLen("not base64!")
	assert.Error(t, err)
	// Padding in the middle of long data is not a single valid payload.
	padded := base64.StdEncoding.EncodeToString([]byte("a")) + strings.Repeat("AAAA", 2000)
	_, err = base64DecodedLen(padded)
	assert.Error(t, err)
}
