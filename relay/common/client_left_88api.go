package common

import "github.com/QuantumNous/new-api/relaykit/dto"

// ClientLeftUsage is what an upstream reported for a response that arrived
// after the client had disconnected. It is logged for admins, never charged.
type ClientLeftUsage struct {
	// Usage is nil when the upstream reported none.
	Usage *dto.Usage
	// ReadMs is how long the abandoned response was read.
	ReadMs int64
	// ReadLimitReached means the response was cut off, so Usage may be partial.
	ReadLimitReached bool
}
