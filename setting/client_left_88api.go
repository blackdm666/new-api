package setting

import (
	"slices"

	"github.com/QuantumNous/new-api/common"
)

// ClientLeftUsageChannelIDsKey lists channels whose usage is still read when
// the upstream answers after the client disconnected. Reading keeps the
// upstream connection open a little longer, so channels that stop charging on
// disconnect should stay off the list.
const ClientLeftUsageChannelIDsKey = "ClientLeftUsageChannelIDs"

func IsClientLeftUsageChannel(channelID int) bool {
	return optionListsChannel(ClientLeftUsageChannelIDsKey, channelID)
}

// optionListsChannel reports whether an option holding a JSON array of channel
// IDs contains channelID. A missing or malformed option lists no channel.
func optionListsChannel(key string, channelID int) bool {
	common.OptionMapRWMutex.RLock()
	raw := common.OptionMap[key]
	common.OptionMapRWMutex.RUnlock()
	var ids []int
	if err := common.UnmarshalJsonStr(raw, &ids); err != nil {
		return false
	}
	return slices.Contains(ids, channelID)
}
