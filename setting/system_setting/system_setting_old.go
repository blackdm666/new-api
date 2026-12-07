package system_setting

var ServerAddress = "http://localhost:3000"
var TaskPublicAddress = ""

// MarketingChineseSiteAddress is the site address used in marketing emails
// to Chinese-language recipients (zh-CN, zh-TW, or no language set). Empty
// means ServerAddress.
var MarketingChineseSiteAddress = ""

// SystemEmailChineseSiteAddress is the site address used in system and
// notification emails to Chinese recipients (zh-CN, zh-TW or no language).
// Empty means ServerAddress for everyone.
var SystemEmailChineseSiteAddress = ""
var WorkerUrl = ""
var WorkerValidKey = ""
var WorkerAllowHttpImageRequestEnabled = false

func EnableWorker() bool {
	return WorkerUrl != ""
}
