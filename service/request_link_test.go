package service

import (
	"context"
	"testing"

	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/stretchr/testify/assert"
)

func TestRequestLinkURLForHost(t *testing.T) {
	oldServer, oldTask := system_setting.ServerAddress, system_setting.TaskPublicAddress
	t.Cleanup(func() { system_setting.ServerAddress, system_setting.TaskPublicAddress = oldServer, oldTask })
	system_setting.ServerAddress = "https://88api.ai/"
	system_setting.TaskPublicAddress = ""

	link := "https://88api.ai/v1/videos/task_abc/content"
	assert.Equal(t, "https://api.88api.net/v1/videos/task_abc/content", RequestLinkURLForHost("api.88api.net", link))
	assert.Equal(t, "https://88api.net/v1/videos/task_abc/content", RequestLinkURLForHost("88api.net:443", link))
	assert.Equal(t, "https://api.88api.ai/v1/videos/task_abc/content", RequestLinkURLForHost("api.88api.ai", link))
	assert.Equal(t, link, RequestLinkURLForHost("evil.com", link))
	assert.Equal(t, link, RequestLinkURLForHost("", link))
	// Links on other hosts are left alone.
	assets := "https://assets.88api.ai/media/task-videos/x.mp4"
	assert.Equal(t, assets, RequestLinkURLForHost("api.88api.net", assets))
	assert.Equal(t, "https://88api.aix/v1", RequestLinkURLForHost("88api.net", "https://88api.aix/v1"))

	system_setting.TaskPublicAddress = "https://tasks.88api.ai"
	assert.Equal(t, "https://88api.net/v1/tasks/t/artifacts/video/content?x=1",
		RequestLinkURLForHost("88api.net", "https://tasks.88api.ai/v1/tasks/t/artifacts/video/content?x=1"))

	ctx := WithRequestHost(context.Background(), "api.88api.net")
	assert.Equal(t, "https://api.88api.net/v1/videos/task_abc/content", RequestLinkURL(ctx, link))
	assert.Equal(t, link, RequestLinkURL(context.Background(), link))
}
