package service

import (
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGetMjRequestModelParsesCustomId(t *testing.T) {
	tests := []struct {
		name      string
		customId  string
		model     string
		index     int
		errorText string
	}{
		{name: "upscale", customId: "MJ::JOB::upsample::2::3dbbd469-36af-4a0f-8f02-df6c579e7011", model: "mj_upscale", index: 2},
		{name: "variation", customId: "MJ::JOB::variation::4::3dbbd469-36af-4a0f-8f02-df6c579e7011", model: "mj_variation", index: 4},
		{name: "action without job segment", customId: "MJ::CustomZoom::439f8670-52e8-4f57-afaa-fa08f6d6c751", model: "mj_custom_zoom", index: 1},
		{name: "custom id without separator", customId: "upsample", errorText: "custom_id_parse_failed"},
		{name: "custom id without action", customId: "MJ::JOB", errorText: "custom_id_parse_failed"},
		{name: "upscale without index", customId: "MJ::JOB::upsample", errorText: "index_parse_failed"},
		{name: "variation without index", customId: "MJ::JOB::variation", errorText: "index_parse_failed"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			request := dto.MidjourneyRequest{CustomId: tt.customId}
			modelName, mjErr, ok := GetMjRequestModel(relayconstant.RelayModeMidjourneyAction, &request)

			if tt.errorText != "" {
				require.NotNil(t, mjErr)
				assert.False(t, ok)
				assert.Equal(t, constant.MjRequestError, mjErr.Code)
				assert.Equal(t, tt.errorText, mjErr.Description)
				return
			}
			require.Nil(t, mjErr)
			assert.True(t, ok)
			assert.Equal(t, tt.model, modelName)
			assert.Equal(t, tt.index, request.Index)
		})
	}
}
