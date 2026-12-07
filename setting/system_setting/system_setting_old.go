package system_setting

var ServerAddress = "http://localhost:3000"
var TaskPublicAddress = ""

// MarketingChineseSiteAddress is the site address used in marketing emails
// to Chinese-language recipients (zh-CN, zh-TW, or no language set). Empty
// means ServerAddress.
var MarketingChineseSiteAddress = ""
var WorkerUrl = ""
var WorkerValidKey = ""
var WorkerAllowHttpImageRequestEnabled = false

func EnableWorker() bool {
	return WorkerUrl != ""
}
